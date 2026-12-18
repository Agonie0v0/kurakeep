package api

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/go-chi/chi/v5"
)

func parsePathInt64(r *http.Request, param string) (int64, error) {
	raw := strings.TrimSpace(chi.URLParam(r, param))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("无效的 ID 参数")
	}
	return id, nil
}

func writeLibraryError(w http.ResponseWriter, err error) {
	var partialErr *library.RemoveRootPartialError
	if errors.As(err, &partialErr) {
		status := http.StatusInternalServerError
		if errors.Is(err, library.ErrOpsBudgetExceeded) || errors.Is(err, library.ErrIdentityConflict) || errors.Is(err, library.ErrStorageMismatch) {
			status = http.StatusConflict
		} else {
			var stop *storage.StopRunError
			if errors.As(err, &stop) {
				status = http.StatusConflict
			}
		}
		writeJSON(w, status, map[string]any{
			"error":           err.Error(),
			"deleted_files":   partialErr.Result.DeletedFiles,
			"remaining_files": partialErr.Result.RemainingFiles,
			"remaining_items": partialErr.Result.RemainingItems,
			"root_removed":    partialErr.Result.RootRemoved,
		})
		return
	}
	switch {
	case errors.Is(err, library.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, library.ErrBusy), errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, library.ErrIdentityConflict), errors.Is(err, library.ErrStorageMismatch), errors.Is(err, library.ErrConfirmStale), errors.Is(err, library.ErrOpsBudgetExceeded), errors.Is(err, storage.ErrAlreadyExists):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, library.ErrInvalidArgument), errors.Is(err, library.ErrConfirmRequired), errors.Is(err, library.ErrUnsupported):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, library.ErrRootOffline):
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleListMediaRoots(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	roots, err := s.library.ListRoots(r.Context(), strings.TrimSpace(q.Get("category_id")), strings.TrimSpace(q.Get("backend")))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if roots == nil {
		roots = []db.LibraryRoot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": roots})
}

func (s *Server) handleCreateMediaRoot(w http.ResponseWriter, r *http.Request) {
	var in library.RootInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	root, err := s.library.AddRoot(r.Context(), in)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, root)
}

func (s *Server) handleUpdateMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in library.RootInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	root, err := s.library.UpdateRoot(r.Context(), id, in)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, root)
}

func (s *Server) handleDeleteMediaRootPreview(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	preview, err := s.library.PrepareRemoveRoot(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleDeleteMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req library.RemoveRootOptions
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	q := r.URL.Query()
	if parseQueryBool(q.Get("delete_files")) {
		req.DeleteFiles = true
	}
	if parseQueryBool(q.Get("confirm")) {
		req.Confirm = true
	}
	if parseQueryBool(q.Get("delete_index_items")) {
		req.DeleteIndexItems = true
	}
	if v := strings.TrimSpace(q.Get("confirm_storage_scope")); v != "" {
		req.ConfirmStorageScope = v
	}
	if v := strings.TrimSpace(q.Get("confirm_root_path")); v != "" {
		req.ConfirmRootPath = v
	}
	if v := strings.TrimSpace(q.Get("confirm_manifest_version")); v != "" {
		req.ConfirmManifestVersion = v
	}

	if err := s.library.RemoveRootWithOptions(r.Context(), id, req); err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleScanMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req library.ScanOptions
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ScanRootWithOptions(r.Context(), id, req)
	if err != nil {
		if errors.Is(err, library.ErrRootOffline) && res != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":  err.Error(),
				"result": res,
			})
			return
		}
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListMediaItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := 1
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page"))); err == nil && v > 0 {
		page = v
	}
	pageSize := 25
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page_size"))); err == nil && v > 0 {
		pageSize = v
	}
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "root_id 参数无效")
			return
		}
		rootID = v
	}
	var hasSub *bool
	if raw := strings.TrimSpace(q.Get("has_subtitle")); raw != "" {
		b := parseQueryBool(raw)
		hasSub = &b
	}
	var minRating float64
	if raw := strings.TrimSpace(q.Get("min_rating")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			writeError(w, http.StatusBadRequest, "min_rating 参数无效")
			return
		}
		minRating = v
	}

	items, total, err := s.library.ListItems(r.Context(), db.MediaFilter{
		Page:             page,
		PageSize:         pageSize,
		RootID:           rootID,
		CategoryID:       strings.TrimSpace(q.Get("category_id")),
		Query:            strings.TrimSpace(q.Get("q")),
		Actor:            strings.TrimSpace(q.Get("actor")),
		Tag:              strings.TrimSpace(q.Get("tag")),
		Quality:          strings.TrimSpace(q.Get("quality")),
		MissingAssetKind: strings.TrimSpace(q.Get("missing_asset_kind")),
		MinRating:        minRating,
		HasSubtitle:      hasSub,
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []library.ItemSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleGetMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.library.GetItemDetail(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var upd library.ItemMetaUpdate
	if err := readJSON(r, &upd); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	detail, err := s.library.UpdateItemMeta(r.Context(), id, upd)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.DeleteMediaItem(r.Context(), id); err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetMediaItemNFO(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.library.GetNFO(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateMediaItemNFO(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		XML string `json:"xml"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	detail, err := s.library.SaveNFO(r.Context(), id, req.XML)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleRescrapeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var opts library.RescrapeOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.RescrapeItem(r.Context(), id, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReorganizeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var opts library.ReorganizeOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ReorganizeItem(r.Context(), id, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProbeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.library.ProbeItem(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCropMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		X      int    `json:"x"`
		Y      int    `json:"y"`
		W      int    `json:"w"`
		H      int    `json:"h"`
		Source string `json:"source"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	src := strings.ToLower(strings.TrimSpace(req.Source))
	if src != "" && src != "fanart" && src != "poster" {
		writeError(w, http.StatusBadRequest, "不支持的裁切来源参数")
		return
	}
	if req.X < 0 || req.Y < 0 || req.W <= 0 || req.H <= 0 {
		writeError(w, http.StatusBadRequest, "裁切坐标或尺寸无效")
		return
	}
	res, err := s.library.ManualCropPoster(r.Context(), id, req.X, req.Y, req.W, req.H, src)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleWatermarkMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Badges   []string `json:"badges"`
		Position string   `json:"position"`
		Style    string   `json:"style"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ApplyWatermarks(r.Context(), id, req.Badges, req.Position, req.Style)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUploadMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var data []byte

	if strings.HasPrefix(ct, "multipart/form-data") {
		const maxUpload int64 = 50 << 20
		r.Body = http.MaxBytesReader(w, r.Body, maxUpload+64*1024)
		if err := r.ParseMultipartForm(cover.MaxCoverBytes); err != nil {
			writeError(w, http.StatusBadRequest, "读取上传文件失败")
			return
		}
		if k := strings.ToLower(strings.TrimSpace(r.FormValue("kind"))); k != "" {
			kind = k
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "缺少 file 上传字段")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxUpload+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取上传内容失败")
			return
		}
		if int64(len(data)) > maxUpload {
			writeError(w, http.StatusBadRequest, "上传文件超过大小上限")
			return
		}
	} else {
		var req struct {
			Kind     string `json:"kind"`
			ImageURL string `json:"image_url"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		if k := strings.ToLower(strings.TrimSpace(req.Kind)); k != "" {
			kind = k
		}
		imgURL := strings.TrimSpace(req.ImageURL)
		if imgURL == "" {
			writeError(w, http.StatusBadRequest, "缺少 image_url")
			return
		}
		data, err = fetchRemoteImage(r.Context(), imgURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "拉取远程图片失败: "+err.Error())
			return
		}
	}

	if kind == "" {
		kind = "poster"
	}
	res, err := s.library.UploadArtwork(r.Context(), id, kind, data)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	kind, err := url.PathUnescape(chi.URLParam(r, "kind"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "资源类型参数无效")
		return
	}
	kind = strings.TrimSpace(kind)
	data, ct, err := s.library.GetArtworkBytes(r.Context(), id, kind)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	if ct == "application/octet-stream" {
		w.Header().Set("Content-Disposition", "attachment")
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleListMediaSubtitles(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.library.ListSubtitles(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []library.SubtitleFileView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	assetID, err := parsePathInt64(r, "assetId")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	maxLines := 200
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("max_lines"))); err == nil && v > 0 {
		maxLines = v
	}
	prev, err := s.library.ReadSubtitlePreview(r.Context(), id, assetID, maxLines)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleUpdateMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	assetID, err := parsePathInt64(r, "assetId")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.library.SaveSubtitleEdit(r.Context(), id, assetID, req.Text)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSearchMediaSubtitles(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var q library.SubtitleSearchQuery
	if err := readOptionalJSON(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	items, warnings, err := s.library.SearchOnlineSubtitles(r.Context(), id, q)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []subtitle.Result{}
	}
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    items,
		"warnings": warnings,
	})
}

func (s *Server) handleDownloadMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Result          *subtitle.Result `json:"result"`
		Part            int              `json:"part"`
		OverwritePolicy string           `json:"overwrite_policy"`
		Provider        string           `json:"provider"`
		SubID           string           `json:"id"`
		Title           string           `json:"title"`
		Lang            string           `json:"lang"`
		Filename        string           `json:"filename"`
		DownloadURL     string           `json:"download_url"`
		Score           float64          `json:"score"`
		Downloads       int              `json:"downloads"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	var res subtitle.Result
	if req.Result != nil {
		res = *req.Result
	} else {
		res = subtitle.Result{
			Provider:    req.Provider,
			ID:          req.SubID,
			Title:       req.Title,
			Lang:        req.Lang,
			Filename:    req.Filename,
			DownloadURL: req.DownloadURL,
			Score:       req.Score,
			Downloads:   req.Downloads,
		}
	}
	view, err := s.library.DownloadSubtitle(r.Context(), id, res, library.SubtitleDownloadOptions{
		Part:            req.Part,
		OverwritePolicy: req.OverwritePolicy,
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleStreamMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	transcode := parseQueryBool(q.Get("transcode"))
	var seekSec float64
	if raw := strings.TrimSpace(q.Get("seek")); raw != "" {
		if v, perr := strconv.ParseFloat(raw, 64); perr == nil && v > 0 {
			seekSec = v
		}
	}

	src, err := s.library.ResolveStream(r.Context(), id, kind, transcode)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if src.DownloadSource == nil {
		writeError(w, http.StatusNotFound, "找不到可播放的流媒体源")
		return
	}

	if transcode {
		cmd, err := s.library.BuildFFmpegCommand(r.Context(), src.DownloadSource, true, seekSec)
		if err != nil {
			writeLibraryError(w, err)
			return
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := cmd.Start(); err != nil {
			writeError(w, http.StatusInternalServerError, "启动转码进程失败: "+err.Error())
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, stdout)
		_ = cmd.Wait()
		return
	}

	if lp := strings.TrimSpace(src.DownloadSource.LocalPath); lp != "" {
		f, err := os.Open(lp)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, http.StatusNotFound, "本地媒体文件不存在")
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if src.ContentType != "" {
			w.Header().Set("Content-Type", src.ContentType)
		}
		http.ServeContent(w, r, src.FileName, st.ModTime(), f)
		return
	}

	rawURL := strings.TrimSpace(src.DownloadSource.URL)
	parsed, uerr := url.Parse(rawURL)
	if uerr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		writeError(w, http.StatusBadRequest, "不支持的流媒体协议")
		return
	}

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	for k, v := range src.DownloadSource.Headers {
		upReq.Header.Set(k, v)
	}
	if rng := r.Header.Get("Range"); rng != "" {
		upReq.Header.Set("Range", rng)
	}
	if ifRng := r.Header.Get("If-Range"); ifRng != "" {
		upReq.Header.Set("If-Range", ifRng)
	}

	streamClient := &http.Client{Timeout: 0}
	resp, err := streamClient.Do(upReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Content-Type") == "" && src.ContentType != "" {
		w.Header().Set("Content-Type", src.ContentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) handleBackfillSummary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			rootID = v
		}
	}
	sum, err := s.library.GetBackfillSummary(r.Context(), rootID, strings.TrimSpace(q.Get("category_id")))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if sum.MissingByKind == nil {
		sum.MissingByKind = map[string]int{}
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleBackfillRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		library.BackfillOptions
		Async bool `json:"async"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.Async {
		progress, err := s.library.StartBackfillAsync(context.Background(), req.BackfillOptions)
		if err != nil {
			writeLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":       true,
			"accepted": true,
			"progress": progress,
		})
		return
	}
	res, err := s.library.RunBackfill(r.Context(), req.BackfillOptions)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBackfillStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.library.GetBackfillProgress())
}

func (s *Server) handleBatchRescrape(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs []int64                  `json:"item_ids"`
		Options *library.RescrapeOptions `json:"options"`
		library.RescrapeOptions
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	opts := req.RescrapeOptions
	if req.Options != nil {
		opts = *req.Options
	}
	res, err := s.library.BatchRescrape(r.Context(), req.ItemIDs, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBatchProbe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs []int64 `json:"item_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	res, err := s.library.BatchProbe(r.Context(), req.ItemIDs)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListScrapeJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	jobs, err := s.engine.ListScrapeJobs(r.Context(), strings.TrimSpace(q.Get("status")), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if jobs == nil {
		jobs = []db.ScrapeJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
}

func (s *Server) handleRetryScrapeJob(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.db.GetScrapeJob(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	var updated *db.ScrapeJob
	if strings.HasPrefix(job.JobKey, "backfill:") || job.MediaItemID > 0 {
		updated, err = s.library.RetryJob(r.Context(), id)
	} else {
		updated, err = s.engine.RetryScrapeJob(r.Context(), id)
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListOrganizePlans(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var runID int64
	if raw := strings.TrimSpace(q.Get("run_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			runID = v
		}
	}
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	plans, err := s.engine.ListOrganizePlans(r.Context(), runID, strings.TrimSpace(q.Get("source_key")), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if plans == nil {
		plans = []db.OrganizePlanRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": plans})
}

func (s *Server) handleApproveOrganizePlan(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hist, err := s.engine.ApproveOrganizePlan(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "整理计划不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"record": hist,
	})
}
