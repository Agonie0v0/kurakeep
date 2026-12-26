package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// ScopedOrganizeRequest constrains an organize run to a single source directory and optional overrides.
type ScopedOrganizeRequest struct {
	SourceDir  string
	TargetDir  string
	CategoryID string
	Mode       string
	DryRun     bool
	Trigger    string
}

// RunScopedOrganize executes a single organize pass strictly scoped to req.SourceDir.
func (e *Engine) RunScopedOrganize(ctx context.Context, req ScopedOrganizeRequest) (*db.RunRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	srcDir := strings.TrimSpace(req.SourceDir)
	if srcDir == "" {
		return nil, errors.New("source_dir 不能为空")
	}

	req.SourceDir = srcDir
	req.TargetDir = strings.TrimSpace(req.TargetDir)
	req.CategoryID = strings.ToLower(strings.TrimSpace(req.CategoryID))
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	if req.Mode != "" && !isValidOrganizeMode(req.Mode) {
		return nil, fmt.Errorf("不支持的整理模式: %s", req.Mode)
	}

	if !e.runMu.TryLock() {
		return nil, e.busyError(ErrAlreadyRunning)
	}
	defer e.runMu.Unlock()

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}

	trigger := strings.TrimSpace(req.Trigger)
	if trigger == "" {
		trigger = "scoped"
	}

	rec, err := e.initRunState(cfg, req.DryRun, trigger)
	if err != nil {
		return nil, err
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	e.setCancelFunc(runCancel)
	e.hub.PublishStatus(e.Status())

	runErr := e.executeRunWithScope(runCtx, rec, cfg, req.DryRun, &req)
	return rec, runErr
}

func isValidOrganizeMode(mode string) bool {
	switch mode {
	case config.OrganizeModeMove,
		config.OrganizeModeReorganize,
		config.OrganizeModeCopy,
		config.OrganizeModeHardlink,
		config.OrganizeModeSymlink,
		config.OrganizeModeInplace:
		return true
	default:
		return false
	}
}

func isAllASCIIDigits(s string) bool {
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

func resolveScopedTargetLibID(
	ctx context.Context,
	client storage.Client,
	targetDir string,
	pacer *storage.Pacer,
	runID int64,
	backend string,
) (string, error) {
	trimmed := strings.TrimSpace(targetDir)
	isNumericCID := !isPathBasedBackend(backend) && isAllASCIIDigits(trimmed)
	id, err := client.ResolveDir(ctx, trimmed)
	if err == nil {
		if _, listErr := client.ListDir(ctx, id); listErr == nil || !isNotFoundError(listErr) {
			return id, nil
		} else if isNumericCID {
			return "", fmt.Errorf("目标目录 ID (%s) 不存在: %w", trimmed, listErr)
		}
	} else if !isNotFoundError(err) || isNumericCID {
		return "", err
	}
	rootID, rootErr := client.ResolveDir(ctx, "/")
	if rootErr != nil {
		if err != nil {
			return "", err
		}
		return "", rootErr
	}
	ensuredID, _, _, ensErr := ensureTargetDirWithActions(ctx, client, rootID, trimmed, pacer, runID, backend, 1)
	if ensErr != nil {
		return "", ensErr
	}
	return ensuredID, nil
}

func (e *Engine) collectScopedSourceItems(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	req ScopedOrganizeRequest,
) ([]inboxWorkItem, map[string]struct{}, error) {
	backend := effectiveBackendName(cfg, client)
	isCD2 := isPathBasedBackend(client.BackendName())
	reserved, _ := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)

	sourceID, err := client.ResolveDir(ctx, req.SourceDir)
	if err != nil {
		return nil, reserved, err
	}
	artMatch, artErr := e.resolveArticleSubtree(ctx, client, cfg, req.SourceDir, sourceID, "")
	if artErr != nil {
		return nil, reserved, artErr
	}
	normSourceDirID := normalizeReservedID(sourceID, isCD2)
	entries, err := client.ListDir(ctx, sourceID)
	if err != nil {
		return nil, reserved, err
	}

	normSourceID := normalizeSourceID(backend, sourceID)
	routeHint := req.CategoryID
	if routeHint == "" {
		routeHint = resolveEffectiveRoute(cfg, backend, normSourceID, "mixed")
	}

	var filtered []storage.Entry
	for _, entry := range entries {
		if entry.IsDir {
			normChild := normalizeReservedID(entry.ID, isCD2)
			if normChild != normSourceDirID && isReservedDirEntry(entry.ID, true, reserved, isCD2) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(entry.Name), ".kurakeep_recycle") {
				continue
			}
		}
		entryCopy := entry
		entryCopy.ID = normalizeSourceID(backend, entry.ID)
		filtered = append(filtered, entryCopy)
	}
	grouped := groupDirectoryEntries(filtered, cfg, backend, req.SourceDir, sourceID, routeHint, artMatch.article)
	items := make([]inboxWorkItem, 0, len(grouped))
	for _, gw := range grouped {
		items = append(items, gw.item)
	}
	return items, reserved, nil
}
