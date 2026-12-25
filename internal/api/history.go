package api

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func parseHistoryFilter(r *http.Request) (db.HistoryFilter, error) {
	// URL.Query drops malformed values, which could silently broaden a run-scoped query.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return db.HistoryFilter{}, errors.New("历史记录查询参数无效")
	}
	var runID int64
	if len(q["run_id"]) > 1 {
		return db.HistoryFilter{}, errors.New("只能指定一个 run_id")
	}
	if raw := q.Get("run_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || id == 0 {
			return db.HistoryFilter{}, errors.New("run_id 必须为正整数")
		}
		runID = int64(id)
	}
	page := 1
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 {
			page = p
		}
	}
	pageSize := 25
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if ps, err := strconv.Atoi(raw); err == nil && ps > 0 {
			pageSize = ps
		}
	}
	onlyLive := strings.EqualFold(q.Get("only_live"), "true") || q.Get("only_live") == "1"
	suspectOnly := strings.EqualFold(q.Get("suspect_only"), "true") || q.Get("suspect_only") == "1"
	minRating := 0
	if raw := strings.TrimSpace(q.Get("min_rating")); raw != "" {
		if mr, err := strconv.Atoi(raw); err == nil && mr > 0 {
			minRating = mr
		}
	}

	return db.HistoryFilter{
		RunID:       runID,
		Page:        page,
		PageSize:    pageSize,
		MediaType:   strings.TrimSpace(q.Get("media_type")),
		Action:      strings.TrimSpace(q.Get("action")),
		Query:       strings.TrimSpace(q.Get("q")),
		OnlyLive:    onlyLive,
		Actor:       strings.TrimSpace(q.Get("actor")),
		Provider:    strings.TrimSpace(q.Get("provider")),
		Suffix:      strings.TrimSpace(q.Get("suffix")),
		Quality:     strings.TrimSpace(q.Get("quality")),
		LinkStatus:  strings.TrimSpace(q.Get("link_status")),
		EmbyStatus:  strings.TrimSpace(q.Get("emby_status")),
		SuspectOnly: suspectOnly,
		MinRating:   minRating,
		Tag:         strings.TrimSpace(q.Get("tag")),
		Sort:        strings.TrimSpace(q.Get("sort")),
	}, nil
}

func (s *Server) handleGetHistoryItem(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.db.GetHistory(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "历史记录不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "历史记录不存在")
		return
	}
	if item.JavActors == nil {
		item.JavActors = []string{}
	}
	if item.KeptFiles == nil {
		item.KeptFiles = []string{}
	}
	if item.DeletedFiles == nil {
		item.DeletedFiles = []string{}
	}
	if item.UserTags == nil {
		item.UserTags = []string{}
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleQueryHistory(w http.ResponseWriter, r *http.Request) {
	filter, err := parseHistoryFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, total, err := s.db.QueryHistory(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.HistoryItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      filter.Page,
		"page_size": filter.PageSize,
	})
}

func (s *Server) handleExportHistory(w http.ResponseWriter, r *http.Request) {
	filter, err := parseHistoryFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.db.ListAllHistoryForExport(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.HistoryItem{}
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="kurakeep-history.csv"`)
		w.WriteHeader(http.StatusOK)
		// Write UTF-8 BOM for Windows Excel compatibility.
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

		cw := csv.NewWriter(w)
		_ = cw.Write([]string{
			"id", "run_id", "ts", "dry_run", "media_type", "action",
			"original_name", "source_path", "jav_number", "jav_provider",
			"jav_id", "jav_title", "jav_actors", "jav_suffix",
			"target_dir", "kept_files", "deleted_files", "ai_used", "message",
			"quality_tier", "file_size", "link_status", "emby_status", "suspect_reason",
		})
		for _, it := range items {
			tsStr := ""
			if it.Ts > 0 {
				tsStr = time.Unix(it.Ts, 0).In(time.Local).Format("2006-01-02 15:04:05")
			}
			_ = cw.Write([]string{
				strconv.FormatInt(it.ID, 10),
				strconv.FormatInt(it.RunID, 10),
				tsStr,
				strconv.FormatBool(it.DryRun),
				it.MediaType,
				it.Action,
				escapeCSVFormula(it.OriginalName),
				escapeCSVFormula(it.SourcePath),
				escapeCSVFormula(it.JavNumber),
				escapeCSVFormula(it.JavProvider),
				escapeCSVFormula(it.JavID),
				escapeCSVFormula(it.JavTitle),
				escapeCSVFormula(strings.Join(it.JavActors, "|")),
				it.JavSuffix,
				escapeCSVFormula(it.TargetDir),
				escapeCSVFormula(strings.Join(it.KeptFiles, "|")),
				escapeCSVFormula(strings.Join(it.DeletedFiles, "|")),
				strconv.FormatBool(it.AiUsed),
				escapeCSVFormula(it.Message),
				escapeCSVFormula(it.QualityTier),
				strconv.FormatInt(it.FileSize, 10),
				escapeCSVFormula(it.LinkStatus),
				escapeCSVFormula(it.EmbyStatus),
				escapeCSVFormula(it.SuspectReason),
			})
		}
		cw.Flush()
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kurakeep-history.json"`)
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(items)
}

func escapeCSVFormula(val string) string {
	if val == "" {
		return val
	}
	switch val[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}
