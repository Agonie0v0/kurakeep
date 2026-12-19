package actor

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type stopRunCloudMockClient struct {
	listCalls    atomic.Int32
	replaceCalls atomic.Int32
	listErr      error
	replaceErr   error
}

func (m *stopRunCloudMockClient) BackendName() string                       { return config.Backend115 }
func (m *stopRunCloudMockClient) StorageInstanceID() string                 { return "115:1001" }
func (m *stopRunCloudMockClient) TestConnection(context.Context) error      { return nil }
func (m *stopRunCloudMockClient) ResolveDir(_ context.Context, ref string) (string, error) { return ref, nil }
func (m *stopRunCloudMockClient) ListDir(context.Context, string) ([]storage.Entry, error) {
	m.listCalls.Add(1)
	if m.listErr != nil {
		return nil, m.listErr
	}
	return nil, nil
}
func (m *stopRunCloudMockClient) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) {
	return "", nil
}
func (m *stopRunCloudMockClient) Rename(context.Context, string, string, *storage.Pacer) error { return nil }
func (m *stopRunCloudMockClient) Move(context.Context, string, string, *storage.Pacer) error   { return nil }
func (m *stopRunCloudMockClient) Delete(context.Context, []string, *storage.Pacer, string) error {
	return nil
}
func (m *stopRunCloudMockClient) UploadFile(context.Context, string, string, []byte, *storage.Pacer) (string, error) {
	return "", m.replaceErr
}
func (m *stopRunCloudMockClient) ReplaceFile(context.Context, string, string, []byte, storage.OverwritePolicy, *storage.Pacer) (storage.ReplaceResult, error) {
	m.replaceCalls.Add(1)
	if m.replaceErr != nil {
		return storage.ReplaceResult{}, m.replaceErr
	}
	return storage.ReplaceResult{ID: "f-new", Action: storage.ReplaceActionReplaced}, nil
}
func (m *stopRunCloudMockClient) GetDownloadSource(context.Context, string, storage.DownloadOptions) (*storage.DownloadSource, error) {
	return nil, m.listErr
}
func (m *stopRunCloudMockClient) DownloadBytes(context.Context, string, int64, storage.DownloadOptions) ([]byte, error) {
	return nil, m.listErr
}

func TestR2ActorNFOSyncBreaksImmediatelyOnStopRunError(t *testing.T) {
	ctx := context.Background()

	runScenario := func(t *testing.T, failOnRead bool) {
		t.Helper()
		dataDir := t.TempDir()
		database, err := db.Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = database.Close() })

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1001_A1_1; CID=c1; SEID=s1"
		cfg.Cover.Mode = config.ArtworkModeCloud
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Artwork.GenerateNFO = true
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		mockClient := &stopRunCloudMockClient{}
		if failOnRead {
			mockClient.listErr = &storage.StopRunError{Message: "115 风控冷却中"}
		} else {
			mockClient.replaceErr = &storage.StopRunError{Message: "115 已暂停请求至 2026-12-20T01:00:00Z"}
		}

		svc := New(
			database,
			database.LoadConfig,
			func(config.AppConfig) EmbyClient { return newFakeEmbyClient() },
			dataDir,
		)
		svc.SetStorageFactory(func(config.AppConfig) (storage.Client, error) {
			return mockClient, nil
		})

		scope := db.NormalizeStorageScope(storage.InstanceID(cfg, mockClient))
		root := &db.LibraryRoot{
			Name:         "115Lib",
			CategoryID:   "jav",
			Backend:      config.Backend115,
			RootKind:     "library",
			RootPath:     "100",
			StorageScope: scope,
		}
		if err := database.UpsertLibraryRoot(ctx, root); err != nil {
			t.Fatal(err)
		}

		srcActor, err := svc.UpsertActor(ctx, ActorInput{Name: "OldName"})
		if err != nil {
			t.Fatal(err)
		}
		targetActor, err := svc.UpsertActor(ctx, ActorInput{Name: "NewName"})
		if err != nil {
			t.Fatal(err)
		}

		// Create 3 movies linked to srcActor.
		var itemIDs []int64
		for i := 1; i <= 3; i++ {
			nfoXML := ""
			if !failOnRead {
				nfoXML = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><movie><title>Movie %d</title><actor><name>OldName</name></actor></movie>`, i)
			}
			it := &db.MediaItem{
				RootID:       root.ID,
				ItemKey:      fmt.Sprintf("k-stop-%d", i),
				CategoryID:   "jav",
				Number:       fmt.Sprintf("SSIS-90%d", i),
				Title:        fmt.Sprintf("Movie %d", i),
				Actors:       []string{"OldName"},
				TargetDir:    fmt.Sprintf("/100/SSIS-90%d", i),
				TargetDirID:  fmt.Sprintf("20%d", i),
				NFOXML:       nfoXML,
				StorageScope: scope,
			}
			if err := database.UpsertMediaItem(ctx, it); err != nil {
				t.Fatal(err)
			}
			if err := database.SetMediaActors(ctx, it.ID, []db.MediaActorLink{{ActorID: srcActor.ID}}); err != nil {
				t.Fatal(err)
			}
			itemIDs = append(itemIDs, it.ID)
		}

		res, err := svc.MergeActors(ctx, targetActor.ID, []int64{srcActor.ID})
		if err != nil {
			t.Fatalf("MergeActors err = %v", err)
		}
		if res.NFOSynced != 0 || len(res.NFOWarnings) == 0 {
			t.Fatalf("expected NFOSynced=0 with warning on StopRunError, got synced=%d warns=%v", res.NFOSynced, res.NFOWarnings)
		}

		if failOnRead {
			if mockClient.listCalls.Load() != 1 || mockClient.replaceCalls.Load() != 0 {
				t.Fatalf("StopRunError on read must break immediately: listCalls=%d replaceCalls=%d, want 1 and 0",
					mockClient.listCalls.Load(), mockClient.replaceCalls.Load())
			}
		} else {
			if mockClient.replaceCalls.Load() != 1 {
				t.Fatalf("StopRunError on write must break immediately after item 1: replaceCalls=%d, want 1",
					mockClient.replaceCalls.Load())
			}
		}

		// Item 1's NFO asset must be marked failed.
		assets, _ := database.ListMediaAssets(ctx, itemIDs[0])
		foundFailed := false
		for _, a := range assets {
			if a.Kind == "nfo" && a.Status == "failed" {
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected first item's NFO asset marked failed, got %+v", assets)
		}
	}

	t.Run("stop_on_deliver_artifact", func(t *testing.T) { runScenario(t, false) })
	t.Run("stop_on_load_existing_nfo", func(t *testing.T) { runScenario(t, true) })
}
