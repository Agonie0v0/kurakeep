package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/deadblue/elevengo"
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	llclient "github.com/deadblue/elevengo/lowlevel/client"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
)

const (
	p115DefaultOpTimeout = 30 * time.Second
	p115BatchRenameChunk = 50
	p115BatchMoveChunk   = 100
	p115PickCodeCacheMax = 4096
)

var (
	_ ExplorerMover         = (*P115Client)(nil)
	_ DirectURLResolver     = (*P115Client)(nil)
	_ FileBatchRenameClient = (*P115Client)(nil)
	_ FileBatchMoveClient   = (*P115Client)(nil)
)

// Parse115Cookie parses UID, CID, SEID, and optional KID from a 115 cookie string.
func Parse115Cookie(raw string) (*elevengo.Credential, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, &StopRunError{Message: "115 Cookie 不能为空"}
	}

	vals := make(map[string]string, 4)
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ';' || r == '\n' || r == '\r'
	})
	for _, part := range fields {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(part[:eq]))
		val := strings.TrimSpace(part[eq+1:])
		val = stripCookieQuotes(val)
		switch key {
		case "UID", "CID", "SEID", "KID":
			if val != "" {
				vals[key] = val
			}
		}
	}

	var missing []string
	for _, k := range []string{"UID", "CID", "SEID"} {
		if vals[k] == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return nil, &StopRunError{
			Message: fmt.Sprintf("115 Cookie 缺少必要字段: %s", strings.Join(missing, ", ")),
		}
	}

	// Guard against elevengo IsWebCredential out-of-bounds panic when UID has empty middle segment.
	uidParts := strings.Split(vals["UID"], "_")
	if len(uidParts) == 3 && uidParts[1] == "" {
		return nil, &StopRunError{Message: "115 Cookie UID 格式无效"}
	}

	return &elevengo.Credential{
		UID:  vals["UID"],
		CID:  vals["CID"],
		KID:  vals["KID"],
		SEID: vals["SEID"],
	}, nil
}

// NewP115Client validates locally. Remote initialization is deferred until the
// first operation that actually needs the network.
func NewP115Client(cookie string, opts ...*option.AgentOptions) (*P115Client, error) {
	cred, err := Parse115Cookie(cookie)
	if err != nil {
		return nil, err
	}
	return newP115Client(cred, newP115Gate(), opts...), nil
}

func newP115Client(cred *elevengo.Credential, gate *p115Gate, opts ...*option.AgentOptions) *P115Client {
	c := &P115Client{
		cred:               cred,
		uploadSlot:         make(chan struct{}, 1),
		directURLCache:     NewDirectURLCache(),
		pickCodeCache:      make(map[string]string),
		mediaDurationCache: make(map[string]float64),
	}
	for _, opt := range opts {
		if opt != nil {
			c.opts = *opt
			break
		}
	}
	c.http = p115HTTP{base: c.opts.HttpClient, gate: gate}
	if c.http.base == nil {
		jar, _ := cookiejar.New(nil)
		c.http.base = &http.Client{Jar: jar, Timeout: p115DefaultOpTimeout}
	}
	c.opts.HttpClient = &c.http
	return c
}

// BackendName returns "115".
func (c *P115Client) BackendName() string {
	return "115"
}

// TestConnection reuses a recent authenticated check, including CredentialImport.
func (c *P115Client) TestConnection(ctx context.Context) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	err := c.exec(ctx, func() error {
		if time.Since(c.verifiedAt) < 30*time.Second {
			return nil
		}
		var info elevengo.UserInfo
		if err := c.agent.UserGet(&info); err != nil {
			return err
		}
		c.verifiedAt = time.Now()
		return nil
	})
	if err != nil {
		return wrapStopRun("115 连接测试失败", err)
	}
	return nil
}

// ResolveDir resolves a numeric 115 dir ID directly or looks up a path via DirGetId.
func (c *P115Client) ResolveDir(ctx context.Context, ref string) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.cred == nil {
		return "", &StopRunError{Message: "115 客户端未初始化"}
	}
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "/" || trimmed == "0" {
		return "0", nil
	}
	if isAllDigits(trimmed) {
		return trimmed, nil
	}
	dirID, err := runP115WithContext(ctx, c, func() (string, error) {
		return c.agent.DirGetId(trimmed)
	})
	if err != nil {
		return "", wrapCloudOpError("解析 115 目录失败: "+trimmed, err)
	}
	return dirID, nil
}

func (c *P115Client) resolveDirOrRoot(ctx context.Context, dirRef string) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	targetID := strings.TrimSpace(dirRef)
	if targetID == "" || targetID == "/" || targetID == "0" {
		return "0", nil
	}
	if isAllDigits(targetID) {
		return targetID, nil
	}
	return c.ResolveDir(ctx, targetID)
}

// ListDir uses the SDK's low-level API because FileIterate silently drops
// subsequent page errors. Never return an incomplete listing to a mutation.
func (c *P115Client) ListDir(ctx context.Context, dirID string) ([]Entry, error) {
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	targetID, err := c.resolveDirOrRoot(ctx, dirID)
	if err != nil {
		return nil, err
	}
	const pageSize = 500
	entries := make([]Entry, 0)
	order, asc := llapi.FileOrderDefault, 0
	for {
		spec := (&llapi.FileListSpec{}).Init(targetID, len(entries), pageSize)
		spec.SetOrder(order, asc)
		err := c.exec(ctx, func() error {
			llc := c.agent.LowlevelClient()
			err := llc.CallApi(spec, c.http.ctx)
			// Some directories require the server-provided sort order.
			var invalidOrder *eerrors.FileOrderInvalidError
			if errors.As(err, &invalidOrder) && invalidOrder.Order != "" && (invalidOrder.Order != order || invalidOrder.Asc != asc) {
				spec.SetOrder(invalidOrder.Order, invalidOrder.Asc)
				return llc.CallApi(spec, c.http.ctx)
			}
			return err
		})
		if err != nil {
			return nil, wrapCloudOpError("列举 115 目录失败: "+targetID, err)
		}
		if targetID != "0" && spec.Result.DirId != "" && spec.Result.DirId != targetID {
			return nil, wrapNotFoundError(
				fmt.Sprintf("115 目录不存在或已回退 (请求 cid=%s, 实际 cid=%s)", targetID, spec.Result.DirId),
				eerrors.ErrNotExist,
			)
		}
		for _, f := range spec.Result.Files {
			if f == nil {
				return nil, &StopRunError{Message: "115 目录条目缺失，已停止操作"}
			}
			id, isDir := f.FileId, f.FileId == ""
			if isDir {
				id = f.CategoryId
			}
			mtime := parse115Stamp(f.UpdatedTime, f.ModifiedTime)
			pc := strings.TrimSpace(f.PickCode)
			if !isDir && f.FileId != "" && pc != "" {
				c.setCachedFileMeta(f.FileId, pc, f.MediaDuration, true)
			}
			entries = append(entries, Entry{
				ID:       id,
				Name:     f.Name,
				IsDir:    isDir,
				Size:     f.Size.Int64(),
				Mtime:    mtime,
				PickCode: pc,
				Sha1:     strings.TrimSpace(f.Sha1),
			})
		}
		if len(entries) >= spec.Result.Count {
			return entries, nil
		}
		if len(spec.Result.Files) == 0 {
			return nil, &StopRunError{Message: "115 目录分页不完整，已停止操作"}
		}
		order, asc = spec.Result.Order, spec.Result.Asc
	}
}

// Mkdir creates a directory under parentID, returning existing dir ID when target already exists.
func (c *P115Client) Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.cred == nil {
		return "", &StopRunError{Message: "115 客户端未初始化"}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", &StopRunError{Message: "目录名不能为空"}
	}
	pid := strings.TrimSpace(parentID)
	if pid == "" || pid == "/" {
		pid = "0"
	}

	if err := pacer.Act(ctx, "创建目录: "+name); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return "dry-run:" + pid + "/" + name, nil
	}
	if !isAllDigits(pid) {
		resolved, err := c.ResolveDir(ctx, pid)
		if err != nil {
			return "", err
		}
		pid = resolved
	}

	dirID, err := runP115WithContext(ctx, c, func() (string, error) {
		return c.agent.DirMake(pid, name)
	})
	if err != nil {
		if is115ExistError(err) {
			entries, listErr := c.ListDir(ctx, pid)
			if listErr != nil {
				return "", listErr
			}
			for _, e := range entries {
				if e.IsDir && e.Name == name {
					return e.ID, nil
				}
			}
		}
		return "", wrapCloudOpError("115 创建目录失败: "+name, err)
	}
	return dirID, nil
}

// Rename renames a file or directory ID on 115.
func (c *P115Client) Rename(ctx context.Context, id, newName string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return &StopRunError{Message: "新文件名不能为空"}
	}

	if err := pacer.Act(ctx, "重命名: "+newName); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}

	err := c.exec(ctx, func() error {
		return c.agent.FileRename(id, newName)
	})
	if err != nil {
		return wrapCloudOpError("115 重命名失败: "+newName, err)
	}
	return nil
}

// BatchRename renames multiple file/directory IDs on 115 in chunks of 50, spending 1 Pacer op per chunk.
func (c *P115Client) BatchRename(ctx context.Context, renames map[string]string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	if len(renames) == 0 {
		return nil
	}

	type renamePair struct {
		id      string
		newName string
	}
	pairs := make([]renamePair, 0, len(renames))
	for rawID, rawName := range renames {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		newName := strings.TrimSpace(rawName)
		if newName == "" {
			return &StopRunError{Message: "新文件名不能为空"}
		}
		pairs = append(pairs, renamePair{id: id, newName: newName})
	}
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].id < pairs[j].id
	})

	for start := 0; start < len(pairs); start += p115BatchRenameChunk {
		end := start + p115BatchRenameChunk
		if end > len(pairs) {
			end = len(pairs)
		}
		chunkPairs := pairs[start:end]
		if err := pacer.Act(ctx, fmt.Sprintf("批量重命名 %d 个文件", len(chunkPairs))); err != nil {
			return err
		}
		if pacer != nil && pacer.DryRun {
			continue
		}
		chunk := make(map[string]string, len(chunkPairs))
		for _, p := range chunkPairs {
			chunk[p.id] = p.newName
		}
		err := c.exec(ctx, func() error {
			return c.agent.FileBatchRename(chunk)
		})
		if err != nil {
			return wrapCloudOpError("115 批量重命名失败", err)
		}
	}
	return nil
}

// Move moves a file or directory ID into targetDirID on 115.
func (c *P115Client) Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	destID := strings.TrimSpace(targetDirID)
	if destID == "" || destID == "/" {
		destID = "0"
	}

	if err := pacer.Act(ctx, "移动文件 -> "+destID); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if !isAllDigits(destID) {
		resolved, err := c.ResolveDir(ctx, destID)
		if err != nil {
			return err
		}
		destID = resolved
	}

	err := c.exec(ctx, func() error {
		return c.agent.FileMove(destID, []string{id})
	})
	if err != nil {
		return wrapCloudOpError("115 移动文件失败", err)
	}
	return nil
}

// BatchMove moves multiple file/directory IDs into targetDirID on 115 in chunks of p115BatchMoveChunk,
// spending 1 Pacer op per chunk and returning a map of id -> id.
func (c *P115Client) BatchMove(ctx context.Context, ids []string, targetDirID string, pacer *Pacer) (map[string]string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}

	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	result := make(map[string]string, len(cleaned))
	if len(cleaned) == 0 {
		return result, nil
	}

	destID := strings.TrimSpace(targetDirID)
	if destID == "" || destID == "/" {
		destID = "0"
	}
	resolvedDest := false

	for start := 0; start < len(cleaned); start += p115BatchMoveChunk {
		end := start + p115BatchMoveChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		batch := cleaned[start:end]
		if err := pacer.Act(ctx, fmt.Sprintf("批量移动 %d 个文件 -> %s", len(batch), destID)); err != nil {
			return nil, err
		}
		if pacer != nil && pacer.DryRun {
			for _, id := range batch {
				result[id] = id
			}
			continue
		}
		if !resolvedDest && !isAllDigits(destID) {
			resolved, err := c.ResolveDir(ctx, destID)
			if err != nil {
				return nil, err
			}
			destID = resolved
			resolvedDest = true
		}
		err := c.exec(ctx, func() error {
			return c.agent.FileMove(destID, batch)
		})
		if err != nil {
			return nil, wrapCloudOpError("115 批量移动文件失败", err)
		}
		for _, id := range batch {
			result[id] = id
		}
	}
	return result, nil
}

// MoveFiles batch-moves files or directories into destDirRef on 115, implementing ExplorerMover.
func (c *P115Client) MoveFiles(ctx context.Context, srcRefs []string, destDirRef string, _ uint32, _ bool) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}

	cleaned := make([]string, 0, len(srcRefs))
	seen := make(map[string]struct{}, len(srcRefs))
	for _, raw := range srcRefs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if !isAllDigits(id) {
			resolved, err := c.ResolveDir(ctx, id)
			if err != nil {
				return err
			}
			id = resolved
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	if len(cleaned) == 0 {
		return &StopRunError{Message: "请指定要移动的文件或目录"}
	}

	destID, err := c.resolveDirOrRoot(ctx, destDirRef)
	if err != nil {
		return err
	}

	for start := 0; start < len(cleaned); start += p115BatchMoveChunk {
		end := start + p115BatchMoveChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		batch := cleaned[start:end]
		err := c.exec(ctx, func() error {
			return c.agent.FileMove(destID, batch)
		})
		if err != nil {
			return wrapCloudOpError("115 批量移动文件失败", err)
		}
	}
	return nil
}

// Delete deletes one or more file/directory IDs on 115.
func (c *P115Client) Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}

	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}

	label := strings.TrimSpace(what)
	if label == "" {
		label = fmt.Sprintf("删除 %d 项", len(cleaned))
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}

	err := c.exec(ctx, func() error {
		return c.agent.FileDelete(cleaned)
	})
	if err != nil {
		return wrapCloudOpError("115 删除文件失败", err)
	}
	return nil
}

// GetDownloadSource resolves an authenticated 115 download source via pickCodeCache and
// directURLCache while preserving cached MediaDuration from FileGet.
func (c *P115Client) GetDownloadSource(ctx context.Context, fileID string, _ DownloadOptions) (*DownloadSource, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	fid := strings.TrimSpace(fileID)
	if fid == "" {
		return nil, errors.New("115 文件 ID 不能为空")
	}

	pickCode, ok := c.getCachedPickCode(fid)
	if !ok {
		var err error
		pickCode, err = c.lookupPickCode(ctx, fid)
		if err != nil {
			return nil, err
		}
	}
	dur := c.getCachedDuration(fid)

	res, err := c.ResolveDirectURL(ctx, DirectURLRequest{
		FileID:   fid,
		PickCode: pickCode,
	})
	if err != nil {
		return nil, err
	}
	if res == nil || strings.TrimSpace(res.URL) == "" {
		return nil, fmt.Errorf("115 未返回有效下载地址: %s", fid)
	}
	return &DownloadSource{
		URL:      res.URL,
		Headers:  res.Headers,
		Duration: dur,
		Cached:   res.Cached,
	}, nil
}

// DownloadBytes downloads small files (such as bundled cover images) up to maxBytes from 115,
// reusing pickCodeCache and directURLCache and retrying once if a cached CDN URL returns 403.
func (c *P115Client) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts DownloadOptions) ([]byte, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	fid := strings.TrimSpace(fileID)
	if fid == "" {
		return nil, errors.New("115 文件 ID 不能为空")
	}
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}

	pickCode, ok := c.getCachedPickCode(fid)
	if !ok {
		var err error
		pickCode, err = c.lookupPickCode(ctx, fid)
		if err != nil {
			return nil, err
		}
	}

	fetchURL := func(targetURL string, headers map[string]string) ([]byte, error) {
		reqCtx, cancel := withTimeoutCap(ctx, p115DefaultOpTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range headers {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				req.Header.Set(k, v)
			}
		}
		// Gate only through response headers via OpenDownload so body reads (up to 16 MiB)
		// do not block the 115 API gate slot and CDN failures never pause main API requests.
		resp, err := c.OpenDownload(c.downloadHTTPClient(), req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
		}
		return data, nil
	}

	dlReq := DirectURLRequest{FileID: fid, PickCode: pickCode, UserAgent: p115UserAgentFromContext(ctx), Options: opts}
	for attempt := 0; attempt < 2; attempt++ {
		res, resErr := c.ResolveDirectURL(ctx, dlReq)
		if resErr != nil && !errors.Is(resErr, eerrors.ErrDownloadEmpty) {
			return nil, resErr
		}
		var (
			dlURL     string
			headers   map[string]string
			fromCache bool
		)
		if resErr == nil && res != nil {
			dlURL = strings.TrimSpace(res.URL)
			headers = res.Headers
			fromCache = res.Cached
		}
		if dlURL == "" {
			type imgTarget struct {
				url     string
				headers map[string]string
			}
			imgRes, err := runP115WithContext(ctx, c, func() (imgTarget, error) {
				u, uerr := c.agent.ImageGetUrl(pickCode)
				if uerr != nil {
					return imgTarget{}, uerr
				}
				u = strings.TrimSpace(u)
				hdrs := make(map[string]string, 2)
				if c.agent != nil {
					llc := c.agent.LowlevelClient()
					if ua := strings.TrimSpace(llc.GetUserAgent()); ua != "" {
						hdrs["User-Agent"] = ua
					}
					if cookieStr := formatCookieHeader(llc.ExportCookies(u)); cookieStr != "" {
						hdrs["Cookie"] = cookieStr
					}
				}
				return imgTarget{url: u, headers: hdrs}, nil
			})
			if err != nil {
				return nil, wrapCloudOpError("115 获取图片链接失败", err)
			}
			dlURL = imgRes.url
			headers = imgRes.headers
			fromCache = false
		}
		if strings.TrimSpace(dlURL) == "" {
			return nil, fmt.Errorf("115 下载文件内容失败: %s", fid)
		}
		data, err := fetchURL(dlURL, headers)
		if err == nil {
			return data, nil
		}
		var cdnErr *p115CDNForbiddenError
		if attempt == 0 && fromCache && errors.As(err, &cdnErr) {
			c.InvalidateDirectURL(dlReq)
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("115 下载文件内容失败: %s", fid)
}

// UploadFile uses create-only semantics for both explorer and generated files.
// 115 UploadSample provides no atomic replacement for an existing file.
func (c *P115Client) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.cred == nil {
		return "", &StopRunError{Message: "115 客户端未初始化"}
	}
	pid := strings.TrimSpace(parentDirID)
	if pid == "" || pid == "/" {
		pid = "0"
	}
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", &StopRunError{Message: "上传文件名不能为空"}
	}
	size := int64(len(data))
	if size == 0 {
		return "", errors.New("115 上传文件大小无效: 文件为空")
	}
	if size > llapi.UploadMaxSizeSample {
		return "", fmt.Errorf("115 小文件直传超出单文件上限 (%d > %d): %s", size, llapi.UploadMaxSizeSample, fileName)
	}

	if err := pacer.Act(ctx, "上传文件: "+fileName); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return "dry-run:" + pid + "/" + fileName, nil
	}
	if !isAllDigits(pid) {
		resolved, err := c.ResolveDir(ctx, pid)
		if err != nil {
			return "", err
		}
		pid = resolved
	}

	// Serialize the check and upload so simultaneous submissions from this
	// account also see the preceding upload before creating another copy.
	select {
	case c.uploadSlot <- struct{}{}:
		defer func() { <-c.uploadSlot }()
	case <-ctx.Done():
		return "", wrapStopRun("115 上传已取消", ctx.Err())
	}
	existing, err := c.ListDir(ctx, pid)
	if err != nil {
		return "", err
	}
	for _, e := range existing {
		if strings.EqualFold(e.Name, fileName) {
			return "", fmt.Errorf("115 目标目录已有同名项目 %s，已保留原件，请改名后再上传", fileName)
		}
	}
	// elevengo's UploadSampleInitResp.Err always returns nil, including on an
	// HTTP 200 challenge. Require an upload destination before sending content.
	initSpec := &llapi.UploadSampleInitSpec{}
	err = c.exec(ctx, func() error {
		params := c.agent.LowlevelParams()
		initSpec.Init(pid, fileName, size, &params)
		if err := c.agent.LowlevelClient().CallApi(initSpec, c.http.ctx); err != nil {
			return err
		}
		if strings.TrimSpace(initSpec.Result.Host) == "" {
			err := errors.New("115 未返回上传地址，请检查账号状态")
			c.http.gate.pause(time.Now().Add(p115RiskCooldown), err)
			return err
		}
		return nil
	})
	if err != nil {
		return "", wrapCloudOpError("115 初始化上传失败", err)
	}
	upload := (&llapi.UploadSampleSpec{}).Init(pid, fileName, size, bytes.NewReader(data), &initSpec.Result)
	err = c.exec(withP115OSSUploadRequest(ctx, true), func() error {
		return c.agent.LowlevelClient().CallApi(upload, c.http.ctx)
	})
	if err != nil {
		var ossErr *p115OSSUploadError
		if errors.As(err, &ossErr) {
			return "", fmt.Errorf("115 上传文件失败: %s: %w", fileName, err)
		}
		return "", wrapCloudOpError("115 上传文件失败: "+fileName, err)
	}
	if upload.Result.FileId == "" {
		return "", &StopRunError{Message: "115 未返回上传文件 ID，请先检查目标目录"}
	}
	return upload.Result.FileId, nil
}

func stripCookieQuotes(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func is115ExistError(err error) bool {
	return errors.Is(err, eerrors.ErrExist) || strings.Contains(strings.ToLower(err.Error()), "already exist")
}

var _ FileReplaceClient = (*P115Client)(nil)
var _ SafeDeleteClient = (*P115Client)(nil)

func parse115Stamp(updated, modified string) int64 {
	stamp := strings.TrimSpace(updated)
	if stamp == "" {
		stamp = strings.TrimSpace(modified)
	}
	if stamp == "" {
		return 0
	}
	if mtime, err := strconv.ParseInt(stamp, 10, 64); err == nil {
		return mtime
	}
	if ts, err := time.ParseInLocation("2006-01-02 15:04", stamp, time.FixedZone("CST", 8*60*60)); err == nil {
		return ts.Unix()
	}
	return 0
}

// StatObject fetches live entry metadata, parent directory ID, and optional hash (e.g. "sha1:...") for a 115 object.
func (c *P115Client) StatObject(ctx context.Context, id string) (Entry, string, string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return Entry{}, "", "", err
	}
	if c == nil || c.cred == nil {
		return Entry{}, "", "", &StopRunError{Message: "115 客户端未初始化"}
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return Entry{}, "", "", wrapNotFoundError("115 目标 ID 不能为空", eerrors.ErrNotExist)
	}
	if !isAllDigits(targetID) {
		resolved, err := c.ResolveDir(ctx, targetID)
		if err != nil {
			return Entry{}, "", "", err
		}
		targetID = resolved
	}
	spec := (&llapi.FileGetSpec{}).Init(targetID)
	err := c.exec(ctx, func() error {
		return c.agent.LowlevelClient().CallApi(spec, c.http.ctx)
	})
	if err != nil {
		return Entry{}, "", "", wrapCloudOpError("获取 115 对象属性失败: "+targetID, err)
	}
	if len(spec.Result) == 0 || spec.Result[0] == nil {
		return Entry{}, "", "", wrapNotFoundError("115 目标不存在: "+targetID, eerrors.ErrNotExist)
	}
	f := spec.Result[0]
	isDir := f.FileId == ""
	entryID, parentID := f.FileId, f.CategoryId
	if isDir {
		entryID = f.CategoryId
		parentID = f.ParentId
	}
	if entryID == "" {
		entryID = targetID
	}
	var hash string
	if sha1Hex := strings.ToLower(strings.TrimSpace(f.Sha1)); sha1Hex != "" {
		hash = "sha1:" + sha1Hex
	}
	return Entry{
		ID:       entryID,
		Name:     f.Name,
		IsDir:    isDir,
		Size:     f.Size.Int64(),
		Mtime:    parse115Stamp(f.UpdatedTime, f.ModifiedTime),
		PickCode: strings.TrimSpace(f.PickCode),
		Sha1:     strings.TrimSpace(f.Sha1),
	}, parentID, hash, nil
}

// DeleteFile removes exactly one non-directory file on 115 after verifying its object type.
func (c *P115Client) DeleteFile(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" || targetID == "/" || targetID == "0" {
		return &StopRunError{Message: "拒绝删除 115 根目录或空目标"}
	}
	ent, _, _, err := c.StatObject(ctx, targetID)
	if err != nil {
		return err
	}
	if ent.ID == "0" {
		return &StopRunError{Message: "拒绝删除 115 根目录"}
	}
	if ent.IsDir {
		return fmt.Errorf("115 删除文件失败 (%s): %w", ent.ID, ErrIsDirectory)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除文件: " + targetID
		if ent.Name != "" {
			label = "删除文件: " + ent.Name
		}
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if pacer != nil && (pacer.DelayMin > 0 || pacer.DelayMax > 0) {
		current, _, _, cerr := c.StatObject(ctx, ent.ID)
		if cerr != nil {
			return cerr
		}
		if current.IsDir {
			return fmt.Errorf("115 删除文件失败 (%s): %w", ent.ID, ErrIsDirectory)
		}
	}
	err = c.exec(ctx, func() error {
		return c.agent.FileDelete([]string{ent.ID})
	})
	if err != nil {
		return wrapCloudOpError("115 删除文件失败", err)
	}
	return nil
}

// DeleteEmptyDir removes a 115 directory only after verifying it exists, is not the root CID, and is empty.
func (c *P115Client) DeleteEmptyDir(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" || targetID == "/" || targetID == "0" {
		return &StopRunError{Message: "拒绝删除 115 根目录"}
	}
	if !isAllDigits(targetID) {
		resolved, err := c.ResolveDir(ctx, targetID)
		if err != nil {
			return err
		}
		targetID = resolved
	}
	if targetID == "" || targetID == "0" {
		return &StopRunError{Message: "拒绝删除 115 根目录"}
	}
	ent, _, _, err := c.StatObject(ctx, targetID)
	if err != nil {
		return err
	}
	if ent.ID == "0" {
		return &StopRunError{Message: "拒绝删除 115 根目录"}
	}
	if !ent.IsDir {
		return fmt.Errorf("115 删除目录失败 (%s): %w", targetID, ErrNotDirectory)
	}
	entries, err := c.ListDir(ctx, ent.ID)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("115 删除目录失败 (%s): %w", ent.ID, ErrDirNotEmpty)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除空目录: " + ent.ID
		if ent.Name != "" {
			label = "删除空目录: " + ent.Name
		}
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if pacer != nil && (pacer.DelayMin > 0 || pacer.DelayMax > 0) {
		entries, err = c.ListDir(ctx, ent.ID)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("115 删除目录失败 (%s): %w", ent.ID, ErrDirNotEmpty)
		}
	}
	err = c.exec(ctx, func() error {
		return c.agent.FileDelete([]string{ent.ID})
	})
	if err != nil {
		return wrapCloudOpError("115 删除目录失败", err)
	}
	return nil
}

// ReplaceFile applies an OverwritePolicy to a generated file. With "overwrite" the existing file is first renamed to
// ".kk_bak_<ts>_<name>", the new one uploaded and verified, and the backup deleted; any failure restores the original
// name so the previous file is never lost. UploadFile itself keeps create-only semantics.
func (c *P115Client) ReplaceFile(ctx context.Context, parentDirID, fileName string, data []byte, policy OverwritePolicy, pacer *Pacer) (ReplaceResult, error) {
	if c == nil || c.cred == nil {
		return ReplaceResult{}, &StopRunError{Message: "115 客户端未初始化"}
	}
	return ReplaceFile(ctx, c, c, parentDirID, fileName, data, policy, pacer)
}

// DirectURLCacheStats returns hit/miss counters and cached entry count for this 115 client.
func (c *P115Client) DirectURLCacheStats() DirectURLCacheStats {
	if c == nil || c.directURLCache == nil {
		return DirectURLCacheStats{}
	}
	return c.directURLCache.Stats()
}

// CacheStats returns direct URL cache hits, misses, and current entry count for this 115 client.
func (c *P115Client) CacheStats() (hits, misses int64, size int) {
	stats := c.DirectURLCacheStats()
	return stats.Hits, stats.Misses, stats.Size
}

// ResetDirectURLCache clears cached direct URLs and fileID-to-pickCode mappings for this 115 client.
func (c *P115Client) ResetDirectURLCache() {
	if c == nil {
		return
	}
	if c.directURLCache != nil {
		c.directURLCache.Reset()
	}
	c.pickCodeMu.Lock()
	clear(c.pickCodeCache)
	clear(c.mediaDurationCache)
	c.pickCodeOrder = nil
	c.pickCodeMu.Unlock()
}

// InvalidateDirectURL evicts the cached direct URL matching req (e.g. after an upstream HTTP 403).
func (c *P115Client) InvalidateDirectURL(req DirectURLRequest) {
	if c == nil || c.directURLCache == nil {
		return
	}
	fileID := strings.TrimSpace(req.FileID)
	pickCode := strings.TrimSpace(req.PickCode)
	ua := strings.TrimSpace(req.UserAgent)
	if pickCode == "" && fileID != "" {
		if cachedPC, ok := c.getCachedPickCode(fileID); ok {
			pickCode = cachedPC
		}
	}
	scope := c.StorageInstanceID()
	key := firstNonEmptyStr(pickCode, fileID)
	if key == "" {
		return
	}
	c.directURLCache.InvalidateKey(DirectURLCacheKey{
		Backend:   "115",
		Scope:     scope,
		Key:       key,
		UserAgent: ua,
	})
	if fileID != "" && fileID != key {
		c.directURLCache.InvalidateKey(DirectURLCacheKey{
			Backend:   "115",
			Scope:     scope,
			Key:       fileID,
			UserAgent: ua,
		})
	}
}

// ResolveDirectURL resolves a cached, UA-scoped 115 direct download URL without invoking DownloadCreateTicket.
func (c *P115Client) ResolveDirectURL(ctx context.Context, req DirectURLRequest) (*DirectURLResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	if c.directURLCache == nil {
		c.directURLCache = NewDirectURLCache()
	}

	fileID := strings.TrimSpace(req.FileID)
	pickCode := strings.TrimSpace(req.PickCode)
	ua := strings.TrimSpace(req.UserAgent)
	if ua == "" {
		ua = p115UserAgentFromContext(ctx)
	}

	if pickCode == "" && fileID == "" {
		return nil, errors.New("115 解析直链需要 FileID 或 PickCode")
	}

	if pickCode == "" && fileID != "" {
		if cachedPC, ok := c.getCachedPickCode(fileID); ok {
			pickCode = cachedPC
		} else {
			resolvedPC, err := c.lookupPickCode(ctx, fileID)
			if err != nil {
				return nil, err
			}
			pickCode = resolvedPC
		}
	} else if pickCode != "" && fileID != "" {
		c.setCachedPickCode(fileID, pickCode)
	}

	cacheKey := DirectURLCacheKey{
		Backend:   "115",
		Scope:     c.StorageInstanceID(),
		Key:       firstNonEmptyStr(pickCode, fileID),
		UserAgent: ua,
	}

	return c.directURLCache.Resolve(ctx, cacheKey, func(loadCtx context.Context) (*DirectURLResult, error) {
		callCtx := loadCtx
		if ua != "" {
			callCtx = WithP115UserAgent(loadCtx, ua)
		}
		res, err := runP115WithContext(callCtx, c, func() (*DirectURLResult, error) {
			var dlResult lltypes.DownloadResult
			var err error
			if c.downloadSpecFn != nil {
				dlResult, err = c.downloadSpecFn(c.http.ctx, pickCode)
			} else {
				spec := (&llapi.DownloadSpec{}).Init(pickCode)
				err = c.agent.LowlevelClient().CallApi(spec, c.http.ctx)
				dlResult = spec.Result
			}
			if err != nil {
				return nil, err
			}
			var llc llclient.Client
			if c.agent != nil {
				llc = c.agent.LowlevelClient()
			}
			return buildP115DirectURLResult(dlResult, pickCode, ua, llc)
		})
		if err != nil {
			return nil, sanitizeP115DirectURLError(err)
		}
		return res, nil
	})
}

func (c *P115Client) getCachedPickCode(fileID string) (string, bool) {
	if c == nil || fileID == "" {
		return "", false
	}
	c.pickCodeMu.RLock()
	pc, ok := c.pickCodeCache[fileID]
	c.pickCodeMu.RUnlock()
	return pc, ok && pc != ""
}

func (c *P115Client) getCachedDuration(fileID string) float64 {
	if c == nil || fileID == "" {
		return 0
	}
	c.pickCodeMu.RLock()
	dur := c.mediaDurationCache[fileID]
	c.pickCodeMu.RUnlock()
	return dur
}

func (c *P115Client) setCachedPickCode(fileID, pickCode string) {
	c.setCachedFileMeta(fileID, pickCode, 0, false)
}

func (c *P115Client) setCachedFileMeta(fileID, pickCode string, duration float64, hasDuration bool) {
	if c == nil || fileID == "" || pickCode == "" {
		return
	}
	c.pickCodeMu.Lock()
	defer c.pickCodeMu.Unlock()
	if c.pickCodeCache == nil {
		c.pickCodeCache = make(map[string]string)
	}
	if c.mediaDurationCache == nil {
		c.mediaDurationCache = make(map[string]float64)
	}
	prevPickCode, exists := c.pickCodeCache[fileID]
	if !exists {
		for len(c.pickCodeCache) >= p115PickCodeCacheMax && len(c.pickCodeOrder) > 0 {
			oldest := c.pickCodeOrder[0]
			c.pickCodeOrder = c.pickCodeOrder[1:]
			delete(c.pickCodeCache, oldest)
			delete(c.mediaDurationCache, oldest)
		}
		c.pickCodeOrder = append(c.pickCodeOrder, fileID)
	}
	c.pickCodeCache[fileID] = pickCode
	if hasDuration {
		if duration > 0 || !exists || prevPickCode != pickCode || c.mediaDurationCache[fileID] == 0 {
			c.mediaDurationCache[fileID] = duration
		}
	}
}

func (c *P115Client) lookupPickCode(ctx context.Context, fileID string) (string, error) {
	f, err := runP115WithContext(ctx, c, func() (elevengo.File, error) {
		if c.fileGetFn != nil {
			return c.fileGetFn(c.http.ctx, fileID)
		}
		var out elevengo.File
		err := c.agent.FileGet(fileID, &out)
		return out, err
	})
	if err != nil {
		return "", wrapCloudOpError("115 获取文件属性失败: "+fileID, sanitizeP115ErrorCause(err))
	}
	pc := strings.TrimSpace(f.PickCode)
	if pc == "" {
		return "", fmt.Errorf("115 文件缺少 PickCode: %s", fileID)
	}
	c.setCachedFileMeta(fileID, pc, f.MediaDuration, true)
	return pc, nil
}

func buildP115DirectURLResult(
	dlResult lltypes.DownloadResult,
	pickCode string,
	reqUA string,
	llc llclient.Client,
) (*DirectURLResult, error) {
	if len(dlResult) == 0 {
		return nil, eerrors.ErrDownloadEmpty
	}
	var chosen *lltypes.DownloadInfo
	for _, info := range dlResult {
		if info != nil {
			chosen = info
			break
		}
	}
	if chosen == nil {
		return nil, eerrors.ErrDownloadEmpty
	}
	if size, _ := chosen.FileSize.Int64(); size == 0 {
		return nil, eerrors.ErrDownloadDirectory
	}
	dlURL := strings.TrimSpace(chosen.Url.Url)
	if dlURL == "" {
		return nil, eerrors.ErrDownloadEmpty
	}

	effectiveUA := strings.TrimSpace(reqUA)
	if effectiveUA == "" && llc != nil {
		effectiveUA = strings.TrimSpace(llc.GetUserAgent())
	}

	headers := make(map[string]string, 2)
	if effectiveUA != "" {
		headers["User-Agent"] = effectiveUA
	}
	if llc != nil {
		if cookieStr := formatCookieHeader(llc.ExportCookies(dlURL)); cookieStr != "" {
			headers["Cookie"] = cookieStr
		}
	}

	resolvedPC := strings.TrimSpace(chosen.PickCode)
	if resolvedPC == "" {
		resolvedPC = pickCode
	}

	return &DirectURLResult{
		URL:      dlURL,
		Headers:  headers,
		PickCode: resolvedPC,
	}, nil
}

func formatCookieHeader(cookies map[string]string) string {
	if len(cookies) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cookies))
	for k, v := range cookies {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(cookies[k])
	}
	return b.String()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

var (
	reRedactedURL    = regexp.MustCompile(`https?://[^\s"'<>]+`)
	reRedactedCookie = regexp.MustCompile(`(?i)\b(UID|CID|SEID|KID)=[^;\s"']+`)
)

func sanitizeSensitiveText(msg string) string {
	if msg == "" {
		return ""
	}
	s := reRedactedURL.ReplaceAllString(msg, "[redacted-url]")
	s = reRedactedCookie.ReplaceAllString(s, "$1=[redacted]")
	return s
}

func sanitizeP115ErrorCause(err error) error {
	if err == nil {
		return nil
	}
	var uerr *url.Error
	for errors.As(err, &uerr) && uerr.Err != nil {
		err = uerr.Err
		uerr = nil
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		cleanMsg := sanitizeSensitiveText(stopErr.Message)
		cleanCause := sanitizeP115ErrorCause(stopErr.Err)
		if cleanMsg != stopErr.Message || cleanCause != stopErr.Err {
			return &StopRunError{Message: cleanMsg, Err: cleanCause}
		}
		return err
	}
	raw := err.Error()
	clean := sanitizeSensitiveText(raw)
	if clean != raw {
		return errors.New(clean)
	}
	return err
}

func sanitizeP115DirectURLError(err error) error {
	if err == nil {
		return nil
	}
	cause := sanitizeP115ErrorCause(err)
	return wrapCloudOpError("115 获取下载直链失败", cause)
}
