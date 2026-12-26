package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/actor"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/go-chi/chi/v5"
)

func invokeDirectHandler(t *testing.T, handler http.HandlerFunc, method, target string, body any, urlParams map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if len(urlParams) > 0 {
		rctx := chi.NewRouteContext()
		for k, v := range urlParams {
			rctx.URLParams.Add(k, v)
		}
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestBatchD_MediaFoldersAndFolderFilter(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// Empty state should return empty slice (not null).
	rec := invokeDirectHandler(t, env.srv.handleListMediaFolders, http.MethodGet, "/api/media/folders", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty folders status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"items":null`) {
		t.Fatalf("expected non-null empty items array, got %s", rec.Body.String())
	}

	// Seed media items across folders, categories, and roots (including trailing slash variation and empty target_dir).
	seed := []*db.MediaItem{
		{
			ItemKey:    "d:item1",
			RootID:     1,
			CategoryID: "cn",
			Title:      "丝足作品1",
			TargetDir:  "/115open/kurakeep/media/国产/丝足玩家",
		},
		{
			ItemKey:    "d:item2",
			RootID:     1,
			CategoryID: "cn",
			Title:      "丝足作品2",
			TargetDir:  "/115open/kurakeep/media/国产/丝足玩家/",
		},
		{
			ItemKey:    "d:item3",
			RootID:     1,
			CategoryID: "cn",
			Title:      "阿尔法作品",
			TargetDir:  "/115open/kurakeep/media/国产/阿尔法",
		},
		{
			ItemKey:    "d:item4",
			RootID:     2,
			CategoryID: "jav",
			Number:     "SSIS-001",
			Title:      "JAV 作品",
			TargetDir:  "/115open/kurakeep/media/日区/SSIS-001",
		},
		{
			ItemKey:    "d:item5",
			RootID:     2,
			CategoryID: "jav",
			Number:     "SSIS-002",
			Title:      "无目录项",
			TargetDir:  "   ",
		},
	}
	for _, it := range seed {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert media item %s: %v", it.ItemKey, err)
		}
	}

	// 1. DB ListMediaFolders: count DESC, name ASC, normalized path & trailing segment name.
	folders, err := env.db.ListMediaFolders(ctx, "", 0)
	if err != nil {
		t.Fatalf("ListMediaFolders: %v", err)
	}
	if len(folders) != 3 {
		t.Fatalf("expected 3 folders, got %+v", folders)
	}
	if folders[0].Path != "/115open/kurakeep/media/国产/丝足玩家" || folders[0].Name != "丝足玩家" || folders[0].Count != 2 || folders[0].CategoryID != "cn" {
		t.Fatalf("unexpected top folder: %+v", folders[0])
	}
	if folders[1].Name != "SSIS-001" || folders[1].Count != 1 {
		t.Fatalf("unexpected second folder: %+v", folders[1])
	}
	if folders[2].Name != "阿尔法" || folders[2].Count != 1 {
		t.Fatalf("unexpected third folder: %+v", folders[2])
	}

	// 2. Filter folders by category_id and root_id via handler.
	rec = invokeDirectHandler(t, env.srv.handleListMediaFolders, http.MethodGet, "/api/media/folders?category_id=cn&root_id=1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered folders status=%d body=%s", rec.Code, rec.Body.String())
	}
	var folderResp struct {
		Items []db.MediaFolderSummary `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &folderResp); err != nil {
		t.Fatalf("decode folderResp: %v", err)
	}
	if len(folderResp.Items) != 2 || folderResp.Items[0].Name != "丝足玩家" || folderResp.Items[0].Count != 2 {
		t.Fatalf("unexpected filtered folders: %+v", folderResp.Items)
	}

	// Invalid root_id returns 400.
	recBad := invokeDirectHandler(t, env.srv.handleListMediaFolders, http.MethodGet, "/api/media/folders?root_id=-5", nil, nil)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative root_id, got %d", recBad.Code)
	}

	// 3. GET /api/media/items?folder=... matches both with and without trailing slash.
	q := url.Values{}
	q.Set("folder", "/115open/kurakeep/media/国产/丝足玩家/")
	resp, raw := env.doJSON(t, http.MethodGet, "/api/media/items?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/media/items?folder status=%d body=%s", resp.StatusCode, raw)
	}
	bodyMap := decodeMap(t, raw)
	if got := int(bodyMap["total"].(float64)); got != 2 {
		t.Fatalf("expected total=2 for folder filter, got %d body=%s", got, raw)
	}
}

func TestBatchF_DeadlinksScanScopes(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// Seed cloud mock storage with 2 valid dirs and 1 missing dir.
	dir1 := env.ms.ensurePath("/Library/JAV/SSIS-001")
	f1 := env.ms.addFile(dir1, "SSIS-001.mp4", 1024, 0)
	dir2 := env.ms.ensurePath("/Library/JAV/SSIS-002")
	f2 := env.ms.addFile(dir2, "SSIS-002.mp4", 1024, 0)

	now := time.Now().Unix()
	h1 := &db.HistoryItem{
		Ts:            now - 300,
		Action:        "ingested",
		MediaType:     "jav",
		OriginalName:  "SSIS-001.mp4",
		JavNumber:     "SSIS-001",
		TargetDir:     "/Library/JAV/SSIS-001",
		TargetDirID:   dir1,
		PrimaryFileID: f1,
		KeptFiles:     []string{"SSIS-001.mp4"},
	}
	h2 := &db.HistoryItem{
		Ts:            now - 200,
		Action:        "ingested",
		MediaType:     "jav",
		OriginalName:  "SSIS-002.mp4",
		JavNumber:     "SSIS-002",
		TargetDir:     "/Library/JAV/SSIS-002",
		TargetDirID:   dir2,
		PrimaryFileID: f2,
		KeptFiles:     []string{"SSIS-002.mp4"},
	}
	h3 := &db.HistoryItem{
		Ts:            now - 100,
		Action:        "ingested",
		MediaType:     "jav",
		OriginalName:  "SSIS-003.mp4",
		JavNumber:     "SSIS-003",
		TargetDir:     "/Library/JAV/SSIS-003",
		TargetDirID:   "/Library/JAV/SSIS-003-MISSING",
		PrimaryFileID: "missing-file-id",
		KeptFiles:     []string{"SSIS-003.mp4"},
	}
	hDry := &db.HistoryItem{
		Ts:           now - 50,
		DryRun:       true,
		Action:       "ingested",
		MediaType:    "jav",
		OriginalName: "DRY-001.mp4",
		TargetDir:    "/Library/JAV/DRY-001",
	}
	for _, h := range []*db.HistoryItem{h1, h2, h3, hDry} {
		if err := env.db.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory %s: %v", h.OriginalName, err)
		}
	}
	// Mark h1 as already checked.
	if err := env.db.UpdateHistoryLinkCheck(ctx, h1.ID, now-10, "ok"); err != nil {
		t.Fatalf("UpdateHistoryLinkCheck h1: %v", err)
	}

	// 1. DB ListHistoryForLinkCheckByScope tests.
	uncheckedAll, err := env.db.ListHistoryForLinkCheckByScope(ctx, "unchecked", 0)
	if err != nil {
		t.Fatalf("ListHistoryForLinkCheckByScope unchecked: %v", err)
	}
	if len(uncheckedAll) != 2 || uncheckedAll[0].ID != h2.ID || uncheckedAll[1].ID != h3.ID {
		t.Fatalf("expected [h2, h3] for unchecked scope, got %+v", uncheckedAll)
	}
	uncheckedOne, err := env.db.ListHistoryForLinkCheckByScope(ctx, "unchecked", 1)
	if err != nil || len(uncheckedOne) != 1 || uncheckedOne[0].ID != h2.ID {
		t.Fatalf("expected [h2] for unchecked limit=1, got len=%d err=%v", len(uncheckedOne), err)
	}
	allRows, err := env.db.ListHistoryForLinkCheckByScope(ctx, "all", 0)
	if err != nil || len(allRows) != 3 {
		t.Fatalf("expected 3 rows for all scope, got %d err=%v", len(allRows), err)
	}
	batchRows, err := env.db.ListHistoryForLinkCheckByScope(ctx, "batch", 2)
	if err != nil || len(batchRows) != 2 {
		t.Fatalf("expected 2 rows for batch scope limit=2, got %d err=%v", len(batchRows), err)
	}

	// 2. POST /api/deadlinks/scan with scope="unchecked" checks only h2 and h3.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/deadlinks/scan", map[string]any{
		"scope": "unchecked",
		"limit": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan unchecked status=%d body=%s", resp.StatusCode, raw)
	}
	var scanRes engine.DeadlinksScanResult
	if err := json.Unmarshal(raw, &scanRes); err != nil {
		t.Fatalf("decode scanRes: %v", err)
	}
	if !scanRes.OK || scanRes.Checked != 2 || scanRes.Missing != 1 {
		t.Fatalf("expected checked=2 missing=1, got %+v", scanRes)
	}

	// 3. Second scan with scope="unchecked" finds 0 items and returns the exact Chinese hint.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/deadlinks/scan", map[string]any{
		"scope": "unchecked",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second scan unchecked status=%d body=%s", resp.StatusCode, raw)
	}
	var emptyRes engine.DeadlinksScanResult
	if err := json.Unmarshal(raw, &emptyRes); err != nil {
		t.Fatalf("decode emptyRes: %v", err)
	}
	const wantEmptyMsg = "全部入库记录均已巡检过，暂无未检查条目"
	if emptyRes.Checked != 0 || emptyRes.Message != wantEmptyMsg {
		t.Fatalf("expected checked=0 message=%q, got %+v", wantEmptyMsg, emptyRes)
	}

	// 4. POST /api/deadlinks/scan with scope="all" checks all 3 ingested records.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/deadlinks/scan", map[string]any{
		"scope": "all",
		"limit": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan all status=%d body=%s", resp.StatusCode, raw)
	}
	var allRes engine.DeadlinksScanResult
	if err := json.Unmarshal(raw, &allRes); err != nil {
		t.Fatalf("decode allRes: %v", err)
	}
	if !allRes.OK || allRes.Checked != 3 || allRes.Missing != 1 {
		t.Fatalf("expected checked=3 missing=1 for scope=all, got %+v", allRes)
	}

	// 5. POST /api/deadlinks/scan/start with scope="all" runs asynchronously and checks all 3.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/deadlinks/scan/start", map[string]any{
		"scope": "all",
		"limit": 0,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("scan start status=%d body=%s", resp.StatusCode, raw)
	}
	snap := waitBgTaskDone(t, env, engine.BgKindDeadlinks)
	if snap.Status != engine.BgTaskDone || snap.Done != 3 || snap.Failed != 1 {
		t.Fatalf("unexpected async deadlinks snap: %+v", snap)
	}
	if gotScope, _ := snap.Meta["scope"].(string); gotScope != "all" {
		t.Fatalf("expected meta.scope=all, got %+v", snap.Meta)
	}
}

func TestBatchG_SyncSingleActorWithEmby(t *testing.T) {
	var (
		metaUploads  atomic.Int32
		imageUploads atomic.Int32
		failServer   atomic.Bool
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failServer.Load() {
			http.Error(w, "emby backend failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Persons/"):
			name := strings.TrimPrefix(r.URL.Path, "/Persons/")
			switch name {
			case "三上悠亚":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Id":          "p-yua",
					"Name":        "三上悠亚",
					"Overview":    "Old Emby Bio",
					"ProviderIds": map[string]string{},
					"ImageTags":   map[string]string{},
				})
			case "明日花绮罗":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Id":          "p-kirara",
					"Name":        "明日花绮罗",
					"Overview":    "Emby Kirara Bio",
					"ProviderIds": map[string]string{"Tmdb": "7788"},
					"ImageTags":   map[string]string{"Primary": "tag-k"},
				})
			default:
				http.NotFound(w, r)
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Items/p-"):
			pid := strings.TrimPrefix(r.URL.Path, "/Items/")
			if strings.HasSuffix(pid, "/Images/Primary") {
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write(makeTestJPEGBytes(t, 16, 16))
				return
			}
			switch pid {
			case "p-yua":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Id":          "p-yua",
					"Name":        "三上悠亚",
					"Overview":    "Old Emby Bio",
					"ProviderIds": map[string]string{},
					"ImageTags":   map[string]string{},
				})
			case "p-kirara":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Id":          "p-kirara",
					"Name":        "明日花绮罗",
					"Overview":    "Emby Kirara Bio",
					"ProviderIds": map[string]string{"Tmdb": "7788"},
					"ImageTags":   map[string]string{"Primary": "tag-k"},
				})
			default:
				http.NotFound(w, r)
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Images/Primary"):
			imageUploads.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/Items/"):
			metaUploads.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// Seed actors.
	aPush := &db.Actor{Name: "三上悠亚", Bio: "本地新简介"}
	if err := env.db.UpsertActor(ctx, aPush); err != nil {
		t.Fatalf("UpsertActor aPush: %v", err)
	}
	avatarAbs := env.srv.actors.ResolveAvatarPath(aPush.ID, fmt.Sprintf("actors/%d.jpg", aPush.ID))
	if err := os.MkdirAll(filepath.Dir(avatarAbs), 0o755); err != nil {
		t.Fatalf("mkdir actors: %v", err)
	}
	if err := os.WriteFile(avatarAbs, makeTestJPEGBytes(t, 20, 20), 0o644); err != nil {
		t.Fatalf("write avatar: %v", err)
	}
	aPush.AvatarCache = fmt.Sprintf("actors/%d.jpg", aPush.ID)
	if err := env.db.UpsertActor(ctx, aPush); err != nil {
		t.Fatalf("UpsertActor avatar_cache: %v", err)
	}

	aPull := &db.Actor{Name: "明日花绮罗"}
	if err := env.db.UpsertActor(ctx, aPull); err != nil {
		t.Fatalf("UpsertActor aPull: %v", err)
	}
	aMissing := &db.Actor{Name: "Emby不存在的演员"}
	if err := env.db.UpsertActor(ctx, aMissing); err != nil {
		t.Fatalf("UpsertActor aMissing: %v", err)
	}

	// 1. Validation errors before Emby is configured.
	if _, err := env.srv.actors.SyncSingleActorWithEmby(ctx, 0, true); !errors.Is(err, actor.ErrInvalidActorID) {
		t.Fatalf("expected ErrInvalidActorID, got %v", err)
	}
	if _, err := env.srv.actors.SyncSingleActorWithEmby(ctx, 999999, true); !errors.Is(err, actor.ErrActorNotFound) {
		t.Fatalf("expected ErrActorNotFound, got %v", err)
	}
	if _, err := env.srv.actors.SyncSingleActorWithEmby(ctx, aPush.ID, true); !errors.Is(err, actor.ErrEmbyNotConfigured) {
		t.Fatalf("expected ErrEmbyNotConfigured, got %v", err)
	}

	recNotFound := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, "/api/actors/999999/emby-sync", nil, map[string]string{"id": "999999"})
	if recNotFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown actor, got %d body=%s", recNotFound.Code, recNotFound.Body.String())
	}
	recNoEmby := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, fmt.Sprintf("/api/actors/%d/emby-sync", aPush.ID), nil, map[string]string{"id": fmt.Sprintf("%d", aPush.ID)})
	if recNoEmby.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when Emby is not configured, got %d body=%s", recNoEmby.Code, recNoEmby.Body.String())
	}

	// Enable Emby pointing to our test server.
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-test-key",
		},
	})

	// 2. Push local bio & avatar to Emby (default push_to_emby=true when body omitted).
	recPush := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, fmt.Sprintf("/api/actors/%d/emby-sync", aPush.ID), nil, map[string]string{"id": fmt.Sprintf("%d", aPush.ID)})
	if recPush.Code != http.StatusOK {
		t.Fatalf("push sync status=%d body=%s", recPush.Code, recPush.Body.String())
	}
	var pushRes actor.SingleActorEmbySyncResult
	if err := json.Unmarshal(recPush.Body.Bytes(), &pushRes); err != nil {
		t.Fatalf("decode pushRes: %v", err)
	}
	if !pushRes.OK || pushRes.Status != "synced" || !pushRes.Pushed {
		t.Fatalf("unexpected pushRes: %+v", pushRes)
	}
	if pushRes.Actor.EmbyPersonID != "p-yua" || pushRes.Actor.EmbySyncStatus != "synced" || pushRes.Actor.EmbySyncedAt == 0 {
		t.Fatalf("expected DB actor synced fields updated, got %+v", pushRes.Actor)
	}
	if metaUploads.Load() != 1 || imageUploads.Load() != 1 {
		t.Fatalf("expected 1 metadata upload and 1 image upload, got meta=%d img=%d", metaUploads.Load(), imageUploads.Load())
	}

	// 3. Pull-only mode (push_to_emby=false): pulls bio & avatar from Emby without uploading.
	recPull := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, fmt.Sprintf("/api/actors/%d/emby-sync", aPull.ID), map[string]any{"push_to_emby": false}, map[string]string{"id": fmt.Sprintf("%d", aPull.ID)})
	if recPull.Code != http.StatusOK {
		t.Fatalf("pull sync status=%d body=%s", recPull.Code, recPull.Body.String())
	}
	var pullRes actor.SingleActorEmbySyncResult
	if err := json.Unmarshal(recPull.Body.Bytes(), &pullRes); err != nil {
		t.Fatalf("decode pullRes: %v", err)
	}
	if !pullRes.OK || pullRes.Status != "synced" || pullRes.Pushed {
		t.Fatalf("unexpected pullRes: %+v", pullRes)
	}
	if pullRes.Actor.Bio != "Emby Kirara Bio" || pullRes.Actor.AvatarCache == "" || pullRes.Actor.EmbyPersonID != "p-kirara" {
		t.Fatalf("expected pulled bio & avatar cache, got %+v", pullRes.Actor)
	}
	if metaUploads.Load() != 1 || imageUploads.Load() != 1 {
		t.Fatalf("push_to_emby=false should not upload to Emby, got meta=%d img=%d", metaUploads.Load(), imageUploads.Load())
	}

	// 4. Not found in Emby returns HTTP 200 with status="not_found" and exact Chinese message, updating DB.
	recMiss := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, fmt.Sprintf("/api/actors/%d/emby-sync", aMissing.ID), nil, map[string]string{"id": fmt.Sprintf("%d", aMissing.ID)})
	if recMiss.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on Emby not_found, got %d body=%s", recMiss.Code, recMiss.Body.String())
	}
	var missRes actor.SingleActorEmbySyncResult
	if err := json.Unmarshal(recMiss.Body.Bytes(), &missRes); err != nil {
		t.Fatalf("decode missRes: %v", err)
	}
	const wantNotFoundMsg = "Emby 中未找到该演员（请确认 Emby 已扫入其参演影片且 NFO 包含该演员）"
	if missRes.OK || missRes.Status != "not_found" || missRes.Message != wantNotFoundMsg || missRes.Actor.EmbySyncStatus != "not_found" {
		t.Fatalf("unexpected missRes: %+v", missRes)
	}

	// 5. Emby communication failure marks actor failed and returns status="failed".
	failServer.Store(true)
	recFail := invokeDirectHandler(t, env.srv.handleSyncSingleActorEmby, http.MethodPost, fmt.Sprintf("/api/actors/%d/emby-sync", aPush.ID), nil, map[string]string{"id": fmt.Sprintf("%d", aPush.ID)})
	if recFail.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 with status=failed on Emby error, got %d body=%s", recFail.Code, recFail.Body.String())
	}
	var failRes actor.SingleActorEmbySyncResult
	if err := json.Unmarshal(recFail.Body.Bytes(), &failRes); err != nil {
		t.Fatalf("decode failRes: %v", err)
	}
	if failRes.OK || failRes.Status != "failed" || failRes.Actor.EmbySyncStatus != "failed" || strings.TrimSpace(failRes.Message) == "" {
		t.Fatalf("unexpected failRes: %+v", failRes)
	}
}
