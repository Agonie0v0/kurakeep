package library

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

const (
	defaultWatchTickInterval = 10 * time.Second
	defaultWatchIntervalSec  = 300
	minCloudWatchIntervalSec = 1800
)

func isCloudWatchBackend(backend string) bool {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case config.Backend115, config.BackendCD2:
		return true
	default:
		return false
	}
}

func normalizeWatchIntervalSec(backend string, intervalSec int) int {
	if intervalSec <= 0 {
		intervalSec = defaultWatchIntervalSec
	}
	if isCloudWatchBackend(backend) && intervalSec < minCloudWatchIntervalSec {
		return minCloudWatchIntervalSec
	}
	return intervalSec
}

// IsBusy reports whether any root scan/mutation reservation or asset backfill job is active.
func (s *Service) IsBusy() bool {
	if s == nil {
		return false
	}
	s.scanMu.Lock()
	scanBusy := len(s.scanning) > 0
	s.scanMu.Unlock()
	if scanBusy {
		return true
	}
	s.backfillMu.Lock()
	backfillBusy := s.backfill.Running
	s.backfillMu.Unlock()
	return backfillBusy
}

// StartScheduler starts a background loop that polls enabled library_roots with WatchEnabled=true
// and triggers incremental scans whenever (now - LastScannedAt) >= WatchIntervalSec.
// Calling StartScheduler while already running is a no-op.
func (s *Service) StartScheduler(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.schedMu.Lock()
	if s.schedCancel != nil {
		s.schedMu.Unlock()
		return
	}
	sctx, cancel := context.WithCancel(ctx)
	s.schedCancel = cancel
	s.schedWG.Add(1)
	s.schedMu.Unlock()

	tick := s.opts.WatchTickInterval
	if tick <= 0 {
		tick = defaultWatchTickInterval
	}
	go s.schedulerLoop(sctx, tick)
}

// StopScheduler cancels the background watch scheduler and waits for any active tick to finish.
func (s *Service) StopScheduler() {
	s.schedMu.Lock()
	cancel := s.schedCancel
	s.schedCancel = nil
	s.schedMu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.schedWG.Wait()
}

func (s *Service) schedulerLoop(ctx context.Context, tick time.Duration) {
	defer s.schedWG.Done()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	s.pollWatchedRoots(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollWatchedRoots(ctx)
		}
	}
}

func (s *Service) rootSchedLock(rootID int64) *sync.Mutex {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if s.schedRootLocks == nil {
		s.schedRootLocks = map[int64]*sync.Mutex{}
	}
	mu := s.schedRootLocks[rootID]
	if mu == nil {
		mu = &sync.Mutex{}
		s.schedRootLocks[rootID] = mu
	}
	return mu
}

func (s *Service) syncCategoryWatchedRoots(ctx context.Context) {
	if s.db == nil || ctx.Err() != nil {
		return
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return
	}
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if backend == "" {
		return
	}
	existing, err := s.db.ListLibraryRoots(ctx, "", backend)
	if err != nil {
		return
	}
	for _, cat := range cfg.Categories {
		if ctx.Err() != nil {
			return
		}
		if !cat.Enabled || !cat.WatchEnabled {
			continue
		}
		libDir := strings.TrimSpace(cat.LibraryDir)
		if libDir == "" {
			libDir = strings.TrimSpace(cfg.CategoryLibraryDir(cat.ID))
		}
		if libDir == "" {
			continue
		}
		interval := normalizeWatchIntervalSec(backend, cat.WatchIntervalSec)
		cleanTarget := cleanSlash(libDir)
		matchedIdx := -1
		for i, r := range existing {
			rk := strings.ToLower(strings.TrimSpace(r.RootKind))
			if rk != "" && rk != "library" {
				continue
			}
			if cleanSlash(r.RootPath) == cleanTarget {
				matchedIdx = i
				break
			}
		}
		if matchedIdx < 0 {
			name := strings.TrimSpace(cat.Name)
			if name == "" {
				name = cat.ID
			}
			if created, aErr := s.AddRoot(ctx, RootInput{
				Name:             name,
				CategoryID:       cat.ID,
				Backend:          backend,
				RootKind:         "library",
				RootPath:         libDir,
				OrganizeMode:     cat.OrganizeMode,
				WatchEnabled:     true,
				WatchIntervalSec: interval,
			}); aErr == nil && created != nil {
				existing = append(existing, *created)
			}
			continue
		}
		cur := existing[matchedIdx]
		needUpdate := !cur.WatchEnabled ||
			(cat.WatchIntervalSec > 0 && cur.WatchIntervalSec != interval) ||
			(isCloudWatchBackend(cur.Backend) && cur.WatchIntervalSec < minCloudWatchIntervalSec)
		if !needUpdate {
			continue
		}
		_, _ = s.UpdateRoot(ctx, cur.ID, RootInput{
			Name:             cur.Name,
			CategoryID:       cur.CategoryID,
			Backend:          cur.Backend,
			RootKind:         cur.RootKind,
			RootPath:         cur.RootPath,
			OrganizeMode:     cur.OrganizeMode,
			WatchEnabled:     true,
			WatchIntervalSec: interval,
		})
	}
}

func (s *Service) pollWatchedRoots(ctx context.Context) {
	if s.db == nil || ctx.Err() != nil {
		return
	}
	s.syncCategoryWatchedRoots(ctx)
	roots, err := s.db.ListLibraryRoots(ctx, "", "")
	if err != nil {
		return
	}
	for _, r := range roots {
		if ctx.Err() != nil {
			return
		}
		if !r.WatchEnabled {
			continue
		}

		rootMu := s.rootSchedLock(r.ID)
		rootMu.Lock()

		fresh, ferr := s.db.GetLibraryRoot(ctx, r.ID)
		if ferr != nil || fresh == nil || !fresh.WatchEnabled {
			rootMu.Unlock()
			continue
		}
		fInterval := int64(normalizeWatchIntervalSec(fresh.Backend, fresh.WatchIntervalSec))

		nowUnix := s.now().Unix()
		s.schedMu.Lock()
		lastAttempt := s.schedLastAttempt[r.ID]
		s.schedMu.Unlock()

		effectiveLast := max(fresh.LastScannedAt, lastAttempt)
		if effectiveLast > 0 && nowUnix-effectiveLast < fInterval {
			rootMu.Unlock()
			continue
		}

		s.schedMu.Lock()
		s.schedLastAttempt[r.ID] = nowUnix
		s.schedMu.Unlock()

		_, scanErr := s.ScanRoot(ctx, r.ID)
		rootMu.Unlock()

		if scanErr != nil && !errors.Is(scanErr, ErrBusy) && ctx.Err() != nil {
			return
		}
	}
}
