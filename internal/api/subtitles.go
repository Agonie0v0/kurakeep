package api

import (
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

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
