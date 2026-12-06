package api

import (
	"net/http"

	"github.com/Agonie0v0/kurakeep/internal/engine"
)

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
