package storage

import (
	"context"
	"errors"
	"fmt"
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
