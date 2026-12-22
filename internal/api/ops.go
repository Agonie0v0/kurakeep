package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListRunActions(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的运行记录 ID")
		return
	}
	items, err := s.db.ListRunActions(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.RunAction{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRollbackRun(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的运行记录 ID")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "请确认回滚操作 (confirm: true)")
		return
	}

	res, err := s.engine.RollbackRun(r.Context(), id)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRollbackRunStart(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的运行记录 ID")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "请确认回滚操作 (confirm: true)")
		return
	}

	snap, err := s.engine.StartRollbackRunAsync(id)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items, err := s.db.ListBackups()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.BackupInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"backup_dir": s.db.BackupDir(),
		"enabled":    cfg.Backup.Enabled,
		"hour":       cfg.Backup.Hour,
		"keep_count": cfg.Backup.KeepCount,
	})
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	info, err := s.db.CreateBackup(r.Context(), "manual")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"item": info,
	})
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	targetPath, err := s.db.BackupFilePath(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if st, statErr := os.Stat(targetPath); statErr != nil || st.IsDir() {
		writeError(w, http.StatusNotFound, "备份文件不存在")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(targetPath)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	http.ServeFile(w, r, targetPath)
}

var errLibraryBusyForRestore = errors.New("媒体库正在执行扫描或回填任务，请稍后再试")

func (s *Server) isLibraryBusy() bool {
	if s == nil || s.library == nil {
		return false
	}
	if busy, ok := any(s.library).(interface{ IsBusy() bool }); ok {
		return busy.IsBusy()
	}
	return false
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "恢复数据库前请传入 confirm: true 确认")
		return
	}

	targetPath, err := s.db.BackupFilePath(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if st, statErr := os.Stat(targetPath); statErr != nil || st.IsDir() {
		writeError(w, http.StatusNotFound, "备份文件不存在")
		return
	}

	if s.isLibraryBusy() {
		writeError(w, http.StatusConflict, errLibraryBusyForRestore.Error())
		return
	}

	var preRestoreName string
	s.configMu.Lock()
	defer s.configMu.Unlock()

	lockErr := s.engine.WithMaintenanceLock(func() error {
		if s.isLibraryBusy() {
			return errLibraryBusyForRestore
		}
		if preInfo, bErr := s.db.CreateBackup(r.Context(), "pre-restore"); bErr != nil {
			return bErr
		} else {
			preRestoreName = preInfo.Name
		}
		if err := s.db.ReplaceFromFile(r.Context(), targetPath); err != nil {
			return err
		}
		reloadCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.auth.ReloadSecret(reloadCtx); err != nil {
			return err
		}
		s.invalidateOfflineCache()
		s.invalidateDiagnosticsCache()
		s.invalidateScraperImageCache()
		s.invalidatePlaybackClient()
		s.invalidateInboxCache()
		s.engine.NotifyConfigChanged()
		return nil
	})
	if lockErr != nil {
		if errors.Is(lockErr, engine.ErrMaintenanceBusy) || errors.Is(lockErr, errLibraryBusyForRestore) {
			writeError(w, http.StatusConflict, lockErr.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, lockErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"pre_restore_backup": preRestoreName,
		"message":            "数据库已恢复，登录密钥与运行配置已同步热重载",
	})
}

func (s *Server) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := s.db.DeleteBackup(name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
