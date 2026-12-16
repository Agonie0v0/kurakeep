package db

import (
	"context"
	"slices"
	"testing"
)

func TestV204MediaLeasesAndPruneProtection(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	var nilDB *DB
	nilRel := nilDB.AcquireMediaItemLease(1)
	nilRel()
	if nilDB.IsMediaItemLocked(1) {
		t.Fatal("nil DB should not lock items")
	}
	nilDirRel := nilDB.AcquireMediaDirLease("local:/a", "/Movies/SSIS-001")
	nilDirRel()
	if nilDB.IsMediaDirLocked("local:/a", "/Movies/SSIS-001") {
		t.Fatal("nil DB should not lock dirs")
	}
	d.AcquireMediaItemLease(0)()
	d.AcquireMediaDirLease("local:/a", "   ")()

	// Refcounting and sync.Once idempotency on item lease.
	relItem1 := d.AcquireMediaItemLease(42)
	relItem2 := d.AcquireMediaItemLease(42)
	if !d.IsMediaItemLocked(42) {
		t.Fatal("expected item 42 to be locked")
	}
	relItem1()
	relItem1() // must be idempotent
	if !d.IsMediaItemLocked(42) {
		t.Fatal("item 42 should remain locked while second lease is active")
	}
	relItem2()
	if d.IsMediaItemLocked(42) {
		t.Fatal("item 42 should be unlocked after both leases release")
	}

	// Refcounting, normalization, and sync.Once idempotency on dir lease.
	relDir1 := d.AcquireMediaDirLease("cd2:HTTPS://127.0.0.1:19798", `\Movies\SSIS-001\`)
	relDir2 := d.AcquireMediaDirLease("cd2:http://127.0.0.1:19798", "/movies/ssis-001")
	if !d.IsMediaDirLocked("cd2:127.0.0.1:19798", "/Movies/SSIS-001") {
		t.Fatal("expected normalized dir lease to match")
	}
	relDir1()
	relDir1() // idempotent
	if !d.IsMediaDirLocked("cd2:127.0.0.1:19798", "/movies/ssis-001") {
		t.Fatal("dir should remain locked while second lease is active")
	}
	relDir2()
	if d.IsMediaDirLocked("cd2:127.0.0.1:19798", "/movies/ssis-001") {
		t.Fatal("dir should be unlocked after both leases release")
	}

	// PruneMissingRootItems skips item-locked, dir-locked, and pending_sync items.
	root := &LibraryRoot{
		Name:         "Movies",
		CategoryID:   "jav",
		Backend:      "local",
		RootKind:     "library",
		RootPath:     "/Movies",
		StorageScope: "local:/root",
	}
	if err := d.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatal(err)
	}
	itemLocked := &MediaItem{RootID: root.ID, Number: "SSIS-001", TargetDir: "/Movies/SSIS-001", StorageScope: "local:/root"}
	dirLocked := &MediaItem{RootID: root.ID, Number: "ABP-002", TargetDir: "/Movies/ABP-002", StorageScope: "local:/root"}
	pendingNFO := &MediaItem{RootID: root.ID, Number: "IPX-003", TargetDir: "/Movies/IPX-003", StorageScope: "local:/root", NFOXML: "<movie/>"}
	unprotected := &MediaItem{RootID: root.ID, Number: "MIDE-004", TargetDir: "/Movies/MIDE-004", StorageScope: "local:/root"}
	for _, it := range []*MediaItem{itemLocked, dirLocked, pendingNFO, unprotected} {
		if err := d.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.BeginMediaNFOSave(ctx, pendingNFO, "<movie><title>Pending</title></movie>", "sha256:abc"); err != nil {
		t.Fatal(err)
	}

	unregItem := d.AcquireMediaItemLease(itemLocked.ID)
	defer unregItem()
	unregDir := d.AcquireMediaDirLease("local:/root", "/Movies/ABP-002")
	defer unregDir()

	pruned, err := d.PruneMissingRootItems(ctx, root.ID, map[string]struct{}{})
	if err != nil {
		t.Fatalf("PruneMissingRootItems error = %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned item, got %d", pruned)
	}
	for _, id := range []int64{itemLocked.ID, dirLocked.ID, pendingNFO.ID} {
		if _, err := d.GetMediaItem(ctx, id); err != nil {
			t.Fatalf("protected item %d missing after prune: %v", id, err)
		}
	}
	if _, err := d.GetMediaItem(ctx, unprotected.ID); err == nil {
		t.Fatal("expected unprotected item to be pruned")
	}
}

func TestV204ListPendingReviewReservationsAndFindBySource(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	// Explicit dir review with files in plan + review_queue.
	rev1 := &ReviewItem{
		SourceKey:  "local:jav:/inbox/jav/pack",
		SourceDir:  "/inbox/jav",
		SourceID:   "/inbox/jav/pack",
		SourceName: "pack",
		IsDir:      true,
		FilesJSON:  `[{"id":"/inbox/jav/pack/SSIS-001.mp4","name":"SSIS-001.mp4"}]`,
		Status:     "pending",
	}
	if err := d.UpsertReviewItem(ctx, rev1); err != nil {
		t.Fatal(err)
	}
	plan1 := &OrganizePlanRecord{
		ReviewID:   rev1.ID,
		SourceKey:  rev1.SourceKey,
		CategoryID: "jav",
		Status:     "planned",
		SourcePath: "/inbox/jav/pack",
		PlanJSON: `{
			"storage_instance_id": "local:C:/data",
			"explicit_mode": "copy",
			"files": [{"id":"/inbox/jav/pack/SSIS-001.mp4","name":"SSIS-001.mp4"}],
			"junk": [{"id":"/inbox/jav/pack/readme.txt","name":"readme.txt"}]
		}`,
	}
	if err := d.SaveOrganizePlan(ctx, plan1); err != nil {
		t.Fatal(err)
	}

	// Non-explicit pending review with manual override.
	rev2 := &ReviewItem{
		SourceKey:    "local:mixed:/inbox/jav/ABP-123.mp4",
		SourceDir:    "/inbox/jav",
		SourceID:     "/inbox/jav/ABP-123.mp4",
		SourceName:   "ABP-123.mp4",
		IsDir:        false,
		FilesJSON:    `[{"id":"/inbox/jav/ABP-123.mp4","name":"ABP-123.mp4"}]`,
		Status:       "pending",
		ManualNumber: "ABP-999",
		ManualType:   "jav",
		ManualTitle:  "Manual Title",
		ScrapedJSON:  `{"movie":{"number":"ABP-999"}}`,
	}
	if err := d.UpsertReviewItem(ctx, rev2); err != nil {
		t.Fatal(err)
	}
	plan2 := &OrganizePlanRecord{
		ReviewID:   rev2.ID,
		SourceKey:  rev2.SourceKey,
		CategoryID: "jav",
		Status:     "planned",
		SourcePath: "/inbox/jav/ABP-123.mp4",
		PlanJSON:   `{"storage_instance_id":"local:C:/data","files":[{"id":"/inbox/jav/ABP-123.mp4","name":"ABP-123.mp4"}]}`,
	}
	if err := d.SaveOrganizePlan(ctx, plan2); err != nil {
		t.Fatal(err)
	}

	// Explicit-only reservation list.
	explicitOnly, err := d.ListPendingReviewReservations(ctx, "local", false)
	if err != nil {
		t.Fatalf("ListPendingReviewReservations(explicit) error = %v", err)
	}
	if len(explicitOnly) != 1 || explicitOnly[0].ReviewID != rev1.ID || !explicitOnly[0].Explicit {
		t.Fatalf("unexpected explicit reservations: %+v", explicitOnly)
	}
	if explicitOnly[0].PlanSourcePath != "/inbox/jav/pack" || explicitOnly[0].StorageScope != NormalizeStorageScope("local:C:/data") {
		t.Fatalf("unexpected reservation metadata: %+v", explicitOnly[0])
	}
	if !slices.Contains(explicitOnly[0].FileIDs, "/inbox/jav/pack/SSIS-001.mp4") ||
		!slices.Contains(explicitOnly[0].FilePaths, "/inbox/jav/pack/readme.txt") {
		t.Fatalf("missing file IDs or paths: %+v", explicitOnly[0])
	}

	// All pending reservations.
	allPending, err := d.ListPendingReviewReservations(ctx, "local", true)
	if err != nil {
		t.Fatalf("ListPendingReviewReservations(all) error = %v", err)
	}
	if len(allPending) != 2 {
		t.Fatalf("expected 2 pending reservations, got %d: %+v", len(allPending), allPending)
	}

	// FindPendingReviewBySource matches by source_key or same-backend source_id.
	found, err := d.FindPendingReviewBySource(ctx, "local", "local:jav:/inbox/jav/ABP-123.mp4", "/inbox/jav/ABP-123.mp4")
	if err != nil {
		t.Fatalf("FindPendingReviewBySource error = %v", err)
	}
	if found == nil || found.ID != rev2.ID || found.ManualNumber != "ABP-999" || found.PlanID != plan2.ID {
		t.Fatalf("unexpected FindPendingReviewBySource result: %+v", found)
	}
	absent, err := d.FindPendingReviewBySource(ctx, "local", "local:jav:/inbox/jav/MISSING.mp4", "/inbox/jav/MISSING.mp4")
	if err != nil || absent != nil {
		t.Fatalf("expected (nil, nil) when absent, got (%+v, %v)", absent, err)
	}
}

func TestV204BeginAndCompleteMediaNFODelivery(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	item := &MediaItem{
		ItemKey: "scope:local:/root::work:/movies/ssis-001::jav:ssis-001",
		Number:  "SSIS-001",
		Title:   "Original",
	}
	if err := d.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}

	rev1, err := d.BeginMediaNFOSave(ctx, item, "<movie><title>Edit 1</title></movie>", "sha256:111")
	if err != nil {
		t.Fatalf("BeginMediaNFOSave(1) error = %v", err)
	}
	if rev1 <= 0 {
		t.Fatalf("expected positive revision, got %d", rev1)
	}
	assets, err := d.ListMediaAssets(ctx, item.ID)
	if err != nil || len(assets) != 1 || assets[0].Status != "pending_sync" || assets[0].Fingerprint != "sha256:111" {
		t.Fatalf("expected pending_sync nfo asset, got %+v err=%v", assets, err)
	}

	// Simulate a concurrent edit advancing revision before edit 1 finishes delivery.
	rev2, err := d.BeginMediaNFOSave(ctx, item, "<movie><title>Edit 2</title></movie>", "sha256:222")
	if err != nil {
		t.Fatalf("BeginMediaNFOSave(2) error = %v", err)
	}
	if rev2 <= rev1 {
		t.Fatalf("expected rev2 > rev1, got %d <= %d", rev2, rev1)
	}

	ok1, err := d.CompleteMediaNFODelivery(ctx, item.ID, rev1, &MediaAsset{Status: "present", LocalPath: "/Movies/SSIS-001/movie.nfo", Fingerprint: "sha256:111"})
	if err != nil || ok1 {
		t.Fatalf("stale CompleteMediaNFODelivery should return (false, nil), got (%v, %v)", ok1, err)
	}

	ok2, err := d.CompleteMediaNFODelivery(ctx, item.ID, rev2, &MediaAsset{Status: "present", LocalPath: "/Movies/SSIS-001/movie.nfo", Fingerprint: "sha256:222"})
	if err != nil || !ok2 {
		t.Fatalf("current CompleteMediaNFODelivery should return (true, nil), got (%v, %v)", ok2, err)
	}
	assets, err = d.ListMediaAssets(ctx, item.ID)
	if err != nil || len(assets) != 1 || assets[0].Status != "present" || assets[0].Fingerprint != "sha256:222" {
		t.Fatalf("unexpected final nfo asset: %+v err=%v", assets, err)
	}
}
