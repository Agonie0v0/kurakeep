package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
)

// BgTaskStatus describes the lifecycle state of a non-blocking background UI task.
type BgTaskStatus string

const (
	BgTaskIdle      BgTaskStatus = "idle"
	BgTaskRunning   BgTaskStatus = "running"
	BgTaskDone      BgTaskStatus = "done"
	BgTaskCancelled BgTaskStatus = "cancelled"
	BgTaskFailed    BgTaskStatus = "failed"
)

// Standard background task kinds shared between backend and frontend pages.
const (
	BgKindRewash           = "rewash"
	BgKindStrmSync         = "strm_sync"
	BgKindDeadlinks        = "deadlinks"
	BgKindRollback         = "rollback"
	BgKindInboxOrganize     = "inbox_organize"
	BgKindReviewApprove     = "review_approve"
	BgKindReviewBatchAssign = "review_batch_assign"
	BgKindArchiveExtract    = "archive_extract"
	BgKindMediaPurge        = "media_purge"
	BgKindMediaRescrape    = "media_rescrape"
	BgKindMediaProbe       = "media_probe"
	BgKindSubtitleBackfill = "subtitle_backfill"
)

const maxBgTaskErrors = 50

// BgTaskSnapshot is the JSON payload returned by GET /api/tasks/bg and 202 async start endpoints.
type BgTaskSnapshot struct {
	Kind        string         `json:"kind"`
	Title       string         `json:"title,omitempty"`
	Running     bool           `json:"running"`
	Cancellable bool           `json:"cancellable"`
	Status      BgTaskStatus   `json:"status"`
	Total       int            `json:"total"`
	Done        int            `json:"done"`
	SubTotal    int            `json:"sub_total,omitempty"`
	SubDone     int            `json:"sub_done,omitempty"`
	Succeeded   int            `json:"succeeded"`
	Failed      int            `json:"failed"`
	Skipped     int            `json:"skipped"`
	Current     string         `json:"current,omitempty"`
	Message     string         `json:"message,omitempty"`
	Errors      []string       `json:"errors,omitempty"`
	StartedAt   int64          `json:"started_at,omitempty"`
	FinishedAt  int64          `json:"finished_at,omitempty"`
	UpdatedAt   int64          `json:"updated_at,omitempty"`
	Meta        map[string]any `json:"meta,omitempty"`
}

func cloneBgTaskSnapshot(s BgTaskSnapshot) BgTaskSnapshot {
	if len(s.Errors) > 0 {
		s.Errors = append([]string(nil), s.Errors...)
	} else {
		s.Errors = nil
	}
	if len(s.Meta) > 0 {
		m := make(map[string]any, len(s.Meta))
		maps.Copy(m, s.Meta)
		s.Meta = m
	}
	return s
}

type bgTaskEntry struct {
	snap   BgTaskSnapshot
	cancel context.CancelFunc
}

// BgTaskRegistry stores per-kind snapshots and cancellation handles for non-blocking background jobs.
type BgTaskRegistry struct {
	mu      sync.RWMutex
	entries map[string]*bgTaskEntry
}

func NewBgTaskRegistry() *BgTaskRegistry {
	return &BgTaskRegistry{
		entries: make(map[string]*bgTaskEntry),
	}
}

// Begin starts tracking a task kind. Returns (snapshot, false) if the same kind is already running.
func (r *BgTaskRegistry) Begin(
	kind, title string,
	total, subTotal int,
	cancellable bool,
	cancel context.CancelFunc,
	meta map[string]any,
) (BgTaskSnapshot, bool) {
	if r == nil {
		return BgTaskSnapshot{Kind: kind, Status: BgTaskIdle}, false
	}
	kind = strings.TrimSpace(kind)
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.entries[kind]; ok && cur != nil && cur.snap.Running {
		return cloneBgTaskSnapshot(cur.snap), false
	}
	now := time.Now().Unix()
	var metaCopy map[string]any
	if len(meta) > 0 {
		metaCopy = make(map[string]any, len(meta))
		maps.Copy(metaCopy, meta)
	}
	snap := BgTaskSnapshot{
		Kind:        kind,
		Title:       title,
		Running:     true,
		Cancellable: cancellable,
		Status:      BgTaskRunning,
		Total:       total,
		SubTotal:    subTotal,
		StartedAt:   now,
		UpdatedAt:   now,
		Meta:        metaCopy,
	}
	r.entries[kind] = &bgTaskEntry{
		snap:   snap,
		cancel: cancel,
	}
	return cloneBgTaskSnapshot(snap), true
}

// Update mutates a running task's progress snapshot atomically.
func (r *BgTaskRegistry) Update(kind string, fn func(*BgTaskSnapshot)) {
	if r == nil || fn == nil {
		return
	}
	kind = strings.TrimSpace(kind)
	r.mu.Lock()
	defer r.mu.Unlock()
	ent := r.entries[kind]
	if ent == nil || !ent.snap.Running {
		return
	}
	fn(&ent.snap)
	if len(ent.snap.Errors) > maxBgTaskErrors {
		ent.snap.Errors = append([]string(nil), ent.snap.Errors[:maxBgTaskErrors]...)
	}
	ent.snap.UpdatedAt = time.Now().Unix()
}

// Finish transitions a task to a terminal status and clears its cancel function.
func (r *BgTaskRegistry) Finish(kind string, status BgTaskStatus, message string, errs []string, fn func(*BgTaskSnapshot)) {
	if r == nil {
		return
	}
	kind = strings.TrimSpace(kind)
	r.mu.Lock()
	defer r.mu.Unlock()
	ent := r.entries[kind]
	if ent == nil {
		ent = &bgTaskEntry{snap: BgTaskSnapshot{Kind: kind}}
		r.entries[kind] = ent
	}
	if fn != nil {
		fn(&ent.snap)
	}
	now := time.Now().Unix()
	ent.snap.Running = false
	ent.snap.Status = status
	if strings.TrimSpace(message) != "" {
		ent.snap.Message = strings.TrimSpace(message)
	}
	if errs != nil {
		if len(errs) > maxBgTaskErrors {
			ent.snap.Errors = append([]string(nil), errs[:maxBgTaskErrors]...)
		} else if len(errs) > 0 {
			ent.snap.Errors = append([]string(nil), errs...)
		} else {
			ent.snap.Errors = nil
		}
	}
	ent.snap.FinishedAt = now
	ent.snap.UpdatedAt = now
	ent.cancel = nil
}

// Get returns a copy of the snapshot for kind (or an idle snapshot if never started).
func (r *BgTaskRegistry) Get(kind string) BgTaskSnapshot {
	kind = strings.TrimSpace(kind)
	if r == nil {
		return BgTaskSnapshot{Kind: kind, Status: BgTaskIdle}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ent, ok := r.entries[kind]; ok && ent != nil {
		return cloneBgTaskSnapshot(ent.snap)
	}
	return BgTaskSnapshot{Kind: kind, Status: BgTaskIdle}
}

// List returns snapshots for all tracked tasks (running tasks sorted first).
func (r *BgTaskRegistry) List() []BgTaskSnapshot {
	if r == nil {
		return []BgTaskSnapshot{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]BgTaskSnapshot, 0, len(r.entries))
	for _, ent := range r.entries {
		if ent == nil || ent.snap.Status == BgTaskIdle {
			continue
		}
		out = append(out, cloneBgTaskSnapshot(ent.snap))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// Cancel triggers the task's cancellation function if running and cancellable.
func (r *BgTaskRegistry) Cancel(kind string) bool {
	if r == nil {
		return false
	}
	kind = strings.TrimSpace(kind)
	r.mu.Lock()
	ent := r.entries[kind]
	if ent == nil || !ent.snap.Running || !ent.snap.Cancellable {
		r.mu.Unlock()
		return false
	}
	cancel := ent.cancel
	ent.snap.Message = "正在停止，等待当前步骤安全完成…"
	ent.snap.UpdatedAt = time.Now().Unix()
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true
}

// Dismiss clears a finished task banner back to idle (no-op if currently running).
func (r *BgTaskRegistry) Dismiss(kind string) bool {
	if r == nil {
		return false
	}
	kind = strings.TrimSpace(kind)
	r.mu.Lock()
	defer r.mu.Unlock()
	ent := r.entries[kind]
	if ent == nil || ent.snap.Running {
		return false
	}
	delete(r.entries, kind)
	return true
}

// BgTasks returns the Engine's shared background task tracker.
func (e *Engine) BgTasks() *BgTaskRegistry {
	if e == nil {
		return nil
	}
	return e.bgTasks
}

// IsEngineBusy reports whether the exclusive run/maintenance lock is currently held.
func (e *Engine) IsEngineBusy() bool {
	if e == nil {
		return false
	}
	return e.Status().Running
}

// RunBgTracked runs fn in a lifecycle-tracked background goroutine tied to the Engine's shutdown context.
func (e *Engine) RunBgTracked(fn func(ctx context.Context)) {
	if e == nil || fn == nil {
		return
	}
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		fn(e.effectiveCtx())
	}()
}

// StartApproveReviewBatchAsync validates and launches review batch approval asynchronously in the background.
func (e *Engine) StartApproveReviewBatchAsync(ids []int64, dryRun bool, planIDs map[int64]int64) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if len(ids) == 0 {
		return nil, errors.New("ids 不能为空")
	}
	if !dryRun && len(planIDs) == 0 {
		return nil, ErrNoValidSnapshot
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrAlreadyRunning)
	}

	idsCopy := append([]int64(nil), ids...)
	var planCopy map[int64]int64
	if len(planIDs) > 0 {
		planCopy = make(map[int64]int64, len(planIDs))
		maps.Copy(planCopy, planIDs)
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	title := "批量入库待确认"
	if dryRun {
		title = "批量试运行待确认"
	}
	snap, ok := e.bgTasks.Begin(BgKindReviewApprove, title, len(idsCopy), 0, true, cancel, map[string]any{
		"dry_run": dryRun,
	})
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		approved, failed, errs := e.ApproveReviewBatchVersions(taskCtx, idsCopy, dryRun, planCopy)
		status := BgTaskDone
		msg := ""
		if taskCtx.Err() != nil {
			status = BgTaskCancelled
			msg = fmt.Sprintf("已停止：成功 %d，未完成/失败 %d", approved, failed)
		} else if failed > 0 && approved == 0 {
			status = BgTaskFailed
			msg = fmt.Sprintf("批量处理失败：%d 项未通过", failed)
		} else if failed > 0 {
			msg = fmt.Sprintf("部分完成：成功 %d，失败 %d", approved, failed)
		} else if dryRun {
			msg = fmt.Sprintf("模拟整理完成：共通过 %d 项", approved)
		} else {
			msg = fmt.Sprintf("批量入库完成：共入库 %d 项", approved)
		}
		e.bgTasks.Finish(BgKindReviewApprove, status, msg, errs, func(s *BgTaskSnapshot) {
			s.Done = approved + failed + s.Skipped
			s.Succeeded = approved
			s.Failed = failed
			s.Current = ""
			if s.Skipped > 0 && taskCtx.Err() == nil && failed == 0 {
				if dryRun {
					s.Message = fmt.Sprintf("模拟整理完成：共通过 %d 项，跳过 %d 项", approved, s.Skipped)
				} else {
					s.Message = fmt.Sprintf("批量入库完成：共入库 %d 项，跳过已执行 %d 项", approved, s.Skipped)
				}
			}
		})
	})

	return &snap, nil
}
