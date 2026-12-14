package db

import (
	"context"
	"testing"
	"time"
)

// BenchmarkLibraryReads uses public reads against the same 50k-row, file-backed
// database. PostWrite includes an action edit to force fresh aggregates.
func BenchmarkLibraryReads(b *testing.B) {
	database, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	_, err = database.sqlDB.ExecContext(ctx, `
		WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<50000)
		INSERT INTO history (ts, dry_run, media_type, action, original_name, jav_number,
			jav_provider, jav_actors, jav_suffix, quality_tier, file_size, user_tags,
			user_rating, kept_files, deleted_files, target_dir, source_path)
		SELECT ? - (50000-i)*600, i%11=0,
			CASE i%4 WHEN 0 THEN 'cn' WHEN 1 THEN 'jav' WHEN 2 THEN 'anime' ELSE 'western' END,
			CASE WHEN i%7=0 THEN 'review' ELSE 'ingested' END, printf('Video-%05d.mp4', i),
			printf('MV-%05d', i), 'local', json_array('Actor '||(i%503),'Actor '||(i%157)),
			CASE WHEN i%6=0 THEN '-C' ELSE '' END, CASE WHEN i%5=0 THEN '4K' ELSE '1080p' END,
			3000000000+i, CASE WHEN i%3=0 THEN '["favorite"]' ELSE '[]' END, i%6,
			json_array('Video-'||i||'.mp4'), CASE WHEN i%5=0 THEN json_array('ad-'||(i%173)||'.txt','promo.url') ELSE '[]' END,
			'/movies/'||i, '/staging/'||i FROM seq`, today.Unix())
	if err != nil {
		b.Fatal(err)
	}
	for _, query := range []struct {
		name string
		read func() error
	}{
		{"Dashboard", func() error {
			_, err := database.GetDashboardStats(ctx)
			return err
		}},
		{"Summary", func() error {
			_, err := database.GetLibrarySummary(ctx)
			return err
		}},
		{"HistoryPage", func() error {
			filter := HistoryFilter{Action: "ingested", OnlyLive: true, Page: 1, PageSize: 24}
			_, _, err := database.QueryHistory(ctx, filter)
			return err
		}},
	} {
		b.Run(query.name+"/PostWrite", func(b *testing.B) {
			action := "review"
			for b.Loop() {
				if err := database.UpdateHistoryAction(ctx, 1, action, ""); err != nil {
					b.Fatal(err)
				}
				if err := query.read(); err != nil {
					b.Fatal(err)
				}
				if action == "review" {
					action = "ingested"
				} else {
					action = "review"
				}
			}
		})
		b.Run(query.name+"/Repeat", func(b *testing.B) {
			if err := query.read(); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if err := query.read(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
