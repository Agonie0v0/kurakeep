package storage

import (
	"context"
	"strings"

	"github.com/deadblue/elevengo"
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	"github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
)

const p115OfflineMaxPages = 5

var _ OfflineClient = (*P115Client)(nil)

// ListOfflineTasks lists all 115 offline download tasks and account quota metadata.
func (c *P115Client) ListOfflineTasks(ctx context.Context) (OfflineListResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return OfflineListResult{}, err
	}
	if c == nil || c.agent == nil {
		return OfflineListResult{}, &StopRunError{Message: "115 客户端未初始化"}
	}

	res := OfflineListResult{
		Tasks:   []OfflineTask{},
		Backend: c.BackendName(),
	}

	// OfflineIterate hides QuotaTotal/QuotaRemain and TaskInfo timestamps/dir_id,
	// so call the identical OfflineListSpec via LowlevelClient when available.
	if llc := c.agent.LowlevelClient(); llc != nil {
		seen := make(map[string]struct{})
		prevPageIndex := 0
		for page := 1; page <= p115OfflineMaxPages; page++ {
			if err := checkContextCanceled(ctx); err != nil {
				return OfflineListResult{}, err
			}
			spec := (&llapi.OfflineListSpec{}).Init(page)
			err := execP115WithContext(ctx, func() error {
				callCtx, cancel := withTimeoutCap(ctx, p115DefaultOpTimeout)
				defer cancel()
				return llc.CallApi(spec, callCtx)
			})
			if err != nil {
				return OfflineListResult{}, wrapStopRun("115 获取离线任务列表失败", err)
			}
			if page == 1 {
				res.QuotaTotal = spec.Result.QuotaTotal
				res.QuotaRemain = spec.Result.QuotaRemain
			}
			newCount := 0
			for _, t := range spec.Result.Tasks {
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
				newCount++
			}
			curPage := spec.Result.PageIndex
			if curPage > 0 && (curPage < page || curPage <= prevPageIndex) {
				break
			}
			if curPage > 0 {
				prevPageIndex = curPage
			}
			if newCount == 0 || page >= spec.Result.PageCount || spec.Result.PageCount <= 0 {
				break
			}
		}
		return res, nil
	}

	tasks, err := runP115WithContext(ctx, func() ([]OfflineTask, error) {
		it, err := c.agent.OfflineIterate()
		if err != nil {
			return nil, err
		}
		var out []OfflineTask
		for _, t := range it.Items() {
			if err := checkContextCanceled(ctx); err != nil {
				return nil, err
			}
			if t == nil {
				continue
			}
			out = append(out, OfflineTask{
				InfoHash:   t.InfoHash,
				Name:       t.Name,
				Size:       t.Size,
				Status:     t.Status,
				StatusText: mapP115OfflineStatus(t.Status),
				Percent:    clampPercent(t.Percent),
				URL:        t.Url,
				FileID:     t.FileId,
			})
		}
		return out, nil
	})
	if err != nil {
		return OfflineListResult{}, wrapStopRun("115 获取离线任务列表失败", err)
	}
	res.Tasks = append(res.Tasks, tasks...)
	return res, nil
}

// AddOfflineURLs submits download URLs (magnet/ed2k/http) to 115 offline downloader.
func (c *P115Client) AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) ([]string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.agent == nil {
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

	rawHashes, err := runP115WithContext(ctx, func() ([]string, error) {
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
	if c == nil || c.agent == nil {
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
	err := execP115WithContext(ctx, func() error {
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
	if c == nil || c.agent == nil {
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

	err = execP115WithContext(ctx, func() error {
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
