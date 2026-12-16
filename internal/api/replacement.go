package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
)

func (s *Server) handleListReplacementRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var mediaItemID int64
	if raw := strings.TrimSpace(q.Get("media_item_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			mediaItemID = v
		}
	}
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	items, err := s.engine.ListReplacements(r.Context(), strings.TrimSpace(q.Get("status")), mediaItemID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.ReplacementRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) hydrateExistingVersionFromMediaItem(r *http.Request, mediaItemID int64, existing *replacement.Version) error {
	detail, err := s.library.GetItemDetail(r.Context(), mediaItemID)
	if err != nil {
		return err
	}
	if existing.Number == "" {
		existing.Number = detail.Item.Number
	}
	if existing.Dir == "" {
		existing.Dir = detail.Item.TargetDir
	}
	for _, f := range detail.Files {
		switch f.Kind {
		case "video", "strm":
			existing.Files = append(existing.Files, replacement.VideoFile{
				Path:        f.FilePath,
				FileID:      f.StorageFileID,
				Size:        f.Size,
				Mtime:       f.Mtime,
				Fingerprint: f.Fingerprint, // non-"sha256:" values (work dedup keys) are ignored by Preview
				Quality:     detail.Item.QualityTier,
				HasSubtitle: detail.Item.HasSubtitle,
				Part:        f.Part,
			})
		case "subtitle", "nfo":
			existing.Assets = append(existing.Assets, f.FilePath)
			if existing.AssetIDs == nil {
				existing.AssetIDs = make(map[string]string)
			}
			if f.StorageFileID != "" {
				existing.AssetIDs[f.FilePath] = f.StorageFileID
			}
		}
	}
	for _, a := range detail.Assets {
		if a.Status == "present" && a.LocalPath != "" {
			existing.Assets = append(existing.Assets, a.LocalPath)
			if a.CloudFileID != "" {
				if existing.AssetIDs == nil {
					existing.AssetIDs = make(map[string]string)
				}
				existing.AssetIDs[a.LocalPath] = a.CloudFileID
			}
		}
	}
	return nil
}

func (s *Server) handlePreviewReplacement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		replacement.PreviewRequest
		MediaItemID int64 `json:"media_item_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.MediaItemID > 0 && len(req.Existing.Files) == 0 {
		if err := s.hydrateExistingVersionFromMediaItem(r, req.MediaItemID, &req.Existing); err != nil {
			writeLibraryError(w, err)
			return
		}
	}
	// The outer media_item_id shadows the embedded field during JSON decoding; forward it so Preview can detect
	// assets shared with other works.
	req.PreviewRequest.MediaItemID = req.MediaItemID
	plan, err := s.engine.PreviewReplacement(r.Context(), req.PreviewRequest)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleExecuteReplacement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Plan        *replacement.Plan    `json:"plan"`
		MediaItemID int64                `json:"media_item_id"`
		Existing    *replacement.Version `json:"existing"`
		Incoming    *replacement.Version `json:"incoming"`
		Force       bool                 `json:"force"`
		LibraryRoot string               `json:"library_root"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	plan := req.Plan
	if plan == nil {
		if req.Incoming == nil {
			writeError(w, http.StatusBadRequest, "缺少 plan 或 incoming 参数")
			return
		}
		var ex replacement.Version
		if req.Existing != nil {
			ex = *req.Existing
		}
		if req.MediaItemID > 0 && len(ex.Files) == 0 {
			if err := s.hydrateExistingVersionFromMediaItem(r, req.MediaItemID, &ex); err != nil {
				writeLibraryError(w, err)
				return
			}
		}
		var perr error
		plan, perr = s.engine.PreviewReplacement(r.Context(), replacement.PreviewRequest{
			Existing:    ex,
			Incoming:    *req.Incoming,
			Force:       req.Force,
			LibraryRoot: req.LibraryRoot,
			MediaItemID: req.MediaItemID,
		})
		if perr != nil {
			writeError(w, http.StatusBadRequest, perr.Error())
			return
		}
		if plan.Decision != replacement.DecisionReplace {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "洗版策略未通过: " + strings.Join(plan.Reasons, "; "),
				"plan":  plan,
			})
			return
		}
	}

	res, err := s.engine.ExecuteReplacement(r.Context(), plan, req.MediaItemID)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRestoreReplacement(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.engine.RestoreReplacement(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "洗版记录不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}
