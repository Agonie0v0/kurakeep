package api

import (
	"net/http"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func (s *Server) handleLibrarySummary(w http.ResponseWriter, r *http.Request) {
	sum, err := s.db.GetLibrarySummary(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sum.Actors == nil {
		sum.Actors = []db.NameCount{}
	}
	if sum.Providers == nil {
		sum.Providers = []db.NameCount{}
	}
	if sum.SuffixCounts == nil {
		sum.SuffixCounts = map[string]int{}
	}
	if sum.QualityCounts == nil {
		sum.QualityCounts = map[string]int{}
	}
	if sum.ActorStats == nil {
		sum.ActorStats = []db.ActorStat{}
	}
	for i := range sum.ActorStats {
		if sum.ActorStats[i].SampleCodes == nil {
			sum.ActorStats[i].SampleCodes = []string{}
		}
	}
	if sum.StorageLedger == nil {
		sum.StorageLedger = []db.StorageBucket{}
	}
	if sum.Tags == nil {
		sum.Tags = []db.NameCount{}
	}
	writeJSON(w, http.StatusOK, sum)
}
