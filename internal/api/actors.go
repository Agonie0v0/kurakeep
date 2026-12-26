package api

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/actor"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

func writeActorError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, actor.ErrActorNotFound):
		writeError(w, http.StatusNotFound, "演员记录不存在")
	case errors.Is(err, actor.ErrInvalidActorID), errors.Is(err, actor.ErrActorNameEmpty), errors.Is(err, actor.ErrEmbyNotConfigured):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, actor.ErrBackfillRunning), errors.Is(err, actor.ErrAvatarScrapeRunning):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleSyncActors(w http.ResponseWriter, r *http.Request) {
	res, err := s.actors.SyncFromLibrary(r.Context())
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListActors(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		query = strings.TrimSpace(q.Get("query"))
	}
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			limit = v
		}
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			offset = v
		}
	}
	items, err := s.actors.ListActors(r.Context(), actor.ListQuery{
		Query:      query,
		SyncStatus: strings.TrimSpace(q.Get("sync_status")),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		writeActorError(w, err)
		return
	}
	if items == nil {
		items = []actor.ActorView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUpsertActor(w http.ResponseWriter, r *http.Request) {
	var in actor.ActorInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.actors.UpsertActor(r.Context(), in)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleGetActor(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.actors.GetActor(r.Context(), id)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handlePatchActor(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var patch struct {
		Name      *string   `json:"name"`
		Aliases   *[]string `json:"aliases"`
		AvatarURL *string   `json:"avatar_url"`
		Bio       *string   `json:"bio"`
		TMDBID    *string   `json:"tmdb_id"`
		Photos    *[]string `json:"photos"`
	}
	if err := readJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cur, err := s.actors.GetActor(r.Context(), id)
	if err != nil {
		writeActorError(w, err)
		return
	}

	in := actor.ActorInput{
		ID:        id,
		Name:      cur.Name,
		Aliases:   cur.Aliases,
		AvatarURL: cur.AvatarURL,
		Bio:       cur.Bio,
		TMDBID:    cur.TMDBID,
		Photos:    cur.Photos,
	}
	if patch.Name != nil {
		in.Name = *patch.Name
	}
	if patch.Aliases != nil {
		in.Aliases = *patch.Aliases
	}
	if patch.AvatarURL != nil {
		in.AvatarURL = *patch.AvatarURL
	}
	if patch.Bio != nil {
		in.Bio = *patch.Bio
	}
	if patch.TMDBID != nil {
		in.TMDBID = *patch.TMDBID
	}
	if patch.Photos != nil {
		in.Photos = *patch.Photos
	}

	updated, err := s.actors.UpsertActor(r.Context(), in)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func parseActorQueryBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func (s *Server) handleDeleteActor(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	removeFromMedia := parseActorQueryBool(q.Get("remove_from_media"))
	addToBlacklist := parseActorQueryBool(q.Get("add_to_blacklist"))
	if removeFromMedia || addToBlacklist {
		res, err := s.actors.BatchDeleteActorsWithOptions(r.Context(), []int64{id}, removeFromMedia, addToBlacklist)
		if err != nil {
			writeActorError(w, err)
			return
		}
		if res.Deleted == 0 {
			writeActorError(w, sql.ErrNoRows)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"deleted":         res.Deleted,
			"affected_movies": res.AffectedMovies,
			"blacklisted":     res.Blacklisted,
			"nfo_synced":      res.NFOSynced,
			"nfo_warnings":    res.NFOWarnings,
		})
		return
	}
	if err := s.actors.DeleteActor(r.Context(), id); err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleBatchDeleteActors(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs             []int64 `json:"ids"`
		RemoveFromMedia *bool   `json:"remove_from_media"`
		AddToBlacklist  bool    `json:"add_to_blacklist"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	hasPositiveID := false
	for _, id := range req.IDs {
		if id > 0 {
			hasPositiveID = true
			break
		}
	}
	if !hasPositiveID {
		writeError(w, http.StatusBadRequest, "ids 不能为空")
		return
	}
	removeFromMedia := true
	if req.RemoveFromMedia != nil {
		removeFromMedia = *req.RemoveFromMedia
	}
	res, err := s.actors.BatchDeleteActorsWithOptions(r.Context(), req.IDs, removeFromMedia, req.AddToBlacklist)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetActorAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.actors.GetActor(r.Context(), id)
	if err != nil {
		writeActorError(w, err)
		return
	}

	if avatarPath := s.actors.ResolveAvatarPath(detail.ID, detail.AvatarCache); avatarPath != "" {
		if data, rerr := os.ReadFile(avatarPath); rerr == nil && len(data) > 0 {
			if !writeSafeImageResponse(w, data, "private, max-age=3600") {
				writeError(w, http.StatusUnsupportedMediaType, "不支持的头像图片格式")
			}
			return
		}
	}

	if avatarURL := strings.TrimSpace(detail.AvatarURL); avatarURL != "" {
		var (
			data []byte
			ferr error
		)
		useProxy := false
		if s.db != nil {
			if cfg, cerr := s.db.LoadConfig(r.Context()); cerr == nil && strings.TrimSpace(cfg.Scraper.ProxyURL) != "" {
				useProxy = true
			}
		}
		if useProxy {
			data, ferr = s.actors.DownloadRemoteAvatar(r.Context(), avatarURL)
		} else {
			data, ferr = fetchRemoteImage(r.Context(), avatarURL)
		}
		if ferr == nil && len(data) > 0 {
			if _, ok := tpdb.SafeRasterImageMIME(http.DetectContentType(data)); !ok {
				writeError(w, http.StatusUnsupportedMediaType, "不支持的头像图片格式")
				return
			}
			_ = s.actors.CacheActorAvatar(r.Context(), detail.ID, avatarURL, data)
			if !writeSafeImageResponse(w, data, "private, max-age=3600") {
				writeError(w, http.StatusUnsupportedMediaType, "不支持的头像图片格式")
			}
			return
		}
		if errors.Is(ferr, tpdb.ErrUnsupportedImageType) || errors.Is(ferr, actor.ErrUnsupportedAvatarType) {
			writeError(w, http.StatusUnsupportedMediaType, "不支持的头像图片格式")
			return
		}
	}

	writeError(w, http.StatusNotFound, "暂无演员头像")
}

func (s *Server) handleListActorConflicts(w http.ResponseWriter, r *http.Request) {
	conflicts, err := s.actors.FindConflicts(r.Context())
	if err != nil {
		writeActorError(w, err)
		return
	}
	if conflicts == nil {
		conflicts = []db.ActorConflict{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": conflicts})
}

func (s *Server) handlePreviewActorMerge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID  int64   `json:"target_id"`
		SourceIDs []int64 `json:"source_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.TargetID <= 0 {
		writeError(w, http.StatusBadRequest, "target_id 无效")
		return
	}
	preview, err := s.actors.PreviewMerge(r.Context(), req.TargetID, req.SourceIDs)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleMergeActors(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID  int64   `json:"target_id"`
		SourceIDs []int64 `json:"source_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.TargetID <= 0 {
		writeError(w, http.StatusBadRequest, "target_id 无效")
		return
	}
	preview, err := s.actors.MergeActors(r.Context(), req.TargetID, req.SourceIDs)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"preview": preview,
	})
}

func (s *Server) handleStartActorEmbySync(w http.ResponseWriter, r *http.Request) {
	var opts actor.EmbyBackfillOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	st, err := s.actors.StartEmbyBackfill(r.Context(), opts)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetActorEmbySyncStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.actors.GetEmbySyncStatus())
}

func (s *Server) handleCancelActorEmbySync(w http.ResponseWriter, _ *http.Request) {
	s.actors.CancelEmbyBackfill()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": s.actors.GetEmbySyncStatus(),
	})
}

func (s *Server) handleStartActorAvatarScrape(w http.ResponseWriter, r *http.Request) {
	var opts actor.ActorAvatarScrapeOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	st, err := s.actors.StartAvatarScrape(r.Context(), opts)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetActorAvatarScrapeStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.actors.GetAvatarScrapeStatus())
}

func (s *Server) handleCancelActorAvatarScrape(w http.ResponseWriter, _ *http.Request) {
	s.actors.CancelAvatarScrape()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": s.actors.GetAvatarScrapeStatus(),
	})
}

func (s *Server) handleScrapeSingleActorAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Providers  []string `json:"providers,omitempty"`
		Force      *bool    `json:"force,omitempty"`
		PushToEmby bool     `json:"push_to_emby,omitempty"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	force := true
	if req.Force != nil {
		force = *req.Force
	}
	res, err := s.actors.ScrapeActorAvatarWithOptions(r.Context(), id, req.Providers, force, req.PushToEmby)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSyncSingleActorEmby(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		PushToEmby *bool `json:"push_to_emby"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	pushToEmby := true
	if req.PushToEmby != nil {
		pushToEmby = *req.PushToEmby
	}
	res, err := s.actors.SyncSingleActorWithEmby(r.Context(), id, pushToEmby)
	if err != nil {
		writeActorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
