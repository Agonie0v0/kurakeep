package engine

import (
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestArticleTPDBIdentityAndReleaseDate(t *testing.T) {
	cfg := articleClassifierConfig()
	cfg.TPDB.Enabled, cfg.TPDB.APIKey = true, "test"
	const release = "2024-05-01"
	for _, tc := range []struct {
		name, folder, video, candidateID, candidateDate, detailID, detailDate, reason string
	}{
		{"same scene", "Studio.24.05.01.Willow", "Willow_2024_05_01.mp4", "A", release, "A", release + "T00:00:00Z", ""},
		{"undated", "Willow", "Willow.1080p.mp4", "A", "", "A", "", ""},
		{"different detail", "Willow", "Willow.mp4", "A", release, "B", release, "ID"},
		{"missing ID", "Willow", "Willow.mp4", "", release, "", release, "ID"},
		{"different candidate date", "Willow", "Willow.mp4", "A", "2024-05-02", "A", release, "日期"},
		{"different folder date", "Studio.24.05.02.Willow", "Willow.mp4", "A", release, "A", release, "日期"},
		{"different video date", "Studio.24.05.01.Willow", "Willow_2024_05_02.mp4", "A", release, "A", release, "日期"},
		{"missing detail date", "Willow", "Willow.24.05.02.mp4", "A", "", "A", "", "日期"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := storage.Entry{Name: tc.folder, IsDir: true}
			videos := []storage.Entry{{ID: "vid", Name: tc.video, Size: 100 << 20}}
			plan, err := buildResourcePlan(t.Context(), entry, videos, "mixed", cfg, nil, nil, planOptions{
				Article:       &articleSource{section: "欧美原创区", category: "欧美超清"},
				ExistingMovie: &metatube.MovieInfo{ID: tc.detailID, Title: "Willow", ReleaseDate: tc.detailDate},
				ExistingCands: []metatube.MovieSearchResult{{ID: tc.candidateID, ReleaseDate: tc.candidateDate}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if plan.NeedsReview || plan.MediaType != "western" || len(plan.Moves) != 1 {
					t.Fatalf("expected eligible TPDB plan, got %+v", plan)
				}
			} else if !plan.NeedsReview || !strings.Contains(plan.Reason, tc.reason) || plan.Movie != nil || len(plan.Moves) != 0 || plan.TargetDir != "" {
				t.Fatalf("expected review for %q, got %+v", tc.reason, plan)
			}
		})
	}
}

func TestArticleMetaTubeDetailNumber(t *testing.T) {
	cfg := articleClassifierConfig()
	file := storage.Entry{ID: "vid", Name: "SSIS-001.mp4", Size: 100 << 20}
	for _, detail := range []string{"ssis1", "SSIS-010", ""} {
		plan, err := buildResourcePlan(t.Context(), file, []storage.Entry{file}, "mixed", cfg, nil, nil, planOptions{
			Article:       &articleSource{section: "日区", category: "高清有码"},
			ExistingMovie: &metatube.MovieInfo{Number: detail},
			ExistingCands: []metatube.MovieSearchResult{{Number: "SSIS-001"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if plan.NeedsReview != (detail != "ssis1") || plan.Number != "SSIS-001" || (plan.NeedsReview && !strings.Contains(plan.Reason, "详情番号")) {
			t.Errorf("unexpected plan for detail number %q: %+v", detail, plan)
		}
	}
}
