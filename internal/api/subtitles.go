package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

func (s *Server) handleListSubtitleProviders(w http.ResponseWriter, r *http.Request) {
	resp, err := s.library.ListSubtitleProviders(r.Context())
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStandaloneSearchSubtitles(w http.ResponseWriter, r *http.Request) {
	var q library.SubtitleSearchQuery
	if err := readOptionalJSON(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	resp, err := s.library.StandaloneSearchSubtitles(r.Context(), q)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePreviewOnlineSubtitle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Result      *subtitle.Result `json:"result"`
		MaxLines    int              `json:"max_lines"`
		Provider    string           `json:"provider"`
		SubID       string           `json:"id"`
		Title       string           `json:"title"`
		Lang        string           `json:"lang"`
		Filename    string           `json:"filename"`
		DownloadURL string           `json:"download_url"`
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
		}
	}
	prev, err := s.library.PreviewOnlineSubtitle(r.Context(), res, req.MaxLines)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func sanitizeSubtitleHeaderFilename(raw string) (asciiName, utf8Name string) {
	s := strings.TrimSpace(raw)
	s = strings.NewReplacer("\r", "", "\n", "", "\x00", "", "\"", "_", "\\", "_", "/", "_").Replace(s)
	var cleanRunes strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		cleanRunes.WriteRune(r)
	}
	s = strings.Trim(strings.TrimSpace(cleanRunes.String()), ".")
	if s == "" {
		s = "subtitle.srt"
	}

	var ab strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			ab.WriteRune(r)
		} else if r >= 0x80 {
			ab.WriteByte('_')
		}
	}
	ascii := strings.Trim(strings.TrimSpace(ab.String()), ".")
	ext := path.Ext(ascii)
	stem := strings.TrimSuffix(ascii, ext)
	if strings.Trim(stem, "_ .-") == "" {
		cleanExt := strings.ToLower(path.Ext(s))
		switch cleanExt {
		case ".srt", ".ass", ".ssa", ".vtt":
		default:
			cleanExt = ".srt"
		}
		ascii = "subtitle" + cleanExt
	}
	return ascii, s
}

func (s *Server) handleDownloadSubtitleFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Result            *subtitle.Result `json:"result"`
		TranslateMode     string           `json:"translate_mode"`
		PreferredFilename string           `json:"preferred_filename"`
		Provider          string           `json:"provider"`
		SubID             string           `json:"id"`
		Title             string           `json:"title"`
		Lang              string           `json:"lang"`
		Filename          string           `json:"filename"`
		DownloadURL       string           `json:"download_url"`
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
		}
	}
	data, filename, err := s.library.DownloadSubtitleBytes(r.Context(), res, req.TranslateMode, req.PreferredFilename)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	asciiName, cleanName := sanitizeSubtitleHeaderFilename(filename)
	escapedName := url.PathEscape(cleanName)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiName, escapedName))
	w.Header().Set("X-Subtitle-Filename", escapedName)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleBatchMatchSubtitles(w http.ResponseWriter, r *http.Request) {
	var req library.SubtitleBatchMatchRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	resp, err := s.library.BatchMatchSubtitles(r.Context(), req)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func normalizeSubtitleBackfillTranslateMode(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch strings.ToLower(trimmed) {
	case "zh-hans":
		return subtitle.TranslateModeZhHans, nil
	case "zh-hant":
		return subtitle.TranslateModeZhHant, nil
	case "bilingual":
		return subtitle.TranslateModeBilingual, nil
	default:
		return "", fmt.Errorf("不支持的翻译模式 %q", raw)
	}
}

func (s *Server) handleStartSubtitleBackfillAll(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "媒体库服务未初始化")
		return
	}
	if s.engine == nil || s.engine.BgTasks() == nil {
		writeError(w, http.StatusServiceUnavailable, "后台任务服务未初始化")
		return
	}

	var req library.SubtitleBackfillAllRequest
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	normMode, modeErr := normalizeSubtitleBackfillTranslateMode(req.TranslateMode)
	if modeErr != nil {
		writeError(w, http.StatusBadRequest, modeErr.Error())
		return
	}
	req.TranslateMode = normMode

	if req.AutoTranslate {
		cfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !cfg.Translator.Enabled {
			writeError(w, http.StatusBadRequest, "尚未启用翻译器，请先在「刮削中心 → 翻译与映射」配置翻译器")
			return
		}
		if req.TranslateMode == "" {
			req.TranslateMode = firstNonEmptyStr(cfg.Subtitle.TranslateMode, subtitle.TranslateModeZhHans)
		}
	} else {
		req.TranslateMode = ""
	}

	if cur := s.engine.BgTasks().Get(engine.BgKindSubtitleBackfill); cur.Running {
		writeJSON(w, http.StatusConflict, cur)
		return
	}

	catID := strings.TrimSpace(req.CategoryID)
	req.CategoryID = catID

	items, err := s.library.ListAllMissingSubtitleItems(r.Context(), req.RootID, catID)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusOK, engine.BgTaskSnapshot{
			Kind:    engine.BgKindSubtitleBackfill,
			Title:   "全库缺失字幕补全",
			Status:  engine.BgTaskDone,
			Total:   0,
			Message: "当前范围没有缺失字幕的作品",
		})
		return
	}

	interval := 400 * time.Millisecond
	if req.IntervalMS < 0 {
		interval = 0
	} else if req.IntervalMS > 0 {
		ms := req.IntervalMS
		if ms > 5000 {
			ms = 5000
		}
		interval = time.Duration(ms) * time.Millisecond
	}

	title := "全库缺失字幕补全"
	if catID != "" {
		title = fmt.Sprintf("补全缺失字幕（%s）", catID)
	}
	meta := map[string]any{
		"category_id":    catID,
		"root_id":        req.RootID,
		"auto_translate": req.AutoTranslate,
		"translate_mode": req.TranslateMode,
		"not_found":      0,
		"translated":     0,
		"strm_synced":    0,
	}

	parentCtx := s.shutdownCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	taskCtx, cancel := context.WithCancel(parentCtx)
	snap, ok := s.engine.BgTasks().Begin(engine.BgKindSubtitleBackfill, title, len(items), 0, true, cancel, meta)
	if !ok {
		cancel()
		writeJSON(w, http.StatusConflict, snap)
		return
	}

	s.engine.RunBgTracked(func(bgCtx context.Context) {
		stop := context.AfterFunc(bgCtx, cancel)
		defer stop()
		defer cancel()

		var (
			done       int
			succeeded  int
			skipped    int
			notFound   int
			translated int
			strmSynced int
			failed     int
			errs       []string
		)
		total := len(items)

	loop:
		for i, item := range items {
			if taskCtx.Err() != nil {
				break
			}
			label := firstNonEmptyStr(item.Number, item.Title, item.ItemKey, fmt.Sprintf("#%d", item.ID))
			s.engine.BgTasks().Update(engine.BgKindSubtitleBackfill, func(st *engine.BgTaskSnapshot) {
				st.Total = total
				st.Done = done
				st.Succeeded = succeeded
				st.Skipped = skipped
				st.Failed = failed
				st.Current = label
				st.Message = fmt.Sprintf("正在补全字幕 (%d/%d): %s", i+1, total, label)
			})

			res := s.library.BackfillMissingSubtitleItem(taskCtx, item, req)
			if taskCtx.Err() != nil && res.Status == "failed" {
				break
			}

			done++
			switch res.Status {
			case "ok":
				succeeded++
				if res.Translated {
					translated++
				}
				if res.StrmSynced {
					strmSynced++
				}
			case "not_found":
				notFound++
			case "skipped":
				skipped++
			default:
				failed++
				errMsg := strings.TrimSpace(res.Error)
				if errMsg == "" {
					errMsg = "未知错误"
				}
				errs = append(errs, fmt.Sprintf("%s: %s", label, errMsg))
			}

			s.engine.BgTasks().Update(engine.BgKindSubtitleBackfill, func(st *engine.BgTaskSnapshot) {
				st.Total = total
				st.Done = done
				st.Succeeded = succeeded
				st.Skipped = skipped
				st.Failed = failed
				st.Current = label
				if len(errs) > 0 {
					st.Errors = append([]string(nil), errs...)
				}
				if st.Meta == nil {
					st.Meta = make(map[string]any)
				}
				st.Meta["not_found"] = notFound
				st.Meta["translated"] = translated
				st.Meta["strm_synced"] = strmSynced
			})

			if i < total-1 && interval > 0 {
				timer := time.NewTimer(interval)
				select {
				case <-taskCtx.Done():
					timer.Stop()
					break loop
				case <-timer.C:
				}
			}
		}

		status := engine.BgTaskDone
		msg := ""
		if taskCtx.Err() != nil {
			status = engine.BgTaskCancelled
			msg = fmt.Sprintf(
				"全库字幕补全已取消：已完成 %d/%d，成功 %d 部（机翻 %d、同步 STRM %d），未找到 %d 部，跳过 %d 部，失败 %d 部",
				done, total, succeeded, translated, strmSynced, notFound, skipped, failed,
			)
		} else if failed > 0 && succeeded == 0 && skipped == 0 {
			status = engine.BgTaskFailed
			msg = fmt.Sprintf(
				"全库字幕补全失败：成功 %d 部（机翻 %d、同步 STRM %d），未找到 %d 部，跳过 %d 部，失败 %d 部",
				succeeded, translated, strmSynced, notFound, skipped, failed,
			)
		} else {
			msg = fmt.Sprintf(
				"全库字幕补全完成：成功 %d 部（机翻 %d、同步 STRM %d），未找到 %d 部，跳过 %d 部，失败 %d 部",
				succeeded, translated, strmSynced, notFound, skipped, failed,
			)
		}

		s.engine.BgTasks().Finish(engine.BgKindSubtitleBackfill, status, msg, errs, func(st *engine.BgTaskSnapshot) {
			st.Total = total
			st.Done = done
			st.Succeeded = succeeded
			st.Skipped = skipped
			st.Failed = failed
			st.Current = ""
			if st.Meta == nil {
				st.Meta = make(map[string]any)
			}
			st.Meta["not_found"] = notFound
			st.Meta["translated"] = translated
			st.Meta["strm_synced"] = strmSynced
		})
	})

	writeJSON(w, http.StatusAccepted, snap)
}
