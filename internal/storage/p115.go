package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"time"

	"github.com/deadblue/elevengo"
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	"github.com/deadblue/elevengo/option"
)

const (
	p115DefaultOpTimeout = 30 * time.Second
	p115BatchMoveChunk   = 100
)

var _ ExplorerMover = (*P115Client)(nil)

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
	c := &P115Client{cred: cred, uploadSlot: make(chan struct{}, 1)}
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
		for _, f := range spec.Result.Files {
			if f == nil {
				return nil, &StopRunError{Message: "115 目录条目缺失，已停止操作"}
			}
			id, isDir := f.FileId, f.FileId == ""
			if isDir {
				id = f.CategoryId
			}
			mtime := parse115Stamp(f.UpdatedTime, f.ModifiedTime)
			entries = append(entries, Entry{ID: id, Name: f.Name, IsDir: isDir, Size: f.Size.Int64(), Mtime: mtime})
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

// GetDownloadSource creates an authenticated 115 download ticket and captures media duration when available.
func (c *P115Client) GetDownloadSource(ctx context.Context, fileID string, _ DownloadOptions) (*DownloadSource, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	f, err := runP115WithContext(ctx, c, func() (elevengo.File, error) {
		var out elevengo.File
		err := c.agent.FileGet(fileID, &out)
		return out, err
	})
	if err != nil {
		return nil, wrapCloudOpError("115 获取文件属性失败: "+fileID, err)
	}
	if strings.TrimSpace(f.PickCode) == "" {
		return nil, fmt.Errorf("115 文件缺少 PickCode: %s", fileID)
	}
	ticket, err := runP115WithContext(ctx, c, func() (elevengo.DownloadTicket, error) {
		var out elevengo.DownloadTicket
		err := c.agent.DownloadCreateTicket(f.PickCode, &out)
		return out, err
	})
	if err != nil {
		return nil, wrapCloudOpError("115 创建下载链接失败: "+f.Name, err)
	}
	if strings.TrimSpace(ticket.Url) == "" {
		return nil, fmt.Errorf("115 未返回有效下载地址: %s", f.Name)
	}
	return &DownloadSource{
		URL:      ticket.Url,
		Headers:  ticket.Headers,
		Duration: f.MediaDuration,
	}, nil
}

// DownloadBytes downloads small files (such as bundled cover images) up to maxBytes from 115.
func (c *P115Client) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts DownloadOptions) ([]byte, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	f, err := runP115WithContext(ctx, c, func() (elevengo.File, error) {
		var out elevengo.File
		err := c.agent.FileGet(fileID, &out)
		return out, err
	})
	if err != nil {
		return nil, wrapCloudOpError("115 获取文件属性失败: "+fileID, err)
	}
	if strings.TrimSpace(f.PickCode) == "" {
		return nil, fmt.Errorf("115 文件缺少 PickCode: %s", fileID)
	}

	ticket, ticketErr := runP115WithContext(ctx, c, func() (elevengo.DownloadTicket, error) {
		var out elevengo.DownloadTicket
		err := c.agent.DownloadCreateTicket(f.PickCode, &out)
		return out, err
	})
	if ticketErr != nil && !errors.Is(ticketErr, eerrors.ErrDownloadEmpty) {
		return nil, wrapCloudOpError("115 创建下载链接失败", ticketErr)
	}
	url := ticket.Url
	if strings.TrimSpace(url) == "" {
		url, err = runP115WithContext(ctx, c, func() (string, error) {
			return c.agent.ImageGetUrl(f.PickCode)
		})
		if err != nil {
			return nil, wrapCloudOpError("115 获取图片链接失败", err)
		}
	}
	if strings.TrimSpace(url) == "" {
		return nil, fmt.Errorf("115 下载文件内容失败: %s", fileID)
	}
	// Fetch already sends the authenticated headers. A second unguarded HTTP
	// client would replay the same request on timeout or a risk response.
	return runP115WithContext(ctx, c, func() ([]byte, error) {
		body, err := c.agent.Fetch(url)
		if err != nil {
			return nil, err
		}
		defer body.Close()
		data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
		}
		return data, err
	})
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
	err = c.exec(ctx, func() error {
		return c.agent.LowlevelClient().CallApi(upload, c.http.ctx)
	})
	if err != nil {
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
		ID:    entryID,
		Name:  f.Name,
		IsDir: isDir,
		Size:  f.Size.Int64(),
		Mtime: parse115Stamp(f.UpdatedTime, f.ModifiedTime),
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
