package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/deadblue/elevengo"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	"github.com/deadblue/elevengo/option"
)

// P115Client implements Client via elevengo against 115 Cloud Web APIs.
type P115Client struct {
	agent *elevengo.Agent
}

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

// NewP115Client initializes an elevengo Agent and imports parsed 115 cookie credentials.
func NewP115Client(cookie string, opts ...*option.AgentOptions) (*P115Client, error) {
	cred, err := Parse115Cookie(cookie)
	if err != nil {
		return nil, err
	}

	var agent *elevengo.Agent
	if len(opts) > 0 {
		agent = elevengo.New(opts...)
	} else {
		agent = elevengo.Default()
	}

	if err := agent.CredentialImport(cred); err != nil {
		return nil, wrapStopRun("115 凭证导入失败", err)
	}
	return &P115Client{agent: agent}, nil
}

// BackendName returns "115".
func (c *P115Client) BackendName() string {
	return "115"
}

// TestConnection verifies 115 account authentication using UserGet.
func (c *P115Client) TestConnection(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	var info elevengo.UserInfo
	if err := c.agent.UserGet(&info); err != nil {
		return wrapStopRun("115 连接测试失败", err)
	}
	return nil
}

// ResolveDir resolves a numeric 115 dir ID directly or looks up a path via DirGetId.
func (c *P115Client) ResolveDir(ctx context.Context, ref string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "/" || trimmed == "0" {
		return "0", nil
	}
	if isAllDigits(trimmed) {
		return trimmed, nil
	}
	dirID, err := c.agent.DirGetId(trimmed)
	if err != nil {
		return "", wrapStopRun("解析 115 目录失败: "+trimmed, err)
	}
	return dirID, nil
}

// ListDir enumerates files and directories inside dirID using FileIterate.
func (c *P115Client) ListDir(ctx context.Context, dirID string) ([]Entry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	targetID := strings.TrimSpace(dirID)
	if targetID == "" || targetID == "/" {
		targetID = "0"
	} else if !isAllDigits(targetID) {
		resolved, err := c.ResolveDir(ctx, targetID)
		if err != nil {
			return nil, err
		}
		targetID = resolved
	}

	it, err := c.agent.FileIterate(targetID)
	if err != nil {
		return nil, wrapStopRun("列举 115 目录失败: "+targetID, err)
	}

	entries := make([]Entry, 0, it.Count())
	for _, f := range it.Items() {
		if ctx != nil && ctx.Err() != nil {
			return nil, &StopRunError{Message: "列举目录已取消", Err: ctx.Err()}
		}
		var mtime int64
		if !f.ModifiedTime.IsZero() {
			mtime = f.ModifiedTime.Unix()
		}
		entries = append(entries, Entry{
			ID:    f.FileId,
			Name:  f.Name,
			IsDir: f.IsDirectory,
			Size:  f.Size,
			Mtime: mtime,
		})
	}
	return entries, nil
}

// Mkdir creates a directory under parentID, returning existing dir ID when target already exists.
func (c *P115Client) Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", &StopRunError{Message: "任务已取消", Err: ctx.Err()}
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

	dirID, err := c.agent.DirMake(pid, name)
	if err != nil {
		if is115ExistError(err) {
			entries, listErr := c.ListDir(ctx, pid)
			if listErr == nil {
				for _, e := range entries {
					if e.IsDir && e.Name == name {
						return e.ID, nil
					}
				}
			}
		}
		return "", wrapStopRun("115 创建目录失败: "+name, err)
	}
	return dirID, nil
}

// Rename renames a file or directory ID on 115.
func (c *P115Client) Rename(ctx context.Context, id, newName string, pacer *Pacer) error {
	if ctx != nil && ctx.Err() != nil {
		return &StopRunError{Message: "任务已取消", Err: ctx.Err()}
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

	if err := c.agent.FileRename(id, newName); err != nil {
		return wrapStopRun("115 重命名失败: "+newName, err)
	}
	return nil
}

// Move moves a file or directory ID into targetDirID on 115.
func (c *P115Client) Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error {
	if ctx != nil && ctx.Err() != nil {
		return &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	if err := pacer.Act(ctx, "移动文件 -> "+targetDirID); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}

	if err := c.agent.FileMove(targetDirID, []string{id}); err != nil {
		return wrapStopRun("115 移动文件失败", err)
	}
	return nil
}

// Delete deletes one or more file/directory IDs on 115.
func (c *P115Client) Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error {
	if len(ids) == 0 {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return &StopRunError{Message: "任务已取消", Err: ctx.Err()}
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

	if err := c.agent.FileDelete(cleaned); err != nil {
		return wrapStopRun("115 删除文件失败", err)
	}
	return nil
}

// GetDownloadSource creates an authenticated 115 download ticket and captures media duration when available.
func (c *P115Client) GetDownloadSource(ctx context.Context, fileID string, _ DownloadOptions) (*DownloadSource, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	var f elevengo.File
	if err := c.agent.FileGet(fileID, &f); err != nil {
		return nil, wrapStopRun("115 获取文件属性失败: "+fileID, err)
	}
	if strings.TrimSpace(f.PickCode) == "" {
		return nil, fmt.Errorf("115 文件缺少 PickCode: %s", fileID)
	}
	var ticket elevengo.DownloadTicket
	if err := c.agent.DownloadCreateTicket(f.PickCode, &ticket); err != nil {
		return nil, wrapStopRun("115 创建下载链接失败: "+f.Name, err)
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
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	var f elevengo.File
	if err := c.agent.FileGet(fileID, &f); err != nil {
		return nil, wrapStopRun("115 获取文件属性失败: "+fileID, err)
	}
	if strings.TrimSpace(f.PickCode) == "" {
		return nil, fmt.Errorf("115 文件缺少 PickCode: %s", fileID)
	}

	var ticket elevengo.DownloadTicket
	if err := c.agent.DownloadCreateTicket(f.PickCode, &ticket); err == nil && strings.TrimSpace(ticket.Url) != "" {
		if body, fetchErr := c.agent.Fetch(ticket.Url); fetchErr == nil {
			defer body.Close()
			data, readErr := io.ReadAll(io.LimitReader(body, maxBytes+1))
			if readErr == nil && int64(len(data)) <= maxBytes {
				return data, nil
			}
		}
		if data, dlErr := fetchBytesWithHeaders(ctx, ticket.Url, ticket.Headers, maxBytes); dlErr == nil {
			return data, nil
		}
	}

	if imgURL, imgErr := c.agent.ImageGetUrl(f.PickCode); imgErr == nil && strings.TrimSpace(imgURL) != "" {
		if body, fetchErr := c.agent.Fetch(imgURL); fetchErr == nil {
			defer body.Close()
			data, readErr := io.ReadAll(io.LimitReader(body, maxBytes+1))
			if readErr != nil {
				return nil, readErr
			}
			if int64(len(data)) > maxBytes {
				return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
			}
			return data, nil
		}
		return fetchBytesWithHeaders(ctx, imgURL, nil, maxBytes)
	}
	return nil, fmt.Errorf("115 下载文件内容失败: %s", fileID)
}

// UploadFile uploads a small cover file into parentDirID via 115 UploadSample, removing any prior duplicate first.
func (c *P115Client) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	pid := strings.TrimSpace(parentDirID)
	if pid == "" || pid == "/" {
		pid = "0"
	}
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", &StopRunError{Message: "上传文件名不能为空"}
	}

	if err := pacer.Act(ctx, "上传封面: "+fileName); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return "dry-run:" + pid + "/" + fileName, nil
	}

	// Avoid 115 auto-generating "poster (1).jpg" when updating covers in place.
	if existing, err := c.ListDir(ctx, pid); err == nil {
		var dupIDs []string
		for _, e := range existing {
			if !e.IsDir && e.Name == fileName {
				dupIDs = append(dupIDs, e.ID)
			}
		}
		if len(dupIDs) > 0 {
			_ = c.agent.FileDelete(dupIDs)
		}
	}

	fileID, err := c.agent.UploadSample(pid, fileName, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		return "", wrapStopRun("115 上传文件失败: "+fileName, err)
	}
	return fileID, nil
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
