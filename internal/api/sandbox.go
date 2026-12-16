package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

type articleDraft struct {
	Article    *config.ArticleConfig    `json:"article"`
	Categories *[]config.CategoryConfig `json:"categories"`
}

func (s *Server) articleDraftConfig(w http.ResponseWriter, r *http.Request, draft articleDraft) (config.AppConfig, bool) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return cfg, false
	}
	cfg.ApplyUpdate(config.AppConfigPatch{Article: draft.Article, Categories: draft.Categories})
	return cfg, true
}

func (s *Server) handleArticleDirectories(w http.ResponseWriter, r *http.Request) {
	var draft articleDraft
	if err := readJSON(r, &draft); err != nil {
		writeError(w, http.StatusBadRequest, "分类映射格式无效")
		return
	}
	cfg, ok := s.articleDraftConfig(w, r, draft)
	if !ok {
		return
	}
	if !hasStorageCreds(cfg) || cfg.Article.Inbox == "" {
		writeError(w, http.StatusBadRequest, "请先保存云盘连接并选择 Article 专用收件箱")
		return
	}
	if err := cfg.ValidateArticle(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.engine.ListArticleDirectories(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleClassifyArticle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		articleDraft
		Section  string `json:"section"`
		Category string `json:"category"`
		Name     string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" || len(req.Name) > 1024 {
		writeError(w, http.StatusBadRequest, "请输入要测试的文件名")
		return
	}
	cfg, ok := s.articleDraftConfig(w, r, req.articleDraft)
	if !ok {
		return
	}
	result, reason := engine.PreviewArticle(cfg, req.Section, req.Category, req.Name)
	writeJSON(w, http.StatusOK, map[string]string{
		"target": result.CategoryID, "number": result.ParsedJAV.Number, "reason": reason,
	})
}

func (s *Server) handleTestSandbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Inputs     []string `json:"inputs"`
		RouteMode  string   `json:"route_mode"`
		LiveScrape bool     `json:"live_scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	results, err := s.engine.TestSandbox(r.Context(), req.Inputs, req.RouteMode, req.LiveScrape)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []engine.SandboxResultItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleReplaySandbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Limit int             `json:"limit"`
		Words json.RawMessage `json:"words"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	var draftWords *config.WordsConfig
	trimmedWords := string(req.Words)
	if len(req.Words) > 0 && trimmedWords != "null" && trimmedWords != "" {
		var patch config.WordsConfigPatch
		if err := json.Unmarshal(req.Words, &patch); err != nil {
			writeError(w, http.StatusBadRequest, "词表草稿格式错误")
			return
		}
		cfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		cfg.ApplyUpdate(config.AppConfigPatch{Words: &patch})
		wCopy := cfg.Words
		draftWords = &wCopy
	}

	res, err := s.engine.ReplayCNWords(r.Context(), req.Limit, draftWords)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
