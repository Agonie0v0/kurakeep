package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestOfflineWatchSyncsSnapshotAndPrunesLocalTasksWhenAutoOrganizeDisabled(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.Backend115)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	now := time.Unix(1700100000, 0)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.Cookies115 = "UID=1_A1_1; CID=c; SEID=s"
		c.Engine.AutoOrganizeOffline = false
	})
	cfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	fp := OfflineConfigFingerprint(cfg)

	// Pre-seed an existing snapshot with 115 resolved target map so we verify metadata preservation.
	prevSnap := persistedOfflineSnapshot{
		Fingerprint:       fp,
		SyncedAt:          now.Unix() - 3600,
		Backend:           config.Backend115,
		Supported:         true,
		Tasks:             []storage.OfflineTask{},
		InboxRefs:         []string{"/inbox/cn", "999001"},
		ResolvedTargetMap: map[string]string{"/inbox/cn": "999001"},
	}
	if b, err := json.Marshal(prevSnap); err != nil {
		t.Fatalf("marshal prevSnap: %v", err)
	} else if err := database.SetKV(ctx, KVOfflineSnapshot, string(b)); err != nil {
		t.Fatalf("SetKV prevSnap: %v", err)
	}

	ed2kURL := "ed2k://|file|EBWH-384_restored_LTX.mp4|9196110402|43053AB9544930D71585B2FFA1EF2215|/"
	localTasks := persistedOfflineLocalTasks{
		Fingerprint: fp,
		Tasks: []storage.OfflineTask{
			{
				Name:       "EBWH-384_restored_LTX.mp4",
				Status:     0,
				StatusText: storage.OfflineStatusRunning,
				Percent:    0,
				URL:        ed2kURL,
				SavePath:   "/inbox/cn",
				AddTime:    now.Unix() - 60,
			},
		},
	}
	if b, err := json.Marshal(localTasks); err != nil {
		t.Fatalf("marshal localTasks: %v", err)
	} else if err := database.SetKV(ctx, KVOfflineLocalTasks, string(b)); err != nil {
		t.Fatalf("SetKV localTasks: %v", err)
	}

	// Cloud reports task finished (SavePath empty as 115 often omits it, only DirID populated).
	ms.setOfflineTasks([]storage.OfflineTask{
		{
			InfoHash:   "115-ed2k-done-hash",
			Name:       "EBWH-384_restored_LTX.mp4",
			Status:     2,
			StatusText: storage.OfflineStatusDone,
			Percent:    100,
			URL:        ed2kURL,
			DirID:      "999001",
			AddTime:    now.Unix() - 60,
			UpdateTime: now.Unix() - 10,
		},
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	defer eng.Stop()

	// Pending local task makes hasTrackedOrActiveOfflineTasks return true even with empty tracked hashes.
	if !eng.hasTrackedOrActiveOfflineTasks(ctx) {
		t.Fatalf("expected hasTrackedOrActiveOfflineTasks=true when local tasks exist")
	}

	// First tick syncs cloud snapshot and prunes reconciled local tasks without triggering StartRun.
	eng.maybeTriggerOfflineAutoOrganize(ctx)

	if got := ms.listOfflineCount(); got != 1 {
		t.Fatalf("expected 1 ListOfflineTasks call on first watch tick, got %d", got)
	}
	runs, _ := database.ListRuns(ctx, 10)
	if len(runs) != 0 {
		t.Fatalf("AutoOrganizeOffline=false must not start organize run, got %d runs", len(runs))
	}

	// Verify KVOfflineSnapshot was updated with done status, synced_at, and preserved 115 resolved map.
	snapRaw, found, err := database.GetKV(ctx, KVOfflineSnapshot)
	if err != nil || !found {
		t.Fatalf("GetKV(%s) found=%v err=%v", KVOfflineSnapshot, found, err)
	}
	var gotSnap persistedOfflineSnapshot
	if err := json.Unmarshal([]byte(snapRaw), &gotSnap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if gotSnap.Fingerprint != fp || gotSnap.SyncedAt != now.Unix() || len(gotSnap.Tasks) != 1 {
		t.Fatalf("unexpected synced snapshot: %+v", gotSnap)
	}
	if gotSnap.Tasks[0].StatusText != storage.OfflineStatusDone || gotSnap.Tasks[0].Percent != 100 {
		t.Fatalf("expected snapshot task done/100%%, got %+v", gotSnap.Tasks[0])
	}
	if gotSnap.Tasks[0].SavePath != "/inbox/cn" {
		t.Fatalf("expected SavePath enriched from local task, got %q", gotSnap.Tasks[0].SavePath)
	}
	if gotSnap.ResolvedTargetMap["/inbox/cn"] != "999001" {
		t.Fatalf("expected ResolvedTargetMap preserved, got %+v", gotSnap.ResolvedTargetMap)
	}

	// Verify KVOfflineLocalTasks was pruned.
	localRaw, found, err := database.GetKV(ctx, KVOfflineLocalTasks)
	if err != nil || !found {
		t.Fatalf("GetKV(%s) found=%v err=%v", KVOfflineLocalTasks, found, err)
	}
	var gotLocal persistedOfflineLocalTasks
	if err := json.Unmarshal([]byte(localRaw), &gotLocal); err != nil {
		t.Fatalf("unmarshal local tasks: %v", err)
	}
	if len(gotLocal.Tasks) != 0 {
		t.Fatalf("expected reconciled local tasks pruned, got %+v", gotLocal.Tasks)
	}

	// Second tick makes 0 additional cloud calls since no active or pending tasks remain.
	eng.maybeTriggerOfflineAutoOrganize(ctx)
	if got := ms.listOfflineCount(); got != 1 {
		t.Fatalf("expected 0 extra calls once all tasks completed, got %d", got)
	}
}

func TestOfflineWatchTracksAndAutoOrganizesED2KByURLKey(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	now := time.Unix(1700110000, 0)
	doneFile := ms.addFile(cnInbox, "ED2K秒传片.mp4", 60*1024*1024, now.Unix()-5)

	ed2kURL := "ed2k://|file|ED2K秒传片.mp4|62914560|43053AB9544930D71585B2FFA1EF2215|/"
	ms.setOfflineTasks([]storage.OfflineTask{
		{
			InfoHash:   "backend-ed2k-hash-001",
			Name:       "ED2K秒传片.mp4",
			SavePath:   "/inbox/cn",
			Status:     2,
			StatusText: storage.OfflineStatusDone,
			Percent:    100,
			URL:        ed2kURL,
		},
	})

	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Engine.DryRun = false
		c.Engine.AutoOrganizeOffline = true
		c.Engine.SettleMinutes = 10
	})

	trackedJSON, _ := json.Marshal([]string{"url:" + strings.ToLower(ed2kURL)})
	if err := database.SetKV(ctx, KVOfflineTrackedHashes, string(trackedJSON)); err != nil {
		t.Fatalf("SetKV tracked: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	eng.maybeTriggerOfflineAutoOrganize(ctx)
	for range 200 {
		if !eng.IsRunning() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	eng.Stop()

	if ms.exists(doneFile) {
		t.Fatalf("expected completed ED2K offline file to be organized out of inbox")
	}

	runs, _ := database.ListRuns(ctx, 10)
	if len(runs) != 1 || runs[0].Trigger != "offline_auto" {
		t.Fatalf("expected 1 offline_auto run, got %+v", runs)
	}

	// Both hash organized and url: alias pruned from tracked hashes so next poll makes 0 calls.
	remainingTracked := eng.readKVHashList(ctx, KVOfflineTrackedHashes)
	if len(remainingTracked) != 0 {
		t.Fatalf("expected url: tracked alias pruned after organize, got %v", remainingTracked)
	}

	ms.resetListOfflineCount()
	eng2 := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	eng2.maybeTriggerOfflineAutoOrganize(ctx)
	eng2.Stop()
	if got := ms.listOfflineCount(); got != 0 {
		t.Fatalf("expected 0 ListOfflineTasks calls after ED2K auto-organize completed, got %d", got)
	}
}
