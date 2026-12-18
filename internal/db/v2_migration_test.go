package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestV2TablesExistOnFreshOpen(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	v2Tables := []string{
		"library_roots",
		"media_items",
		"media_versions",
		"media_files",
		"media_assets",
		"scrape_cache",
		"scrape_jobs",
		"actors",
		"media_actors",
		"organize_plans",
		"replacement_records",
		"api_keys",
	}
	for _, tbl := range v2Tables {
		var name string
		err := database.sqlDB.QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type='table' AND name = ?`,
			tbl,
		).Scan(&name)
		if err != nil || name != tbl {
			t.Fatalf("expected v2 table %q to exist (name=%q, err=%v)", tbl, name, err)
		}
	}
}

func seedSyntheticV111DB(t *testing.T, dbPath string) {
	t.Helper()
	rawDB, err := openSingleConnSQLite(dbPath)
	if err != nil {
		t.Fatalf("open synthetic v1.1.1 db: %v", err)
	}
	defer rawDB.Close()

	_, err = rawDB.Exec(`
		CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			mode TEXT NOT NULL DEFAULT '',
			trigger TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL DEFAULT 0,
			finished_at INTEGER NOT NULL DEFAULT 0,
			entries_total INTEGER NOT NULL DEFAULT 0,
			jav_count INTEGER NOT NULL DEFAULT 0,
			cn_count INTEGER NOT NULL DEFAULT 0,
			skipped_count INTEGER NOT NULL DEFAULT 0,
			review_count INTEGER NOT NULL DEFAULT 0,
			deleted_count INTEGER NOT NULL DEFAULT 0,
			ops_used INTEGER NOT NULL DEFAULT 0,
			ai_calls INTEGER NOT NULL DEFAULT 0,
			ai_failures INTEGER NOT NULL DEFAULT 0,
			error_msg TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id INTEGER NOT NULL DEFAULT 0,
			ts INTEGER NOT NULL DEFAULT 0,
			dry_run INTEGER NOT NULL DEFAULT 0,
			media_type TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL DEFAULT '',
			original_name TEXT NOT NULL DEFAULT '',
			source_path TEXT NOT NULL DEFAULT '',
			jav_number TEXT NOT NULL DEFAULT '',
			jav_provider TEXT NOT NULL DEFAULT '',
			jav_id TEXT NOT NULL DEFAULT '',
			jav_title TEXT NOT NULL DEFAULT '',
			jav_actors TEXT NOT NULL DEFAULT '[]',
			jav_cover_url TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			target_dir TEXT NOT NULL DEFAULT '',
			kept_files TEXT NOT NULL DEFAULT '[]',
			deleted_files TEXT NOT NULL DEFAULT '[]',
			ai_used INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			cover_file TEXT NOT NULL DEFAULT '',
			cover_source TEXT NOT NULL DEFAULT '',
			target_dir_id TEXT NOT NULL DEFAULT '',
			primary_file_id TEXT NOT NULL DEFAULT '',
			file_size INTEGER NOT NULL DEFAULT 0,
			quality_tier TEXT NOT NULL DEFAULT '',
			quality_json TEXT NOT NULL DEFAULT '',
			fingerprint TEXT NOT NULL DEFAULT '',
			suspect_reason TEXT NOT NULL DEFAULT '',
			last_checked_at INTEGER NOT NULL DEFAULT 0,
			link_status TEXT NOT NULL DEFAULT '',
			emby_status TEXT NOT NULL DEFAULT '',
			user_rating INTEGER NOT NULL DEFAULT 0,
			user_tags TEXT NOT NULL DEFAULT '[]',
			emby_item_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE review_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_key TEXT UNIQUE NOT NULL,
			source_dir TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '',
			source_name TEXT NOT NULL DEFAULT '',
			is_dir INTEGER NOT NULL DEFAULT 0,
			route_hint TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			detected_type TEXT NOT NULL DEFAULT '',
			detected_number TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			manual_number TEXT NOT NULL DEFAULT '',
			manual_type TEXT NOT NULL DEFAULT '',
			scraped_json TEXT NOT NULL DEFAULT '{}',
			preview_target_dir TEXT NOT NULL DEFAULT '',
			preview_files_json TEXT NOT NULL DEFAULT '[]',
			deleted_files_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts INTEGER NOT NULL DEFAULT 0,
			level TEXT NOT NULL DEFAULT 'INFO',
			module TEXT NOT NULL DEFAULT '',
			run_id INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO kv (k, v, updated_at) VALUES (
			'app_config',
			'{"backend":"cd2","categories":[{"id":"jav","name":"日区","enabled":true,"pipeline":"scrape","scraper":"metatube","library_dir":"/lib/jav"}],"metatube":{"enabled":true,"timeout_sec":55,"translate_title":true,"translate_target":"zh-CN","on_scrape_fail":"fallback_number"},"ai":{"enabled":true,"base_url":"https://ai.example/v1","api_key":"sk-v1","model":"gpt-4o-mini"}}',
			1700000000
		);
		INSERT INTO history (
			run_id, ts, dry_run, media_type, action, original_name, source_path,
			jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
			jav_suffix, target_dir, kept_files, file_size, quality_tier,
			target_dir_id, primary_file_id, user_rating, user_tags, cover_file
		) VALUES
		(
			1, 1700000100, 0, 'jav', 'ingested', 'SSIS-001-C.mp4', '/inbox/SSIS-001-C.mp4',
			'SSIS-001', 'FANZA', 'ssis00001', '三上精选', '["三上悠亚","新有菜"]', 'https://img.example/ssis001.jpg',
			'-C', '/lib/jav/三上悠亚/SSIS-001 三上精选', '["SSIS-001-C.mp4","SSIS-001-C.chs.srt"]', 4200000000, '4K',
			'/lib/jav/三上悠亚/SSIS-001 三上精选', 'fid-1', 5, '["精选"]', 'h_1_poster.jpg'
		),
		(
			1, 1700000200, 0, 'cn', 'ingested', '国产测试.mp4', '/inbox/国产测试.mp4',
			'', '', '', '国产测试', '[]', '',
			'', '/lib/cn/国产测试', '["国产测试.mp4"]', 1200000000, '1080p',
			'/lib/cn/国产测试', 'fid-2', 0, '[]', ''
		),
		(
			2, 1700000300, 1, 'jav', 'ingested', 'DRY-001.mp4', '/inbox/DRY-001.mp4',
			'DRY-001', 'FANZA', 'dry1', 'Dry Run Item', '["三上悠亚"]', '',
			'', '/lib/jav/DRY-001', '["DRY-001.mp4"]', 100, '1080p',
			'', '', 0, '[]', ''
		),
		(
			2, 1700000400, 0, 'jav', 'review', 'REV-001.mp4', '/inbox/REV-001.mp4',
			'REV-001', '', '', '', '[]', '',
			'', '', '[]', 100, '',
			'', '', 0, '[]', ''
		);
	`)
	if err != nil {
		t.Fatalf("seed synthetic v1.1.1 schema/data: %v", err)
	}
}

func TestMigrateV111IdempotentAndBackupRestore(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	dbPath := filepath.Join(dataDir, "kurakeep.db")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	seedSyntheticV111DB(t, dbPath)

	// Take a pure v1.1.1 backup snapshot before upgrading.
	v1Snap := filepath.Join(t.TempDir(), "v111-snapshot.db")
	if err := copyFileSynced(dbPath, v1Snap); err != nil {
		t.Fatalf("copy v1.1.1 snapshot: %v", err)
	}

	// 1. First Open upgrades v1.1.1 -> v2.0
	database, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open(v1.1.1 db) error = %v", err)
	}
	ctx := context.Background()

	// Config auto-migrated
	cfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig error = %v", err)
	}
	if cfg.Categories[0].Scraper != config.ScraperBuiltin || cfg.Scraper.TimeoutSec != 55 || cfg.Scraper.OnScrapeFail != config.OnScrapeFailFallbackNumber {
		t.Fatalf("v1.1.1 config not migrated cleanly: cat=%+v scraper=%+v", cfg.Categories[0], cfg.Scraper)
	}
	if !cfg.Translator.Enabled || cfg.Translator.APIKey != "sk-v1" {
		t.Fatalf("v1.1.1 AI and scraper settings not migrated to Translator: %+v", cfg.Translator)
	}

	assertCounts := func(label string) {
		t.Helper()
		var itemCnt, fileCnt, actorCnt, linkCnt int
		_ = database.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items`).Scan(&itemCnt)
		_ = database.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files`).Scan(&fileCnt)
		_ = database.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM actors`).Scan(&actorCnt)
		_ = database.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_actors`).Scan(&linkCnt)
		if itemCnt != 2 || fileCnt != 3 || actorCnt != 2 || linkCnt != 2 {
			t.Fatalf("%s: unexpected migrated counts items=%d files=%d actors=%d links=%d (want 2, 3, 2, 2)",
				label, itemCnt, fileCnt, actorCnt, linkCnt)
		}
	}
	assertCounts("initial upgrade")

	// Verify backfilled media_items content
	items, total, err := database.QueryMediaItems(ctx, MediaFilter{Actor: "三上悠亚"})
	if err != nil || total != 1 || len(items) != 1 || items[0].Number != "SSIS-001" || !items[0].HasSubtitle || items[0].QualityTier != "4K" {
		t.Fatalf("QueryMediaItems(Actor=三上悠亚) = (%+v, total=%d, err=%v)", items, total, err)
	}
	wantKey := CanonicalMediaItemKey("/lib/jav/三上悠亚/SSIS-001 三上精选", "jav:SSIS-001")
	if items[0].ItemKey != wantKey {
		t.Fatalf("expected canonical ItemKey %q, got %q", wantKey, items[0].ItemKey)
	}
	files, err := database.ListMediaFiles(ctx, items[0].ID)
	if err != nil || len(files) != 2 || files[0].Kind != "subtitle" && files[1].Kind != "subtitle" {
		t.Fatalf("ListMediaFiles mismatch: %+v err=%v", files, err)
	}

	// 2. Reopen repeatedly -> strictly idempotent (zero duplicates)
	if err := database.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for i := 0; i < 2; i++ {
		database, err = Open(dataDir)
		if err != nil {
			t.Fatalf("Reopen #%d: %v", i+1, err)
		}
		assertCounts("after reopen")
		if i == 0 {
			_ = database.Close()
		}
	}
	defer database.Close()

	// 3. Create a v2 backup, mutate live DB, then restore v1.1.1 snapshot via ReplaceFromFile -> re-migrates cleanly!
	v2Snap, err := database.CreateBackup(ctx, "v2")
	if err != nil {
		t.Fatalf("CreateBackup(v2): %v", err)
	}
	v2SnapPath, err := database.BackupFilePath(v2Snap.Name)
	if err != nil {
		t.Fatalf("BackupFilePath: %v", err)
	}

	if err := database.ReplaceFromFile(ctx, v1Snap); err != nil {
		t.Fatalf("ReplaceFromFile(v1.1.1 snapshot) error = %v", err)
	}
	assertCounts("after ReplaceFromFile(v1.1.1)")

	// 4. Restore v2 snapshot via ReplaceFromFile -> zero duplicates
	if err := database.ReplaceFromFile(ctx, v2SnapPath); err != nil {
		t.Fatalf("ReplaceFromFile(v2 snapshot) error = %v", err)
	}
	assertCounts("after ReplaceFromFile(v2)")
}

func TestV2RootsMediaFilesAssetsAndMissingBackfill(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root1 := &LibraryRoot{
		Name:         "Local JAV",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		RootKind:     "library",
		RootPath:     "/media/jav",
		OrganizeMode: config.OrganizeModeHardlink,
		WatchEnabled: true,
	}
	if err := database.UpsertLibraryRoot(ctx, root1); err != nil {
		t.Fatalf("UpsertLibraryRoot: %v", err)
	}
	if err := database.UpdateLibraryRootStatus(ctx, root1.ID, "offline", "disk unmounted"); err != nil {
		t.Fatalf("UpdateLibraryRootStatus: %v", err)
	}
	if err := database.TouchLibraryRootScanned(ctx, root1.ID, 1700001000, 12, 99999); err != nil {
		t.Fatalf("TouchLibraryRootScanned: %v", err)
	}
	gotRoot, err := database.GetLibraryRoot(ctx, root1.ID)
	if err != nil || gotRoot.Status != "offline" || gotRoot.OfflineReason != "disk unmounted" || gotRoot.ItemCount != 12 {
		t.Fatalf("GetLibraryRoot = %+v err=%v", gotRoot, err)
	}

	it1 := &MediaItem{
		RootID:       root1.ID,
		CategoryID:   "jav",
		Number:       "SONE-100",
		Title:        "测试标题1",
		QualityTier:  "4K",
		HasSubtitle:  true,
		IsVR:         true,
		TargetDir:    "/media/jav/ActorX/SONE-100",
		UserTags:     []string{"收藏"},
		Tags:         []string{"单体"},
		LockedFields: []string{"title"},
	}
	if err := database.UpsertMediaItem(ctx, it1); err != nil {
		t.Fatalf("UpsertMediaItem(1): %v", err)
	}
	it2 := &MediaItem{
		RootID:      root1.ID,
		CategoryID:  "jav",
		Number:      "ABP-200",
		Title:       "测试标题2",
		QualityTier: "1080p",
		HasSubtitle: false,
		TargetDir:   "/media/jav/ActorY/ABP-200",
	}
	if err := database.UpsertMediaItem(ctx, it2); err != nil {
		t.Fatalf("UpsertMediaItem(2): %v", err)
	}

	if err := database.UpsertMediaVersion(ctx, &MediaVersion{
		MediaItemID: it1.ID, VersionKey: "4k", QualityTier: "4K", HasSubtitle: true, IsPrimary: true, TotalSize: 8 << 30,
	}); err != nil {
		t.Fatalf("UpsertMediaVersion: %v", err)
	}
	if vers, err := database.ListMediaVersions(ctx, it1.ID); err != nil || len(vers) != 1 || vers[0].QualityTier != "4K" {
		t.Fatalf("ListMediaVersions = %+v err=%v", vers, err)
	}

	// it1 has poster + fanart + nfo; it2 has none.
	for _, kind := range []string{"poster", "fanart", "nfo"} {
		if err := database.UpsertMediaAsset(ctx, &MediaAsset{
			MediaItemID: it1.ID, Kind: kind, Status: "present", LocalPath: "/meta/" + kind,
		}); err != nil {
			t.Fatalf("UpsertMediaAsset(%s): %v", kind, err)
		}
	}
	if err := database.UpdateMediaLockedFields(ctx, it1.ID, []string{"title", "plot"}); err != nil {
		t.Fatalf("UpdateMediaLockedFields: %v", err)
	}
	if err := database.UpdateMediaFieldTraces(ctx, it1.ID, `{"title":{"provider":"FANZA"}}`); err != nil {
		t.Fatalf("UpdateMediaFieldTraces: %v", err)
	}
	if err := database.UpdateMediaNFOCache(ctx, it1.ID, `<movie><title>测试标题1</title></movie>`); err != nil {
		t.Fatalf("UpdateMediaNFOCache: %v", err)
	}

	// Filters: missing poster -> finds only it2; subtitle=true -> finds only it1; tag -> finds it1
	missingPoster, totalMP, err := database.QueryMediaItems(ctx, MediaFilter{RootID: root1.ID, MissingAssetKind: "poster"})
	if err != nil || totalMP != 1 || missingPoster[0].ID != it2.ID {
		t.Fatalf("QueryMediaItems(missing poster) = %+v total=%d err=%v", missingPoster, totalMP, err)
	}
	subTrue := true
	subItems, totalSub, err := database.QueryMediaItems(ctx, MediaFilter{HasSubtitle: &subTrue, Tag: "收藏", Quality: "4k"})
	if err != nil || totalSub != 1 || subItems[0].ID != it1.ID {
		t.Fatalf("QueryMediaItems(sub+tag+quality) = %+v total=%d err=%v", subItems, totalSub, err)
	}
	if !slices.Equal(subItems[0].LockedFields, []string{"title", "plot"}) || !strings.Contains(subItems[0].NFOXML, "<movie>") {
		t.Fatalf("locked fields or NFO cache not persisted: %+v", subItems[0])
	}

	sum, err := database.GetMissingAssetsSummary(ctx, root1.ID, "jav")
	if err != nil {
		t.Fatalf("GetMissingAssetsSummary: %v", err)
	}
	if sum.TotalItems != 2 || sum.ItemsMissingCore != 1 || sum.MissingByKind["poster"] != 1 || sum.MissingByKind["trailer"] != 2 {
		t.Fatalf("unexpected MissingAssetSummary: %+v", sum)
	}

	// Remove-root-only keeps media items detached (root_id = 0)
	if err := database.DeleteLibraryRoot(ctx, root1.ID, false); err != nil {
		t.Fatalf("DeleteLibraryRoot(detach): %v", err)
	}
	detached, err := database.GetMediaItem(ctx, it1.ID)
	if err != nil || detached.RootID != 0 {
		t.Fatalf("expected detached media_item with root_id=0, got %+v err=%v", detached, err)
	}
	if err := database.DeleteMediaItem(ctx, it2.ID); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}
	if _, err := database.GetMediaItem(ctx, it2.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows after DeleteMediaItem, got %v", err)
	}
}

func TestV2ActorsConflictDetectionAndTransactionalMerge(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Seed 2 media items
	m1 := &MediaItem{ItemKey: "m1", CategoryID: "jav", Number: "SSIS-001", Title: "T1"}
	m2 := &MediaItem{ItemKey: "m2", CategoryID: "jav", Number: "SSIS-002", Title: "T2"}
	_ = database.UpsertMediaItem(ctx, m1)
	_ = database.UpsertMediaItem(ctx, m2)

	aTarget := &Actor{Name: "三上悠亚", Aliases: []string{"鬼頭桃菜"}}
	aDup1 := &Actor{Name: "三上悠亜", Aliases: []string{"Yua Mikami", "三上悠亚"}} // overlaps target name via alias!
	aDup2 := &Actor{Name: "YuaMikami"}                                        // overlaps aDup1 alias via canonical key!
	for _, a := range []*Actor{aTarget, aDup1, aDup2} {
		if err := database.UpsertActor(ctx, a); err != nil {
			t.Fatalf("UpsertActor(%q): %v", a.Name, err)
		}
	}

	// Link m1 to both aTarget and aDup1 (tests PK collision-free merge!), m2 to aDup2
	if err := database.SetMediaActors(ctx, m1.ID, []MediaActorLink{
		{ActorID: aTarget.ID, SortOrder: 1},
		{ActorID: aDup1.ID, SortOrder: 2},
	}); err != nil {
		t.Fatalf("SetMediaActors(m1): %v", err)
	}
	if err := database.SetMediaActors(ctx, m2.ID, []MediaActorLink{
		{ActorID: aDup2.ID, SortOrder: 1},
	}); err != nil {
		t.Fatalf("SetMediaActors(m2): %v", err)
	}

	conflicts, err := database.FindActorConflicts(ctx)
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected actor conflicts detected, got %+v err=%v", conflicts, err)
	}

	if err := database.MergeActors(ctx, aTarget.ID, []int64{aDup1.ID, aDup2.ID}); err != nil {
		t.Fatalf("MergeActors: %v", err)
	}

	merged, err := database.GetActor(ctx, aTarget.ID)
	if err != nil {
		t.Fatalf("GetActor(target): %v", err)
	}
	if merged.MediaCount != 2 {
		t.Fatalf("expected merged actor media_count=2, got %d", merged.MediaCount)
	}
	for _, wantAlias := range []string{"鬼頭桃菜", "三上悠亜", "Yua Mikami", "YuaMikami"} {
		if !slices.Contains(merged.Aliases, wantAlias) {
			t.Fatalf("expected alias %q in merged aliases %v", wantAlias, merged.Aliases)
		}
	}
	if _, err := database.GetActor(ctx, aDup1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected source actor %d deleted, got err=%v", aDup1.ID, err)
	}

	gotM2, err := database.GetMediaItem(ctx, m2.ID)
	if err != nil || !slices.Equal(gotM2.Actors, []string{"三上悠亚"}) {
		t.Fatalf("expected m2.Actors synced to [三上悠亚], got %+v err=%v", gotM2, err)
	}

	if err := database.UpdateActorEmbySync(ctx, aTarget.ID, "emby-person-99", "synced"); err != nil {
		t.Fatalf("UpdateActorEmbySync: %v", err)
	}
	synced, _ := database.GetActor(ctx, aTarget.ID)
	if synced.EmbyPersonID != "emby-person-99" || synced.EmbySyncStatus != "synced" || synced.EmbySyncedAt == 0 {
		t.Fatalf("unexpected actor Emby sync state: %+v", synced)
	}
}

func TestV2CacheJobsPlansReplacementAndAPIKeys(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// 1. scrape_cache TTL & clear
	if err := database.SetScrapeCache(ctx, "fanza", "SSIS-001", `{"title":"ok"}`, true, time.Hour); err != nil {
		t.Fatalf("SetScrapeCache: %v", err)
	}
	if entry, ok, err := database.GetScrapeCache(ctx, "FANZA", "SSIS-001"); err != nil || !ok || !entry.Found {
		t.Fatalf("GetScrapeCache = (%+v, %v, %v)", entry, ok, err)
	}
	// Expired entry returns ok=false
	if err := database.SetScrapeCache(ctx, "javdb", "EXP-001", `{}`, true, time.Second); err != nil {
		t.Fatalf("SetScrapeCache(expired): %v", err)
	}
	_, _ = database.sqlDB.ExecContext(ctx, `UPDATE scrape_cache SET expires_at = ? WHERE provider = 'JAVDB'`, time.Now().Unix()-10)
	if _, ok, err := database.GetScrapeCache(ctx, "JAVDB", "EXP-001"); err != nil || ok {
		t.Fatalf("expected expired cache entry missed, got ok=%v err=%v", ok, err)
	}
	if n, err := database.ClearScrapeCache(ctx, "FANZA"); err != nil || n != 1 {
		t.Fatalf("ClearScrapeCache(FANZA) = (%d, %v)", n, err)
	}

	// 2. scrape_jobs progress & retryable fetch
	job := &ScrapeJob{JobKey: "j1", Number: "SSIS-001", CategoryID: "jav", Step: "scrape"}
	if err := database.CreateScrapeJob(ctx, job); err != nil {
		t.Fatalf("CreateScrapeJob: %v", err)
	}
	if err := database.IncrementScrapeJobAttempt(ctx, job.ID); err != nil {
		t.Fatalf("IncrementScrapeJobAttempt: %v", err)
	}
	if err := database.UpdateScrapeJobProgress(ctx, job.ID, "partial_assets", "artwork", "trailer", "timeout", `[{"provider":"FANZA"}]`, `{}`); err != nil {
		t.Fatalf("UpdateScrapeJobProgress: %v", err)
	}
	retryable, err := database.ListRetryableScrapeJobs(ctx, 10)
	if err != nil || len(retryable) != 1 || retryable[0].FailedStep != "trailer" || retryable[0].Status != "partial_assets" {
		t.Fatalf("ListRetryableScrapeJobs = %+v err=%v", retryable, err)
	}

	// 3. organize_plans
	plan := &OrganizePlanRecord{
		RunID: 7, SourceKey: "local:jav:/inbox/SSIS-001", CategoryID: "jav", OrganizeMode: "hardlink",
		SourcePath: "/inbox/SSIS-001", TargetDir: "/lib/jav/Actor/SSIS-001", PlanJSON: `{"files":["a.mp4"]}`,
	}
	if err := database.SaveOrganizePlan(ctx, plan); err != nil {
		t.Fatalf("SaveOrganizePlan: %v", err)
	}
	loadedPlan, err := database.GetOrganizePlanByRunSource(ctx, 7, "local:jav:/inbox/SSIS-001")
	if err != nil || loadedPlan.OrganizeMode != "hardlink" {
		t.Fatalf("GetOrganizePlanByRunSource = %+v err=%v", loadedPlan, err)
	}
	if err := database.UpdateOrganizePlanStatus(ctx, plan.ID, "applied"); err != nil {
		t.Fatalf("UpdateOrganizePlanStatus: %v", err)
	}

	// 4. replacement_records
	rec := &ReplacementRecord{
		MediaItemID: 1, Number: "SSIS-001",
		OldPath: "/lib/SSIS-001.mp4", OldSize: 1000, OldQuality: "1080p",
		NewPath: "/lib/SSIS-001-4K.mp4", NewSize: 4000, NewQuality: "4K",
		RecyclePath: "/lib/.kurakeep_recycle/SSIS-001.mp4", Reason: "upgrade 4K",
		ExpiresAt:   time.Now().Unix() - 5,
	}
	if err := database.InsertReplacementRecord(ctx, rec); err != nil {
		t.Fatalf("InsertReplacementRecord: %v", err)
	}
	expList, err := database.ListExpiredReplacements(ctx, time.Now().Unix(), 10)
	if err != nil || len(expList) != 1 {
		t.Fatalf("ListExpiredReplacements = %+v err=%v", expList, err)
	}
	if err := database.MarkReplacementRestored(ctx, rec.ID); err != nil {
		t.Fatalf("MarkReplacementRestored: %v", err)
	}
	gotRec, _ := database.GetReplacementRecord(ctx, rec.ID)
	if gotRec.Status != "restored" || gotRec.RestoredAt == 0 {
		t.Fatalf("expected restored status, got %+v", gotRec)
	}

	// 5. api_keys create, SHA-256 auth, scopes/allowed_dirs, revoke, delete
	created, err := database.CreateAPIKey(ctx, "emby-bot", []string{"read", "organize:submit"}, []string{"/media/jav"}, 120, 0)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if !strings.HasPrefix(created.PlaintextToken, "kk_") || created.TokenMasked == created.PlaintextToken {
		t.Fatalf("unexpected generated token/mask: %+v", created)
	}
	authed, err := database.AuthenticateAPIKey(ctx, created.PlaintextToken)
	if err != nil || authed.ID != created.ID || authed.RateLimitRPM != 120 || !slices.Equal(authed.AllowedDirs, []string{"/media/jav"}) {
		t.Fatalf("AuthenticateAPIKey = %+v err=%v", authed, err)
	}
	if _, err := database.AuthenticateAPIKey(ctx, "kk_invalid"); !errors.Is(err, ErrAPIKeyUnauthorized) {
		t.Fatalf("expected ErrAPIKeyUnauthorized for bad token, got %v", err)
	}
	if err := database.RevokeAPIKey(ctx, created.ID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if _, err := database.AuthenticateAPIKey(ctx, created.PlaintextToken); !errors.Is(err, ErrAPIKeyUnauthorized) {
		t.Fatalf("expected ErrAPIKeyUnauthorized after revoke, got %v", err)
	}
	if err := database.DeleteAPIKey(ctx, created.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	if list, err := database.ListAPIKeys(ctx); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 api keys after delete, got %+v err=%v", list, err)
	}
}

func TestV2MediaFilesPickCodeMigrationAndCRUD(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	dbPath := filepath.Join(dataDir, "kurakeep.db")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}

	// Seed a legacy v2 DB whose media_files table lacks the pick_code column.
	rawDB, err := openSingleConnSQLite(dbPath)
	if err != nil {
		t.Fatalf("open legacy v2 db: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE runs (id INTEGER PRIMARY KEY AUTOINCREMENT, mode TEXT NOT NULL DEFAULT '', trigger TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0, entries_total INTEGER NOT NULL DEFAULT 0, jav_count INTEGER NOT NULL DEFAULT 0, cn_count INTEGER NOT NULL DEFAULT 0, skipped_count INTEGER NOT NULL DEFAULT 0, review_count INTEGER NOT NULL DEFAULT 0, deleted_count INTEGER NOT NULL DEFAULT 0, ops_used INTEGER NOT NULL DEFAULT 0, ai_calls INTEGER NOT NULL DEFAULT 0, ai_failures INTEGER NOT NULL DEFAULT 0, error_msg TEXT NOT NULL DEFAULT '');
		CREATE TABLE history (id INTEGER PRIMARY KEY AUTOINCREMENT, run_id INTEGER NOT NULL DEFAULT 0, ts INTEGER NOT NULL DEFAULT 0, dry_run INTEGER NOT NULL DEFAULT 0, media_type TEXT NOT NULL DEFAULT '', action TEXT NOT NULL DEFAULT '', original_name TEXT NOT NULL DEFAULT '', source_path TEXT NOT NULL DEFAULT '', jav_number TEXT NOT NULL DEFAULT '', jav_provider TEXT NOT NULL DEFAULT '', jav_id TEXT NOT NULL DEFAULT '', jav_title TEXT NOT NULL DEFAULT '', jav_actors TEXT NOT NULL DEFAULT '[]', jav_cover_url TEXT NOT NULL DEFAULT '', jav_suffix TEXT NOT NULL DEFAULT '', target_dir TEXT NOT NULL DEFAULT '', kept_files TEXT NOT NULL DEFAULT '[]', deleted_files TEXT NOT NULL DEFAULT '[]', ai_used INTEGER NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '', cover_file TEXT NOT NULL DEFAULT '', cover_source TEXT NOT NULL DEFAULT '', target_dir_id TEXT NOT NULL DEFAULT '', primary_file_id TEXT NOT NULL DEFAULT '', file_size INTEGER NOT NULL DEFAULT 0, quality_tier TEXT NOT NULL DEFAULT '', quality_json TEXT NOT NULL DEFAULT '', fingerprint TEXT NOT NULL DEFAULT '', suspect_reason TEXT NOT NULL DEFAULT '', last_checked_at INTEGER NOT NULL DEFAULT 0, link_status TEXT NOT NULL DEFAULT '', emby_status TEXT NOT NULL DEFAULT '', user_rating INTEGER NOT NULL DEFAULT 0, user_tags TEXT NOT NULL DEFAULT '[]', emby_item_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE review_queue (id INTEGER PRIMARY KEY AUTOINCREMENT, source_key TEXT UNIQUE NOT NULL, source_dir TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '', source_name TEXT NOT NULL DEFAULT '', is_dir INTEGER NOT NULL DEFAULT 0, route_hint TEXT NOT NULL DEFAULT '', files_json TEXT NOT NULL DEFAULT '[]', detected_type TEXT NOT NULL DEFAULT '', detected_number TEXT NOT NULL DEFAULT '', jav_suffix TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending', manual_number TEXT NOT NULL DEFAULT '', manual_type TEXT NOT NULL DEFAULT '', scraped_json TEXT NOT NULL DEFAULT '{}', preview_target_dir TEXT NOT NULL DEFAULT '', preview_files_json TEXT NOT NULL DEFAULT '[]', deleted_files_json TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE logs (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL DEFAULT 0, level TEXT NOT NULL DEFAULT 'INFO', module TEXT NOT NULL DEFAULT '', run_id INTEGER NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '');
		CREATE TABLE media_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT, scan_revision INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 0,
			history_id INTEGER NOT NULL DEFAULT 0, root_id INTEGER NOT NULL DEFAULT 0, item_key TEXT UNIQUE NOT NULL,
			category_id TEXT NOT NULL DEFAULT '', number TEXT NOT NULL DEFAULT '', original_number TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '', original_title TEXT NOT NULL DEFAULT '', translated_title TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '', original_summary TEXT NOT NULL DEFAULT '', translated_summary TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT '', provider_id TEXT NOT NULL DEFAULT '', homepage TEXT NOT NULL DEFAULT '',
			release_date TEXT NOT NULL DEFAULT '', year INTEGER NOT NULL DEFAULT 0, runtime INTEGER NOT NULL DEFAULT 0,
			director TEXT NOT NULL DEFAULT '', maker TEXT NOT NULL DEFAULT '', label TEXT NOT NULL DEFAULT '', series TEXT NOT NULL DEFAULT '',
			genres_json TEXT NOT NULL DEFAULT '[]', tags_json TEXT NOT NULL DEFAULT '[]', actors_json TEXT NOT NULL DEFAULT '[]',
			user_rating INTEGER NOT NULL DEFAULT 0, user_tags_json TEXT NOT NULL DEFAULT '[]', suffix TEXT NOT NULL DEFAULT '',
			quality_tier TEXT NOT NULL DEFAULT '', has_subtitle INTEGER NOT NULL DEFAULT 0, is_uncensored INTEGER NOT NULL DEFAULT 0,
			is_vr INTEGER NOT NULL DEFAULT 0, is_hdr INTEGER NOT NULL DEFAULT 0, target_dir TEXT NOT NULL DEFAULT '',
			target_dir_id TEXT NOT NULL DEFAULT '', primary_file_id TEXT NOT NULL DEFAULT '', file_size INTEGER NOT NULL DEFAULT 0,
			nfo_xml TEXT NOT NULL DEFAULT '', nfo_updated_at INTEGER NOT NULL DEFAULT 0, locked_fields_json TEXT NOT NULL DEFAULT '[]',
			field_traces_json TEXT NOT NULL DEFAULT '{}', emby_item_id TEXT NOT NULL DEFAULT '', emby_status TEXT NOT NULL DEFAULT '',
			link_status TEXT NOT NULL DEFAULT '', storage_scope TEXT NOT NULL DEFAULT '', ingested_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE media_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT, media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
			version_id INTEGER NOT NULL DEFAULT 0, file_key TEXT UNIQUE NOT NULL, kind TEXT NOT NULL DEFAULT 'video',
			file_name TEXT NOT NULL DEFAULT '', file_path TEXT NOT NULL DEFAULT '', storage_file_id TEXT NOT NULL DEFAULT '',
			size INTEGER NOT NULL DEFAULT 0, mtime INTEGER NOT NULL DEFAULT 0, part INTEGER NOT NULL DEFAULT 0,
			lang TEXT NOT NULL DEFAULT '', fingerprint TEXT NOT NULL DEFAULT '', quality_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO media_items (id, item_key, category_id, number, title, target_dir, storage_scope)
		VALUES (1, 'scope:115:1001::work:/lib/SSIS-001::jav:ssis-001', 'jav', 'SSIS-001', 'Legacy Item', '/lib/SSIS-001', '115:1001');
		INSERT INTO media_files (media_item_id, file_key, kind, file_name, file_path, storage_file_id, size)
		VALUES (1, 'item:1:video:ssis-001.mp4', 'video', 'SSIS-001.mp4', '/lib/SSIS-001/SSIS-001.mp4', 'fid-legacy', 2048);
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatalf("seed legacy v2 schema: %v", err)
	}

	// Open upgrades legacy DB losslessly and adds media_files.pick_code.
	database, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open(legacy v2 db) error = %v", err)
	}
	defer database.Close()
	ctx := context.Background()

	// Verify pick_code column exists via PRAGMA table_info.
	rows, err := database.sqlDB.QueryContext(ctx, `PRAGMA table_info(media_files)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(media_files): %v", err)
	}
	hasPickCode := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if name == "pick_code" {
			hasPickCode = true
		}
	}
	rows.Close()
	if !hasPickCode {
		t.Fatal("expected pick_code column migrated on legacy media_files table")
	}

	// Existing row preserved with empty PickCode.
	legacyFiles, err := database.ListMediaFiles(ctx, 1)
	if err != nil || len(legacyFiles) != 1 || legacyFiles[0].StorageFileID != "fid-legacy" || legacyFiles[0].PickCode != "" {
		t.Fatalf("legacy ListMediaFiles = (%+v, %v)", legacyFiles, err)
	}

	// UpsertMediaFile populates PickCode.
	if err := database.UpsertMediaFile(ctx, &MediaFile{
		MediaItemID:   1,
		FileKey:       "item:1:video:ssis-001.mp4",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      "/lib/SSIS-001/SSIS-001.mp4",
		StorageFileID: "fid-legacy",
		PickCode:      "pc-legacy-1",
		Size:          2048,
	}); err != nil {
		t.Fatalf("UpsertMediaFile(set pick_code): %v", err)
	}
	files, err := database.ListMediaFiles(ctx, 1)
	if err != nil || len(files) != 1 || files[0].PickCode != "pc-legacy-1" {
		t.Fatalf("ListMediaFiles after PickCode upsert = (%+v, %v)", files, err)
	}

	// Same storage_file_id with empty PickCode preserves existing PickCode.
	if err := database.UpsertMediaFile(ctx, &MediaFile{
		MediaItemID:   1,
		FileKey:       "item:1:video:ssis-001.mp4",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      "/lib/SSIS-001/SSIS-001.mp4",
		StorageFileID: "fid-legacy",
		PickCode:      "",
		Size:          2048,
	}); err != nil {
		t.Fatalf("UpsertMediaFile(empty pick_code same fid): %v", err)
	}
	files, err = database.ListMediaFiles(ctx, 1)
	if err != nil || len(files) != 1 || files[0].PickCode != "pc-legacy-1" {
		t.Fatalf("expected PickCode preserved for same storage_file_id, got %+v err=%v", files, err)
	}

	// Changed storage_file_id with empty PickCode clears stale PickCode.
	if err := database.UpsertMediaFile(ctx, &MediaFile{
		MediaItemID:   1,
		FileKey:       "item:1:video:ssis-001.mp4",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      "/lib/SSIS-001/SSIS-001.mp4",
		StorageFileID: "fid-new",
		PickCode:      "",
		Size:          4096,
	}); err != nil {
		t.Fatalf("UpsertMediaFile(empty pick_code new fid): %v", err)
	}
	files, err = database.ListMediaFiles(ctx, 1)
	if err != nil || len(files) != 1 || files[0].PickCode != "" || files[0].StorageFileID != "fid-new" {
		t.Fatalf("expected stale PickCode cleared when storage_file_id changed, got %+v err=%v", files, err)
	}

	// ReplaceMediaFilesForItem and SaveLibraryIndex persist PickCode.
	if err := database.ReplaceMediaFilesForItem(ctx, 1, []MediaFile{
		{
			Kind:          "video",
			FileName:      "SSIS-001.mp4",
			FilePath:      "/lib/SSIS-001/SSIS-001.mp4",
			StorageFileID: "fid-new",
			PickCode:      "pc-replaced",
			Size:          4096,
		},
	}); err != nil {
		t.Fatalf("ReplaceMediaFilesForItem: %v", err)
	}
	files, err = database.ListMediaFiles(ctx, 1)
	if err != nil || len(files) != 1 || files[0].PickCode != "pc-replaced" {
		t.Fatalf("ListMediaFiles after ReplaceMediaFilesForItem = (%+v, %v)", files, err)
	}

	item2 := &MediaItem{
		CategoryID:   "jav",
		Number:       "ABP-999",
		Title:        "SaveIndex Test",
		TargetDir:    "/lib/ABP-999",
		StorageScope: "115:1001",
	}
	if err := database.SaveLibraryIndex(ctx, nil, item2, []MediaFile{
		{
			Kind:          "video",
			FileName:      "ABP-999.mp4",
			FilePath:      "/lib/ABP-999/ABP-999.mp4",
			StorageFileID: "fid-abp",
			PickCode:      "pc-abp-999",
			Size:          8192,
		},
	}, nil); err != nil {
		t.Fatalf("SaveLibraryIndex: %v", err)
	}
	files2, err := database.ListMediaFiles(ctx, item2.ID)
	if err != nil || len(files2) != 1 || files2[0].PickCode != "pc-abp-999" {
		t.Fatalf("ListMediaFiles(item2) = (%+v, %v)", files2, err)
	}
}
