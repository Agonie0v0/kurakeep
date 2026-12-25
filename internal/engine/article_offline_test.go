package engine

import (
	"context"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type snapshotStorage struct {
	*mockOfflineUploadStorage
	path string
}

func (s *snapshotStorage) ListOfflineSnapshot(_ context.Context, path string, _ []string) (storage.OfflineListResult, error) {
	s.path = path
	return storage.OfflineListResult{
		SnapshotPartial: true,
		Tasks: []storage.OfflineTask{
			{FileID: "done", StatusText: storage.OfflineStatusDone},
			{FileID: "busy", StatusText: storage.OfflineStatusDone},
			{FileID: "busy", StatusText: storage.OfflineStatusRunning},
		},
	}, nil
}

func TestArticleSnapshotOnlyForArticleBatch(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Article.Inbox = "42"
	client := &snapshotStorage{mockOfflineUploadStorage: newMockOfflineUploadStorage(config.Backend115)}
	if _, err := loadOfflineTaskSnapshotForBatch(t.Context(), client, cfg, false); err != nil || client.path != "" || client.listOfflineCount() != 1 {
		t.Fatalf("ordinary batch used wrong list: path=%q count=%d err=%v", client.path, client.listOfflineCount(), err)
	}
	snap, err := loadOfflineTaskSnapshot(t.Context(), client, cfg)
	if err != nil || client.path != cfg.Article.Inbox || client.listOfflineCount() != 1 {
		t.Fatalf("snapshot path=%q count=%d err=%v", client.path, client.listOfflineCount(), err)
	}
	for _, tc := range []struct {
		id            string
		article, skip bool
	}{
		{"done", true, false},
		{"busy", true, true},
		{"missing", true, true},
		{"missing", false, false},
	} {
		item := inboxWorkItem{entry: storage.Entry{ID: tc.id}}
		if tc.article {
			item.article = &articleSource{}
		}
		if reason := snap.skipReason(config.Backend115, item); (reason != "") != tc.skip {
			t.Errorf("case %+v: unexpected skip reason %q", tc, reason)
		}
	}
}

func TestOfflineTaskMatchesScopedCD2RootSavePath(t *testing.T) {
	task := storage.OfflineTask{
		Name:     "SSIS-001.mp4",
		SavePath: "/",
	}
	item := inboxWorkItem{
		inboxRef: "/下载",
		inboxID:  "/下载",
		entry: storage.Entry{
			ID:   "/下载/SSIS-001.mp4",
			Name: "SSIS-001.mp4",
		},
	}
	if !offlineTaskMatchesWorkItem(config.BackendCD2, task, item) {
		t.Fatal("expected scoped CD2 root SavePath='/' to match /下载/SSIS-001.mp4")
	}

	other := inboxWorkItem{
		inboxRef: "/下载",
		inboxID:  "/下载",
		entry: storage.Entry{
			ID:   "/下载/OTHER.mp4",
			Name: "OTHER.mp4",
		},
	}
	if offlineTaskMatchesWorkItem(config.BackendCD2, task, other) {
		t.Fatal("expected different entry name not to match scoped CD2 root SavePath='/'")
	}
}
