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
		callCtx := ctx
		if callCtx == nil {
			callCtx = context.Background()
		}
		seen := make(map[string]struct{})
		prevPageIndex := 0
		for page := 1; page <= p115OfflineMaxPages; page++ {
			if err := checkContextCanceled(ctx); err != nil {
				return OfflineListResult{}, err
			}
			spec := (&llapi.OfflineListSpec{}).Init(page)
			if err := llc.CallApi(spec, callCtx); err != nil {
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

	it, err := c.agent.OfflineIterate()
	if err != nil {
		return OfflineListResult{}, wrapStopRun("115 获取离线任务列表失败", err)
	}
	for _, t := range it.Items() {
		if err := checkContextCanceled(ctx); err != nil {
			return OfflineListResult{}, err
		}
		if t == nil {
			continue
		}
		res.Tasks = append(res.Tasks, OfflineTask{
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

	var opts []*option.OfflineAddOptions
	if strings.TrimSpace(targetDirRef) != "" {
		dirID, err := c.ResolveDir(ctx, targetDirRef)
		if err != nil {
			return nil, err
		}
		if dirID != "" {
			opts = append(opts, option.OfflineAdd().WithSaveDirId(dirID))
		}
	}

	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	rawHashes, err := c.agent.OfflineAddUrl(cleaned, opts...)
	if err != nil {
		return nil, wrapStopRun("115 添加离线任务失败", err)
	}
	return cleanNonEmptyStrings(rawHashes), nil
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
	if err := c.agent.OfflineDelete(cleaned, opts...); err != nil {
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

	if err := c.agent.OfflineClear(flag); err != nil {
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
