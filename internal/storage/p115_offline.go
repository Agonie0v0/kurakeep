package storage

import (
	"context"
	"strings"

	"github.com/deadblue/elevengo"
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	"github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
)

const p115OfflineMaxPages = 1

var _ OfflineClient = (*P115Client)(nil)

// Fetch one page through the same gate as other 115 requests. The SDK's task
// iterator silently swallows errors on subsequent pages.
func (c *P115Client) offlinePage(ctx context.Context, page int) (*types.OfflineListResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}
	spec := (&llapi.OfflineListSpec{}).Init(page)
	err := c.exec(ctx, func() error {
		return c.agent.LowlevelClient().CallApi(spec, c.http.ctx)
	})
	if err != nil {
		return nil, wrapStopRun("115 获取离线任务列表失败", err)
	}
	return &spec.Result, nil
}

func (c *P115Client) ListOfflineSnapshot(ctx context.Context, _ string, _ []string) (OfflineListResult, error) {
	return readOfflineSnapshot(ctx, c.BackendName(), func(page int) (offlinePage, error) {
		data, err := c.offlinePage(ctx, page)
		if err != nil {
			return offlinePage{}, err
		}
		p := offlinePage{index: data.PageIndex, pages: data.PageCount, total: data.TaskCount}
		for _, task := range data.Tasks {
			if task != nil {
				p.tasks = append(p.tasks, mapP115TaskInfo(task))
			}
		}
		return p, nil
	})
}

// ListOfflineTasks returns the first page and account quota for the dashboard.
func (c *P115Client) ListOfflineTasks(ctx context.Context) (OfflineListResult, error) {
	data, err := c.offlinePage(ctx, p115OfflineMaxPages)
	if err != nil {
		return OfflineListResult{}, err
	}
	res := OfflineListResult{Tasks: []OfflineTask{}, Backend: c.BackendName(), QuotaTotal: data.QuotaTotal, QuotaRemain: data.QuotaRemain}
	seen := make(map[string]struct{})
	for _, t := range data.Tasks {
		if t == nil {
			continue
		}
		mapped := mapP115TaskInfo(t)
		key := p115OfflineDedupKey(mapped)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		res.Tasks = append(res.Tasks, mapped)
	}
	return res, nil
}

// AddOfflineURLs submits download URLs (magnet/ed2k/http) to 115 offline downloader.
func (c *P115Client) AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) ([]string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.cred == nil {
		return nil, &StopRunError{Message: "115 客户端未初始化"}
	}

	cleaned := cleanNonEmptyStrings(urls)
	if len(cleaned) == 0 {
		return []string{}, nil
	}

	trimmedTarget := strings.TrimSpace(targetDirRef)
	if isP115RootOfflineRef(trimmedTarget) {
		return nil, &StopRunError{Message: "离线下载不能保存到 115 根目录 (0)，请选择具体网盘目录或先配置收件箱"}
	}

	dirID, err := c.ResolveDir(ctx, trimmedTarget)
	if err != nil {
		return nil, wrapStopRun("115 解析离线保存目录失败", err)
	}
	if isP115RootOfflineRef(dirID) {
		return nil, &StopRunError{Message: "离线下载不能保存到 115 根目录 (0)，请选择具体网盘目录或先配置收件箱"}
	}
	opts := []*option.OfflineAddOptions{option.OfflineAdd().WithSaveDirId(dirID)}

	rawHashes, err := runP115WithContext(ctx, c, func() ([]string, error) {
		return c.agent.OfflineAddUrl(cleaned, opts...)
	})
	if err != nil {
		return nil, wrapStopRun("115 添加离线任务失败", err)
	}
	return cleanNonEmptyStrings(rawHashes), nil
}

func isP115RootOfflineRef(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "0" {
		return true
	}
	return strings.Trim(strings.ReplaceAll(trimmed, `\`, "/"), "/") == ""
}

// DeleteOfflineTasks removes one or more 115 offline tasks by info hash.
func (c *P115Client) DeleteOfflineTasks(ctx context.Context, hashes []string, deleteFiles bool) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}

	cleaned := cleanNonEmptyStrings(hashes)
	if len(cleaned) == 0 {
		return nil
	}

	var opts []*option.OfflineDeleteOptions
	if deleteFiles {
		opts = append(opts, option.OfflineDelete().DeleteDownloadedFiles())
	}
	err := c.exec(ctx, func() error {
		return c.agent.OfflineDelete(cleaned, opts...)
	})
	if err != nil {
		return wrapStopRun("115 删除离线任务失败", err)
	}
	return nil
}

// ClearOfflineTasks clears 115 offline tasks matching scope (done|all|failed|running).
func (c *P115Client) ClearOfflineTasks(ctx context.Context, scope string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.cred == nil {
		return &StopRunError{Message: "115 客户端未初始化"}
	}

	normScope, err := NormalizeOfflineScope(scope)
	if err != nil {
		return &StopRunError{Message: err.Error()}
	}

	var flag elevengo.OfflineClearFlag
	switch normScope {
	case OfflineScopeDone:
		flag = elevengo.OfflineClearDone
	case OfflineScopeAll:
		flag = elevengo.OfflineClearAll
	case OfflineScopeFailed:
		flag = elevengo.OfflineClearFailed
	case OfflineScopeRunning:
		flag = elevengo.OfflineClearRunning
	}

	err = c.exec(ctx, func() error {
		return c.agent.OfflineClear(flag)
	})
	if err != nil {
		return wrapStopRun("115 清理离线任务失败", err)
	}
	return nil
}

func mapP115TaskInfo(t *types.TaskInfo) OfflineTask {
	return OfflineTask{
		InfoHash:   t.InfoHash,
		Name:       t.Name,
		Size:       t.Size,
		Status:     t.Status,
		StatusText: mapP115OfflineStatus(t.Status),
		Percent:    clampPercent(t.Percent),
		URL:        t.Url,
		FileID:     t.FileId,
		DirID:      t.DirId,
		AddTime:    t.AddTime,
		UpdateTime: t.UpdateTime,
	}
}

func p115OfflineDedupKey(t OfflineTask) string {
	if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
		return "h:" + h
	}
	return "u:" + strings.TrimSpace(t.URL) + "|" + strings.TrimSpace(t.Name)
}

func mapP115OfflineStatus(status int) string {
	switch {
	case status == 2:
		return OfflineStatusDone
	case status < 0:
		return OfflineStatusFailed
	default:
		return OfflineStatusRunning
	}
}
