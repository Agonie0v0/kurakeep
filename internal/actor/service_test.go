package actor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type fakeEmbyClient struct {
	configured bool

	mu              sync.Mutex
	personsByName   map[string]*emby.Person
	personsByID     map[string]emby.Person
	itemPeople      map[string][]emby.PersonRef
	findErrByName   map[string]error
	imagesByID      map[string][]byte
	fetchImgErr     map[string]error
	fetchImageCalls map[string]int
	updatedMeta     map[string]emby.PersonMetadataUpdate
	uploadedImages  map[string][]byte

	onFind func(name string)
}

func newFakeEmbyClient() *fakeEmbyClient {
	return &fakeEmbyClient{
		configured:      true,
		personsByName:   make(map[string]*emby.Person),
		personsByID:     make(map[string]emby.Person),
		itemPeople:      make(map[string][]emby.PersonRef),
		findErrByName:   make(map[string]error),
		imagesByID:      make(map[string][]byte),
		fetchImgErr:     make(map[string]error),
		fetchImageCalls: make(map[string]int),
		updatedMeta:     make(map[string]emby.PersonMetadataUpdate),
		uploadedImages:  make(map[string][]byte),
	}
}

func (f *fakeEmbyClient) Configured() bool {
	return f.configured
}

func (f *fakeEmbyClient) FindPersonByName(ctx context.Context, name string) (*emby.Person, error) {
	if f.onFind != nil {
		f.onFind(name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.findErrByName[name]; ok {
		return nil, err
	}
	p, ok := f.personsByName[name]
	if !ok || p == nil {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakeEmbyClient) GetPerson(ctx context.Context, personID string) (emby.Person, error) {
	if err := ctx.Err(); err != nil {
		return emby.Person{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.personsByID[personID]
	if !ok {
		return emby.Person{}, emby.ErrPersonNotFound
	}
	return p, nil
}

func (f *fakeEmbyClient) GetItemPeople(ctx context.Context, itemID string) ([]emby.PersonRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	people := f.itemPeople[itemID]
	out := make([]emby.PersonRef, len(people))
	copy(out, people)
	return out, nil
}

func (f *fakeEmbyClient) FetchImageWithWidth(ctx context.Context, itemID, _ string, _ int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetchImageCalls[itemID]++
	if err, ok := f.fetchImgErr[itemID]; ok {
		return nil, "", err
	}
	data, ok := f.imagesByID[itemID]
	if !ok {
		return nil, "", emby.ErrImageNotFound
	}
	return append([]byte(nil), data...), "image/jpeg", nil
}

func (f *fakeEmbyClient) UpdatePersonMetadata(ctx context.Context, personID string, upd emby.PersonMetadataUpdate) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updatedMeta[personID] = upd
	return nil
}

func (f *fakeEmbyClient) UploadPersonImage(ctx context.Context, personID, _ string, data []byte, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadedImages[personID] = append([]byte(nil), data...)
	return nil
}

func openTestService(t *testing.T, fake *fakeEmbyClient) (*Service, *db.DB, string) {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(dir)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	svc := New(
		database,
		func(context.Context) (config.AppConfig, error) { return config.AppConfig{}, nil },
		func(config.AppConfig) EmbyClient { return fake },
		dir,
	)
	return svc, database, dir
}

func TestSyncFromLibraryPagingAndIdempotency(t *testing.T) {
	svc, database, _ := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	// Insert 505 media items (> mediaPageSize 500) to exercise multi-page scanning.
	for i := 1; i <= 505; i++ {
		actors := []string{"三上悠亜", "  三上悠亜 "}
		if i%2 == 0 {
			actors = append(actors, "河北彩花")
		}
		if err := database.UpsertMediaItem(ctx, &db.MediaItem{
			ItemKey: fmt.Sprintf("item-%03d", i),
			Number:  fmt.Sprintf("SSIS-%03d", i),
			Title:   fmt.Sprintf("Title %d", i),
			Actors:  actors,
		}); err != nil {
			t.Fatalf("UpsertMediaItem %d: %v", i, err)
		}
	}

	res1, err := svc.SyncFromLibrary(ctx)
	if err != nil {
		t.Fatalf("SyncFromLibrary 1: %v", err)
	}
	if res1.MediaScanned != 505 || res1.MediaUpdated != 505 || res1.ActorsTotal != 2 {
		t.Fatalf("unexpected SyncResult 1: %+v", res1)
	}

	// Second run must be a no-op because links match MediaItem.Actors.
	res2, err := svc.SyncFromLibrary(ctx)
	if err != nil {
		t.Fatalf("SyncFromLibrary 2: %v", err)
	}
	if res2.MediaScanned != 505 || res2.MediaUpdated != 0 || res2.LinksSynced != 0 {
		t.Fatalf("expected idempotent SyncResult 2, got %+v", res2)
	}

	// Change one media item's actors -> only that item re-syncs.
	item1, err := database.GetMediaItemByKey(ctx, "item-001")
	if err != nil {
		t.Fatalf("GetMediaItemByKey: %v", err)
	}
	item1.Actors = []string{"三上悠亜", "枫可怜"}
	if err := database.UpsertMediaItem(ctx, item1); err != nil {
		t.Fatalf("update item-001: %v", err)
	}

	res3, err := svc.SyncFromLibrary(ctx)
	if err != nil {
		t.Fatalf("SyncFromLibrary 3: %v", err)
	}
	if res3.MediaUpdated != 1 || res3.ActorsTotal != 3 {
		t.Fatalf("unexpected SyncResult 3: %+v", res3)
	}
}

func TestActorCRUDExtrasAndDelete(t *testing.T) {
	svc, database, dir := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	// Create actor with KV extras (TMDB ID & photos).
	created, err := svc.UpsertActor(ctx, ActorInput{
		Name:      "三上悠亜",
		Aliases:   []string{"鬼頭桃菜", "Yua Mikami"},
		AvatarURL: "https://img.example/yua.jpg",
		Bio:       "Actor bio",
		TMDBID:    "19001",
		Photos:    []string{"https://img.example/p1.jpg", "https://img.example/p1.jpg", "https://img.example/p2.jpg"},
	})
	if err != nil {
		t.Fatalf("UpsertActor create: %v", err)
	}
	if created.TMDBID != "19001" || len(created.Photos) != 2 {
		t.Fatalf("unexpected extras on created actor: %+v", created)
	}

	// Create a second actor whose Name matches created's alias, to verify GetActor.Movies
	// only returns movies directly linked in media_actors for that actor ID.
	other, err := svc.UpsertActor(ctx, ActorInput{Name: "Yua Mikami"})
	if err != nil {
		t.Fatalf("UpsertActor other: %v", err)
	}
	m1 := &db.MediaItem{ItemKey: "k1", Number: "SSIS-001", TranslatedTitle: "电影一"}
	m2 := &db.MediaItem{ItemKey: "k2", Number: "SSIS-002", Title: "电影二"}
	if err := database.UpsertMediaItem(ctx, m1); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaItem(ctx, m2); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, m1.ID, []db.MediaActorLink{{ActorID: created.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, m2.ID, []db.MediaActorLink{{ActorID: other.ID}}); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetActor(ctx, other.ID)
	if err != nil {
		t.Fatalf("GetActor other: %v", err)
	}
	if len(detail.Movies) != 1 || detail.Movies[0].Number != "SSIS-002" {
		t.Fatalf("expected only SSIS-002 for other actor, got %+v", detail.Movies)
	}

	list, err := svc.ListActors(ctx, ListQuery{Query: "鬼頭"})
	if err != nil || len(list) != 1 || list[0].ID != created.ID || list[0].TMDBID != "19001" {
		t.Fatalf("ListActors mismatch: list=%+v err=%v", list, err)
	}

	// Write cached avatar and verify DeleteActor cleans index, KV, and cached image while keeping media.
	if err := svc.writeActorAvatar(created.ID, []byte("fake-jpg")); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteActor(ctx, created.ID); err != nil {
		t.Fatalf("DeleteActor: %v", err)
	}
	if _, err := svc.GetActor(ctx, created.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows after delete, got %v", err)
	}
	if raw, ok, _ := database.GetKV(ctx, extraKVKey(created.ID)); ok && raw != "" {
		t.Fatalf("expected actor_extra KV cleared, got %q", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "actors", fmt.Sprintf("%d.jpg", created.ID))); !os.IsNotExist(err) {
		t.Fatalf("expected cached avatar deleted, stat err=%v", err)
	}
	if _, err := database.GetMediaItem(ctx, m1.ID); err != nil {
		t.Fatalf("DeleteActor should not delete media item: %v", err)
	}
}

func TestConflictsPreviewAndMergeParity(t *testing.T) {
	svc, database, _ := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	// Target has no avatar/bio/tmdb yet, so merge should inherit them from sources.
	target, err := svc.UpsertActor(ctx, ActorInput{
		Name:    "Yua Mikami",
		Aliases: []string{"三上悠亜"},
		Photos:  []string{"https://img/target.jpg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	src1, err := svc.UpsertActor(ctx, ActorInput{
		Name:      "YuaMikami",
		Aliases:   []string{"鬼頭桃菜"},
		AvatarURL: "https://img/src1.jpg",
		TMDBID:    "5566",
		Photos:    []string{"https://img/s1.jpg", "https://img/target.jpg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	src2, err := svc.UpsertActor(ctx, ActorInput{
		Name:      "三上悠亜",
		AvatarURL: "https://img/src2.jpg",
		Bio:       "Merged bio from src2",
		Photos:    []string{"https://img/s2.jpg"},
	})
	if err != nil {
		t.Fatal(err)
	}

	conflicts, err := svc.FindConflicts(ctx)
	if err != nil {
		t.Fatalf("FindConflicts: %v", err)
	}
	if len(conflicts) == 0 {
		t.Fatal("expected actor conflicts to be detected")
	}

	mA := &db.MediaItem{ItemKey: "ma", Number: "ABP-001", Title: "Movie A"}
	mB := &db.MediaItem{ItemKey: "mb", Number: "ABP-002", Title: "Movie B"}
	if err := database.UpsertMediaItem(ctx, mA); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaItem(ctx, mB); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, mA.ID, []db.MediaActorLink{{ActorID: target.ID}, {ActorID: src1.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, mB.ID, []db.MediaActorLink{{ActorID: src2.ID}}); err != nil {
		t.Fatal(err)
	}

	sourceIDs := []int64{src1.ID, src2.ID, src1.ID, target.ID}
	preview, err := svc.PreviewMerge(ctx, target.ID, sourceIDs)
	if err != nil {
		t.Fatalf("PreviewMerge: %v", err)
	}
	if preview.AffectedCount != 2 || preview.AvatarURL != "https://img/src1.jpg" || preview.Bio != "Merged bio from src2" || preview.TMDBID != "5566" {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	merged, err := svc.MergeActors(ctx, target.ID, sourceIDs)
	if err != nil {
		t.Fatalf("MergeActors: %v", err)
	}
	if !slices.Equal(merged.MergedAliases, preview.MergedAliases) || merged.AffectedCount != preview.AffectedCount {
		t.Fatalf("MergeActors result != PreviewMerge: merged=%+v preview=%+v", merged, preview)
	}

	detail, err := svc.GetActor(ctx, target.ID)
	if err != nil {
		t.Fatalf("GetActor after merge: %v", err)
	}
	if !slices.Equal(detail.Aliases, preview.MergedAliases) {
		t.Fatalf("DB aliases %v != preview %v", detail.Aliases, preview.MergedAliases)
	}
	if detail.AvatarURL != preview.AvatarURL || detail.Bio != preview.Bio || detail.TMDBID != preview.TMDBID {
		t.Fatalf("target fields mismatch preview: detail=%+v preview=%+v", detail, preview)
	}
	if !slices.Equal(detail.Photos, preview.Photos) || len(detail.Movies) != 2 {
		t.Fatalf("photos/movies mismatch after merge: detail=%+v preview=%+v", detail, preview)
	}
	if _, err := svc.GetActor(ctx, src1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected source 1 deleted, got %v", err)
	}
	if raw, ok, _ := database.GetKV(ctx, extraKVKey(src1.ID)); ok && raw != "" {
		t.Fatalf("expected source 1 KV cleared, got %q", raw)
	}
}

func TestEmbyBackfillPullPushOnlyMissingAndErrorCap(t *testing.T) {
	fake := newFakeEmbyClient()
	svc, database, dir := openTestService(t, fake)
	ctx := context.Background()

	// 1. Actor synced via pull (bio + primary avatar + TMDB ID).
	aPull, err := svc.UpsertActor(ctx, ActorInput{Name: "PullActor"})
	if err != nil {
		t.Fatal(err)
	}
	fake.personsByName["PullActor"] = &emby.Person{
		ID:              "ep-pull",
		Name:            "PullActor",
		Overview:        "Pulled bio",
		ProviderIDs:     map[string]string{"Tmdb": "321"},
		HasPrimaryImage: true,
	}
	fake.imagesByID["ep-pull"] = []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}

	// 2. Actor not found in Emby.
	aNotFound, err := svc.UpsertActor(ctx, ActorInput{Name: "MissingActor"})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Actor with local bio + avatar pushed to Emby.
	aPush, err := svc.UpsertActor(ctx, ActorInput{
		Name:   "PushActor",
		Bio:    "Local pushed bio",
		TMDBID: "888",
	})
	if err != nil {
		t.Fatal(err)
	}
	localJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 9, 8, 7}
	if err := svc.writeActorAvatar(aPush.ID, localJPEG); err != nil {
		t.Fatal(err)
	}
	aPushDB, _ := database.GetActor(ctx, aPush.ID)
	aPushDB.AvatarCache = svc.actorAvatarRelPath(aPush.ID)
	if err := database.UpsertActor(ctx, aPushDB); err != nil {
		t.Fatal(err)
	}
	fake.personsByName["PushActor"] = &emby.Person{
		ID:              "ep-push",
		Name:            "PushActor",
		HasPrimaryImage: false,
	}

	// 4. Create 55 failing actors to verify error list cap at 50.
	for i := 1; i <= 55; i++ {
		name := fmt.Sprintf("FailActor-%02d", i)
		if _, err := svc.UpsertActor(ctx, ActorInput{Name: name}); err != nil {
			t.Fatal(err)
		}
		fake.findErrByName[name] = errors.New("emby 500 error")
	}

	// First run: Pull + NotFound + Push (limit not set -> all 58).
	startStatus, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{PushToEmby: true})
	if err != nil {
		t.Fatalf("StartEmbyBackfill: %v", err)
	}
	if startStatus.Total != 58 {
		t.Fatalf("expected total 58, got %+v", startStatus)
	}
	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatalf("WaitEmbyBackfill: %v", err)
	}

	doneStatus := svc.GetEmbySyncStatus()
	if doneStatus.Running || doneStatus.Done != 58 || doneStatus.Synced != 2 || doneStatus.NotFound != 1 || doneStatus.Failed != 55 {
		t.Fatalf("unexpected done status: %+v", doneStatus)
	}
	if len(doneStatus.Errors) != 50 {
		t.Fatalf("expected errors capped at 50, got %d", len(doneStatus.Errors))
	}

	// Verify PullActor DB + cached file on disk.
	gotPull, err := svc.GetActor(ctx, aPull.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPull.EmbyPersonID != "ep-pull" || gotPull.EmbySyncStatus != "synced" || gotPull.Bio != "Pulled bio" || gotPull.TMDBID != "321" {
		t.Fatalf("PullActor mismatch: %+v", gotPull)
	}
	if _, err := os.Stat(filepath.Join(dir, "actors", fmt.Sprintf("%d.jpg", aPull.ID))); err != nil {
		t.Fatalf("expected downloaded portrait file: %v", err)
	}

	// Verify NotFound status.
	gotNF, _ := svc.GetActor(ctx, aNotFound.ID)
	if gotNF.EmbySyncStatus != "not_found" {
		t.Fatalf("expected not_found, got %q", gotNF.EmbySyncStatus)
	}

	// Verify PushActor pushed bio, TMDB ID, and image bytes to Emby.
	if upd, ok := fake.updatedMeta["ep-push"]; !ok || upd.Overview == nil || *upd.Overview != "Local pushed bio" || upd.ProviderIDs["Tmdb"] != "888" {
		t.Fatalf("expected pushed metadata for ep-push, got %+v", fake.updatedMeta["ep-push"])
	}
	if img := fake.uploadedImages["ep-push"]; !slices.Equal(img, localJPEG) {
		t.Fatalf("expected uploaded image bytes for ep-push, got %v", img)
	}

	// Second run with OnlyMissing + Limit=2 should skip the 2 already-complete synced actors!
	onlyStatus, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{OnlyMissing: true, Limit: 2})
	if err != nil {
		t.Fatalf("StartEmbyBackfill OnlyMissing: %v", err)
	}
	if onlyStatus.Total != 2 {
		t.Fatalf("expected OnlyMissing+Limit=2 total=2, got %+v", onlyStatus)
	}
	_ = svc.WaitEmbyBackfill(ctx)

	// Unconfigured Emby client should fail synchronously.
	fake.configured = false
	if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{}); !errors.Is(err, ErrEmbyNotConfigured) {
		t.Fatalf("expected ErrEmbyNotConfigured, got %v", err)
	}
}

func TestEmbyBackfillConcurrencyAndCancel(t *testing.T) {
	fake := newFakeEmbyClient()
	svc, _, _ := openTestService(t, fake)
	ctx := context.Background()

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once

	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("SlowActor-%d", i)
		if _, err := svc.UpsertActor(ctx, ActorInput{Name: name}); err != nil {
			t.Fatal(err)
		}
		fake.personsByName[name] = &emby.Person{ID: fmt.Sprintf("ep-%d", i), Name: name}
	}

	var calls atomic.Int32
	fake.onFind = func(_ string) {
		if calls.Add(1) == 1 {
			once.Do(func() { close(firstStarted) })
			<-releaseFirst
		}
	}

	if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{}); err != nil {
		t.Fatalf("StartEmbyBackfill: %v", err)
	}
	<-firstStarted

	// Concurrent start must fail with ErrBackfillRunning.
	if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{}); !errors.Is(err, ErrBackfillRunning) {
		t.Fatalf("expected ErrBackfillRunning, got %v", err)
	}

	// Concurrent status reads while running must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				st := svc.GetEmbySyncStatus()
				_ = len(st.Errors)
				time.Sleep(time.Millisecond)
			}
		}()
	}

	svc.CancelEmbyBackfill()
	close(releaseFirst)
	wg.Wait()

	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatalf("WaitEmbyBackfill after cancel: %v", err)
	}
	st := svc.GetEmbySyncStatus()
	if st.Running || st.FinishedAt == 0 || st.Done >= st.Total {
		t.Fatalf("expected canceled partial run, got %+v", st)
	}

	// NewDefault compiles and runs safely.
	defSvc := NewDefault(nil, "")
	if defSvc.dataDir != "./data" {
		t.Fatalf("expected default dataDir ./data, got %q", defSvc.dataDir)
	}
	if _, err := defSvc.SyncFromLibrary(ctx); !errors.Is(err, ErrDBNotInitialized) {
		t.Fatalf("expected ErrDBNotInitialized for nil DB, got %v", err)
	}
}

func TestEmbyTargetedBackfillPushesBioAndAvatarEvenWhenOnlyMissing(t *testing.T) {
	fake := newFakeEmbyClient()
	svc, database, _ := openTestService(t, fake)
	ctx := context.Background()

	// Local actor already marked "synced" locally with bio, TMDB ID, and cached avatar,
	// while Emby's Person record currently lacks overview and primary image!
	targetActor, err := svc.UpsertActor(ctx, ActorInput{
		Name:   "三上悠亚",
		Bio:    "Local Bio To Push",
		TMDBID: "9001",
	})
	if err != nil {
		t.Fatal(err)
	}
	localJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 4, 5, 6}
	if err := svc.writeActorAvatar(targetActor.ID, localJPEG); err != nil {
		t.Fatal(err)
	}
	targetDB, _ := database.GetActor(ctx, targetActor.ID)
	targetDB.AvatarCache = svc.actorAvatarRelPath(targetActor.ID)
	targetDB.EmbyPersonID = "ep-yua"
	targetDB.EmbySyncStatus = "synced"
	if err := database.UpsertActor(ctx, targetDB); err != nil {
		t.Fatal(err)
	}

	// Unrelated actor in DB must NOT be touched when targeting EmbyItemID="item-99".
	if _, err := svc.UpsertActor(ctx, ActorInput{Name: "UnrelatedActor", Bio: "Should Not Push"}); err != nil {
		t.Fatal(err)
	}
	fake.personsByName["UnrelatedActor"] = &emby.Person{ID: "ep-other", Name: "UnrelatedActor"}

	fake.personsByID["ep-yua"] = emby.Person{
		ID:              "ep-yua",
		Name:            "三上悠亚",
		Overview:        "",
		HasPrimaryImage: false,
	}
	fake.itemPeople["item-99"] = []emby.PersonRef{
		{ID: "ep-yua", Name: "三上悠亚", Type: "Actor"},
	}

	st, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{
		EmbyItemID:  "item-99",
		OnlyMissing: true,
		PushToEmby:  true,
	})
	if err != nil {
		t.Fatalf("StartEmbyBackfill(EmbyItemID): %v", err)
	}
	if st.Total != 1 {
		t.Fatalf("expected targeted backfill total=1, got %+v", st)
	}
	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatalf("WaitEmbyBackfill: %v", err)
	}

	done := svc.GetEmbySyncStatus()
	if done.Synced != 1 || done.Failed != 0 {
		t.Fatalf("expected synced=1 failed=0, got %+v", done)
	}
	if upd, ok := fake.updatedMeta["ep-yua"]; !ok || upd.Overview == nil || *upd.Overview != "Local Bio To Push" || upd.ProviderIDs["Tmdb"] != "9001" {
		t.Fatalf("expected bio & TMDB ID pushed back to Emby even with OnlyMissing=true, got %+v", fake.updatedMeta["ep-yua"])
	}
	if img := fake.uploadedImages["ep-yua"]; !slices.Equal(img, localJPEG) {
		t.Fatalf("expected avatar pushed back to Emby, got %v", img)
	}
	if _, touched := fake.updatedMeta["ep-other"]; touched {
		t.Fatalf("unrelated actor should not have been targeted: %+v", fake.updatedMeta)
	}
}

func TestEmbyTargetedBackfillEmptyPeopleZeroPushes(t *testing.T) {
	fake := newFakeEmbyClient()
	svc, database, _ := openTestService(t, fake)
	ctx := context.Background()

	// Seed an existing local actor with bio & avatar so an untargeted backfill WOULD push it.
	a, err := svc.UpsertActor(ctx, ActorInput{
		Name:   "ExistingActor",
		Bio:    "Must Not Be Pushed",
		TMDBID: "1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	localJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}
	if err := svc.writeActorAvatar(a.ID, localJPEG); err != nil {
		t.Fatal(err)
	}
	adb, _ := database.GetActor(ctx, a.ID)
	adb.AvatarCache = svc.actorAvatarRelPath(a.ID)
	_ = database.UpsertActor(ctx, adb)
	fake.personsByName["ExistingActor"] = &emby.Person{ID: "ep-existing", Name: "ExistingActor"}

	// Emby returns 0 people for item-empty -> MUST NOT fall back to full-DB push!
	fake.itemPeople["item-empty"] = []emby.PersonRef{}

	st, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{
		EmbyItemID:  "item-empty",
		OnlyMissing: true,
		PushToEmby:  true,
	})
	if err != nil {
		t.Fatalf("StartEmbyBackfill(empty item): %v", err)
	}
	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatalf("WaitEmbyBackfill: %v", err)
	}
	if st.Total != 0 || len(fake.updatedMeta) != 0 || len(fake.uploadedImages) != 0 {
		t.Fatalf("expected 0 pushes when Emby returns 0 people, got status=%+v updated=%+v uploaded=%d",
			st, fake.updatedMeta, len(fake.uploadedImages))
	}
}

func TestSetStorageFactory(t *testing.T) {
	fake := newFakeEmbyClient()
	svc, database, _ := openTestService(t, fake)
	ctx := context.Background()

	// nil argument is a safe no-op and must not clear the default factory.
	svc.SetStorageFactory(nil)
	if svc.storageFactory == nil {
		t.Fatal("SetStorageFactory(nil) cleared storageFactory")
	}

	rootDir := t.TempDir()
	movieDir := filepath.Join(rootDir, "SSIS-777")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "movie.nfo"), []byte(`<movie><title>T</title><actor><name>OldName</name></actor></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootDir
	cfg.Artwork.Mode = config.ArtworkModeCloud
	cfg.Artwork.GenerateNFO = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	lc, err := storage.NewLocalClient(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	scope := db.NormalizeStorageScope(storage.InstanceID(cfg, lc))

	var factoryCalls atomic.Int32
	svc.SetStorageFactory(func(c config.AppConfig) (storage.Client, error) {
		factoryCalls.Add(1)
		return storage.NewClientFromConfig(c)
	})

	item := &db.MediaItem{
		ItemKey:      db.CanonicalMediaItemKeyForScope(scope, "/SSIS-777", "jav:SSIS-777"),
		CategoryID:   "jav",
		Number:       "SSIS-777",
		Title:        "T",
		Actors:       []string{"OldName"},
		TargetDir:    "/SSIS-777",
		TargetDirID:  "/SSIS-777",
		StorageScope: scope,
		NFOXML:       `<movie><title>T</title><actor><name>OldName</name></actor></movie>`,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncFromLibrary(ctx); err != nil {
		t.Fatal(err)
	}
	actors, err := svc.ListActors(ctx, ListQuery{Query: "OldName"})
	if err != nil || len(actors) != 1 {
		t.Fatalf("expected 1 actor OldName, got %+v err=%v", actors, err)
	}

	// Renaming the actor triggers NFO write-back via the injected storageFactory!
	view, err := svc.UpsertActor(ctx, ActorInput{ID: actors[0].ID, Name: "NewName"})
	if err != nil {
		t.Fatalf("UpsertActor rename: %v", err)
	}
	if factoryCalls.Load() == 0 {
		t.Fatal("expected injected SetStorageFactory callback to be invoked during NFO sync")
	}
	if view.NFOSynced != 1 {
		t.Fatalf("expected NFOSynced=1, got %+v", view)
	}
}

func TestEmbySyncSkipsFetchWithoutPrimaryImageDownloadsRemoteAndForceOverwrites(t *testing.T) {
	remoteJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}
	overrideJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x02, 0xFF, 0xD9}

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/remote-avatar.jpg", "/repair-avatar.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(remoteJPEG)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	fake := newFakeEmbyClient()
	svc, database, dir := openTestService(t, fake)
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{AllowLoopback: true})
	ctx := context.Background()

	// 1. Actor without Primary image in Emby and no local avatar -> MUST NOT call FetchImageWithWidth (prevents Emby HTTP 500).
	noImgActor, err := svc.UpsertActor(ctx, ActorInput{Name: "NoPrimaryActor"})
	if err != nil {
		t.Fatal(err)
	}
	fake.personsByName["NoPrimaryActor"] = &emby.Person{
		ID:              "ep-noimg",
		Name:            "NoPrimaryActor",
		HasPrimaryImage: false,
	}
	fake.fetchImgErr["ep-noimg"] = errors.New("Emby 请求失败 (HTTP 500)")

	// 2. Actor with remote AvatarURL but no local avatar_cache, Emby has no Primary image -> downloads remote avatar and pushes to Emby.
	remoteActor, err := svc.UpsertActor(ctx, ActorInput{
		Name:      "RemoteURLActor",
		AvatarURL: imgSrv.URL + "/remote-avatar.jpg",
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.personsByName["RemoteURLActor"] = &emby.Person{
		ID:              "ep-remote",
		Name:            "RemoteURLActor",
		HasPrimaryImage: false,
	}
	fake.fetchImgErr["ep-remote"] = errors.New("Emby 请求失败 (HTTP 500)")

	// 3. Actor whose Emby Primary image is corrupted (HasPrimaryImage=true but FetchImageWithWidth returns HTTP 500),
	// while local has remote AvatarURL -> downloads remote avatar and overwrites/repairs Emby image without failing!
	repairActor, err := svc.UpsertActor(ctx, ActorInput{
		Name:      "CorruptedEmbyActor",
		AvatarURL: imgSrv.URL + "/repair-avatar.jpg",
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.personsByName["CorruptedEmbyActor"] = &emby.Person{
		ID:              "ep-repair",
		Name:            "CorruptedEmbyActor",
		HasPrimaryImage: true,
	}
	fake.fetchImgErr["ep-repair"] = errors.New("Emby 请求失败 (HTTP 500)")

	// 4. Actor with local cached avatar while Emby already has Primary image -> only overwritten when OnlyMissing=false.
	overwriteActor, err := svc.UpsertActor(ctx, ActorInput{Name: "OverwriteActor"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.writeActorAvatar(overwriteActor.ID, overrideJPEG); err != nil {
		t.Fatal(err)
	}
	owDB, _ := database.GetActor(ctx, overwriteActor.ID)
	owDB.AvatarCache = svc.actorAvatarRelPath(overwriteActor.ID)
	if err := database.UpsertActor(ctx, owDB); err != nil {
		t.Fatal(err)
	}
	fake.personsByName["OverwriteActor"] = &emby.Person{
		ID:              "ep-overwrite",
		Name:            "OverwriteActor",
		HasPrimaryImage: true,
	}

	// Run 1: OnlyMissing=true, PushToEmby=true
	if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{
		OnlyMissing: true,
		PushToEmby:  true,
	}); err != nil {
		t.Fatalf("StartEmbyBackfill OnlyMissing=true: %v", err)
	}
	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatal(err)
	}
	st1 := svc.GetEmbySyncStatus()
	if st1.Synced != 4 || st1.Failed != 0 {
		t.Fatalf("expected all 4 synced with 0 failures, got %+v", st1)
	}
	if fake.fetchImageCalls["ep-noimg"] != 0 || fake.fetchImageCalls["ep-remote"] != 0 {
		t.Fatalf("FetchImageWithWidth MUST NOT be called when HasPrimaryImage=false, got calls=%+v", fake.fetchImageCalls)
	}
	if !slices.Equal(fake.uploadedImages["ep-remote"], remoteJPEG) {
		t.Fatalf("expected remote avatar downloaded and pushed for ep-remote, got %v", fake.uploadedImages["ep-remote"])
	}
	if _, err := os.Stat(filepath.Join(dir, "actors", fmt.Sprintf("%d.jpg", remoteActor.ID))); err != nil {
		t.Fatalf("expected downloaded local avatar cache for RemoteURLActor: %v", err)
	}
	if !slices.Equal(fake.uploadedImages["ep-repair"], remoteJPEG) {
		t.Fatalf("expected corrupted Emby image repaired via push for ep-repair, got %v", fake.uploadedImages["ep-repair"])
	}
	if _, uploaded := fake.uploadedImages["ep-overwrite"]; uploaded {
		t.Fatalf("OnlyMissing=true must NOT overwrite existing Emby Primary image")
	}
	gotNoImg, _ := svc.GetActor(ctx, noImgActor.ID)
	gotRepair, _ := svc.GetActor(ctx, repairActor.ID)
	if gotNoImg.EmbySyncStatus != "synced" || gotRepair.EmbySyncStatus != "synced" {
		t.Fatalf("unexpected sync statuses: noImg=%q repair=%q", gotNoImg.EmbySyncStatus, gotRepair.EmbySyncStatus)
	}

	// Run 2: OnlyMissing=false, PushToEmby=true -> MUST force-overwrite existing Emby Primary image!
	if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{
		OnlyMissing: false,
		PushToEmby:  true,
		ActorNames:  []string{"OverwriteActor"},
	}); err != nil {
		t.Fatalf("StartEmbyBackfill OnlyMissing=false: %v", err)
	}
	if err := svc.WaitEmbyBackfill(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.uploadedImages["ep-overwrite"], overrideJPEG) {
		t.Fatalf("OnlyMissing=false must force-overwrite Emby Primary image, got %v", fake.uploadedImages["ep-overwrite"])
	}
}

func TestEmbyBackfillStalePersonID500FallbackAndSelfHeal(t *testing.T) {
	const apiKey = "emby-500-fallback-key"
	localJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}

	newRealEmbyService := func(t *testing.T, handler http.HandlerFunc) (*Service, *db.DB) {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)

		dir := t.TempDir()
		database, err := db.Open(dir)
		if err != nil {
			t.Fatalf("db.Open: %v", err)
		}
		t.Cleanup(func() { _ = database.Close() })

		client := emby.NewClient(emby.Options{
			Enabled: true,
			BaseURL: srv.URL,
			APIKey:  apiKey,
		})
		svc := New(
			database,
			func(context.Context) (config.AppConfig, error) { return config.AppConfig{}, nil },
			func(config.AppConfig) EmbyClient { return client },
			dir,
		)
		return svc, database
	}

	t.Run("stale EmbyPersonID 500 + FindPersonByName not found clears ID and marks not_found", func(t *testing.T) {
		ctx := context.Background()
		svc, database := newRealEmbyService(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/Users":
				_, _ = w.Write([]byte(`[{"Id":"u-1","Name":"admin"}]`))
			case "/Users/u-1/Items/stale-kaede", "/Items/stale-kaede":
				w.WriteHeader(http.StatusInternalServerError)
			case "/Items":
				if r.URL.Query().Get("Ids") == "stale-kaede" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				// Fallback SearchTerm query returns empty list (orphaned 0-movie actor removed from Emby).
				_, _ = w.Write([]byte(`{"TotalRecordCount":0,"Items":[]}`))
			case "/Persons/松島かえで":
				w.WriteHeader(http.StatusInternalServerError)
			case "/Persons":
				_, _ = w.Write([]byte(`{"TotalRecordCount":0,"Items":[]}`))
			default:
				http.NotFound(w, r)
			}
		})

		created, err := svc.UpsertActor(ctx, ActorInput{Name: "松島かえで"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.writeActorAvatar(created.ID, localJPEG); err != nil {
			t.Fatal(err)
		}
		adb, _ := database.GetActor(ctx, created.ID)
		adb.AvatarCache = svc.actorAvatarRelPath(created.ID)
		adb.EmbyPersonID = "stale-kaede"
		adb.EmbySyncStatus = "synced"
		if err := database.UpsertActor(ctx, adb); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{PushToEmby: true}); err != nil {
			t.Fatalf("StartEmbyBackfill: %v", err)
		}
		if err := svc.WaitEmbyBackfill(ctx); err != nil {
			t.Fatal(err)
		}
		st := svc.GetEmbySyncStatus()
		if st.NotFound != 1 || st.Failed != 0 || st.Synced != 0 {
			t.Fatalf("expected NotFound=1 Failed=0 Synced=0, got %+v", st)
		}
		got, err := svc.GetActor(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.EmbySyncStatus != "not_found" || got.EmbyPersonID != "" {
			t.Fatalf("expected emby_sync_status=not_found and empty emby_person_id, got status=%q id=%q",
				got.EmbySyncStatus, got.EmbyPersonID)
		}
	})

	t.Run("stale EmbyPersonID 500 + FindPersonByName returns new ID self-heals and uploads avatar", func(t *testing.T) {
		ctx := context.Background()
		var uploadedToNewID atomic.Bool

		svc, database := newRealEmbyService(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch {
			case r.URL.Path == "/Users":
				_, _ = w.Write([]byte(`[{"Id":"u-1","Name":"admin"}]`))
			case r.URL.Path == "/Users/u-1/Items/old-pid-500" || r.URL.Path == "/Items/old-pid-500":
				w.WriteHeader(http.StatusInternalServerError)
			case r.URL.Path == "/Items" && r.URL.Query().Get("Ids") == "old-pid-500":
				w.WriteHeader(http.StatusInternalServerError)
			case r.URL.Path == "/Persons/松島かえで":
				w.WriteHeader(http.StatusInternalServerError)
			case r.URL.Path == "/Persons" && r.URL.Query().Get("SearchTerm") == "松島かえで":
				_, _ = w.Write([]byte(`{"TotalRecordCount":1,"Items":[{"Id":"new-pid-200","Name":"松島かえで"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/Items/new-pid-200/Images/Primary":
				uploadedToNewID.Store(true)
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		})

		created, err := svc.UpsertActor(ctx, ActorInput{Name: "松島かえで"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.writeActorAvatar(created.ID, localJPEG); err != nil {
			t.Fatal(err)
		}
		adb, _ := database.GetActor(ctx, created.ID)
		adb.AvatarCache = svc.actorAvatarRelPath(created.ID)
		adb.EmbyPersonID = "old-pid-500"
		adb.EmbySyncStatus = "failed"
		if err := database.UpsertActor(ctx, adb); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{PushToEmby: true}); err != nil {
			t.Fatalf("StartEmbyBackfill: %v", err)
		}
		if err := svc.WaitEmbyBackfill(ctx); err != nil {
			t.Fatal(err)
		}
		st := svc.GetEmbySyncStatus()
		if st.Synced != 1 || st.Failed != 0 || st.NotFound != 0 {
			t.Fatalf("expected Synced=1 Failed=0 NotFound=0, got %+v", st)
		}
		if !uploadedToNewID.Load() {
			t.Fatal("expected local avatar to be uploaded to healed EmbyPersonID new-pid-200")
		}
		got, err := svc.GetActor(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.EmbyPersonID != "new-pid-200" || got.EmbySyncStatus != "synced" {
			t.Fatalf("expected healed EmbyPersonID=new-pid-200 synced, got id=%q status=%q",
				got.EmbyPersonID, got.EmbySyncStatus)
		}
	})

	t.Run("all Emby endpoints 500 still reports Failed=1", func(t *testing.T) {
		ctx := context.Background()
		svc, database := newRealEmbyService(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		})

		created, err := svc.UpsertActor(ctx, ActorInput{Name: "松島かえで"})
		if err != nil {
			t.Fatal(err)
		}
		adb, _ := database.GetActor(ctx, created.ID)
		adb.EmbyPersonID = "down-pid"
		if err := database.UpsertActor(ctx, adb); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.StartEmbyBackfill(ctx, EmbyBackfillOptions{PushToEmby: true}); err != nil {
			t.Fatalf("StartEmbyBackfill: %v", err)
		}
		if err := svc.WaitEmbyBackfill(ctx); err != nil {
			t.Fatal(err)
		}
		st := svc.GetEmbySyncStatus()
		if st.Failed != 1 || st.Synced != 0 || st.NotFound != 0 || len(st.Errors) != 1 {
			t.Fatalf("expected Failed=1 with 1 error when Emby is completely 500, got %+v", st)
		}
	})
}
