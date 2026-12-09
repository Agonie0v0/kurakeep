package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func parseHistoryFilter(r *http.Request) db.HistoryFilter {
	q := r.URL.Query()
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

	return db.HistoryFilter{
		Page:      page,
		PageSize:  pageSize,
		MediaType: strings.TrimSpace(q.Get("media_type")),
		Action:    strings.TrimSpace(q.Get("action")),
		Query:     strings.TrimSpace(q.Get("q")),
		OnlyLive:  onlyLive,
		Actor:     strings.TrimSpace(q.Get("actor")),
		Provider:  strings.TrimSpace(q.Get("provider")),
		Suffix:    strings.TrimSpace(q.Get("suffix")),
	}
}

func (s *Server) handleQueryHistory(w http.ResponseWriter, r *http.Request) {
	filter := parseHistoryFilter(r)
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
	filter := parseHistoryFilter(r)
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
				it.OriginalName,
				it.SourcePath,
				it.JavNumber,
				it.JavProvider,
				it.JavID,
				it.JavTitle,
				strings.Join(it.JavActors, "|"),
				it.JavSuffix,
				it.TargetDir,
				strings.Join(it.KeptFiles, "|"),
				strings.Join(it.DeletedFiles, "|"),
				strconv.FormatBool(it.AiUsed),
				it.Message,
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
