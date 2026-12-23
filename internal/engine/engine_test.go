package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

func init() {
	// Keep engine unit tests offline by default when DefaultConfig enables
	// online subtitle backfill; subtitle tests pass WithSubtitleRegistry.
	defaultSubtitleRegistryBuilder = func(config.AppConfig) *subtitle.Registry {
		return subtitle.NewRegistry()
	}
}

// --- In-memory Mock Storage Client supporting both CD2 path-ID and 115 immutable-ID modes ---

type mockNode struct {
	id       string
	parentID string
	name     string
	isDir    bool
	size     int64
	mtime    int64
	pickCode string
}

type mockStorage struct {
	mu                sync.Mutex
	backend           string // "cd2" or "115"
	nodes             map[string]*mockNode
	blobs             map[string][]byte
	sources           map[string]*storage.DownloadSource
	seq               int
	connErr           error
	mkdirCalls        []string
	renameCalls       []string
	moveCalls         []string
	deleteCalls       [][]string
	strictMissingDirs bool
}

func newMockStorage(backend string) *mockStorage {
	m := &mockStorage{
		backend: backend,
		nodes:   make(map[string]*mockNode),
	}
	rootID := "/"
	if backend == config.Backend115 {
		rootID = "0"
	}
	m.nodes[rootID] = &mockNode{id: rootID, name: rootID, isDir: true}
	return m
}

func (m *mockStorage) rootID() string {
	if m.backend == config.Backend115 {
		return "0"
	}
	return "/"
}

func (m *mockStorage) addDir(parentID, name string, mtime int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.nodes {
		if n.parentID == parentID && n.name == name && n.isDir {
			return n.id
		}
	}
	m.seq++
	id := fmt.Sprintf("dir-%d", m.seq)
	if m.backend == config.BackendCD2 {
		id = joinCD2ChildPath(parentID, name)
	}
	m.nodes[id] = &mockNode{id: id, parentID: parentID, name: name, isDir: true, mtime: mtime}
	return id
}

func (m *mockStorage) addFile(parentID, name string, size, mtime int64) string {
	return m.addFileWithPickCode(parentID, name, size, mtime, "")
}

func (m *mockStorage) addFileWithPickCode(parentID, name string, size, mtime int64, pickCode string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	id := fmt.Sprintf("file-%d", m.seq)
	if m.backend == config.BackendCD2 {
		id = joinCD2ChildPath(parentID, name)
	}
	m.nodes[id] = &mockNode{id: id, parentID: parentID, name: name, isDir: false, size: size, mtime: mtime, pickCode: pickCode}
	return id
}

func (m *mockStorage) ensurePath(p string) string {
	cleaned := strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/")
	cur := m.rootID()
	if cleaned == "" {
		return cur
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" {
			continue
		}
		cur = m.addDir(cur, seg, 0)
	}
	return cur
}

func (m *mockStorage) listChildrenByPath(dirPath string) []mockNode {
	m.mu.Lock()
	defer m.mu.Unlock()
	dirID := dirPath
	if m.backend == config.Backend115 && strings.HasPrefix(dirPath, "/") {
		dirID = m.resolve115Locked(dirPath)
	}
	if dirID == "" {
		return nil
	}
	var out []mockNode
	for _, n := range m.nodes {
		if n.parentID == dirID {
			out = append(out, *n)
		}
	}
	slices.SortFunc(out, func(a, b mockNode) int {
		return strings.Compare(a.name, b.name)
	})
	return out
}

func (m *mockStorage) exists(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.nodes[id]
	return ok
}

func (m *mockStorage) resolve115Locked(ref string) string {
	if ref == "" || ref == "/" || ref == "0" {
		return "0"
	}
	if _, ok := m.nodes[ref]; ok {
		return ref
	}
	cur := "0"
	for _, seg := range strings.Split(strings.Trim(ref, "/"), "/") {
		if seg == "" {
			continue
		}
		found := ""
		for _, n := range m.nodes {
			if n.parentID == cur && n.isDir && n.name == seg {
				found = n.id
				break
			}
		}
		if found == "" {
			return ""
		}
		cur = found
	}
	return cur
}

func (m *mockStorage) BackendName() string { return m.backend }

func (m *mockStorage) TestConnection(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connErr
}

func (m *mockStorage) ResolveDir(ctx context.Context, ref string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", &storage.StopRunError{Message: "cancelled", Err: ctx.Err()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend == config.Backend115 {
		if id := m.resolve115Locked(ref); id != "" {
			return id, nil
		}
		return "", &storage.StopRunError{Message: "dir not found: " + ref}
	}
	if ref == "" {
		return "/", nil
	}
	if !strings.HasPrefix(ref, "/") {
		ref = "/" + ref
	}
	return path.Clean(ref), nil
}

func (m *mockStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, &storage.StopRunError{Message: "cancelled", Err: ctx.Err()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.strictMissingDirs {
		if dn, ok := m.nodes[dirID]; !ok || !dn.isDir {
			return nil, &storage.StopRunError{Message: "dir not found: " + dirID}
		}
	}
	var out []storage.Entry
	for _, n := range m.nodes {
		if n.parentID == dirID {
			out = append(out, storage.Entry{
				ID:       n.id,
				Name:     n.name,
				IsDir:    n.isDir,
				Size:     n.size,
				Mtime:    n.mtime,
				PickCode: n.pickCode,
			})
		}
	}
	slices.SortFunc(out, func(a, b storage.Entry) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

func (m *mockStorage) Mkdir(ctx context.Context, parentID, name string, pacer *storage.Pacer) (string, error) {
	if err := pacer.Act(ctx, "mkdir:"+name); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mkdirCalls = append(m.mkdirCalls, parentID+"/"+name)
	for _, n := range m.nodes {
		if n.parentID == parentID && n.isDir && n.name == name {
			return n.id, nil
		}
	}
	if pacer != nil && pacer.DryRun {
		if m.backend == config.BackendCD2 {
			return joinCD2ChildPath(parentID, name), nil
		}
		return "dry:" + parentID + "/" + name, nil
	}
	m.seq++
	id := fmt.Sprintf("dir-%d", m.seq)
	if m.backend == config.BackendCD2 {
		id = joinCD2ChildPath(parentID, name)
	}
	m.nodes[id] = &mockNode{id: id, parentID: parentID, name: name, isDir: true}
	return id, nil
}

func (m *mockStorage) Rename(ctx context.Context, id, newName string, pacer *storage.Pacer) error {
	if err := pacer.Act(ctx, "rename:"+newName); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.renameCalls = append(m.renameCalls, id+"->"+newName)
	if pacer != nil && pacer.DryRun {
		return nil
	}
	n, ok := m.nodes[id]
	if !ok {
		return &storage.StopRunError{Message: "rename missing id: " + id}
	}
	n.name = newName
	if m.backend == config.BackendCD2 {
		newID := joinCD2ChildPath(n.parentID, newName)
		oldIsDir := n.isDir
		delete(m.nodes, id)
		n.id = newID
		m.nodes[newID] = n
		if oldIsDir && id != "/" && id != newID {
			oldPrefix := id + "/"
			type childRemap struct {
				oldKey string
				node   *mockNode
			}
			var descendants []childRemap
			for k, child := range m.nodes {
				if strings.HasPrefix(k, oldPrefix) {
					descendants = append(descendants, childRemap{oldKey: k, node: child})
				}
			}
			for _, d := range descendants {
				delete(m.nodes, d.oldKey)
			}
			for _, d := range descendants {
				d.node.id = newID + strings.TrimPrefix(d.oldKey, id)
				if d.node.parentID == id {
					d.node.parentID = newID
				} else if strings.HasPrefix(d.node.parentID, oldPrefix) {
					d.node.parentID = newID + strings.TrimPrefix(d.node.parentID, id)
				}
				m.nodes[d.node.id] = d.node
			}
		}
	}
	return nil
}

func (m *mockStorage) Move(ctx context.Context, id, targetDirID string, pacer *storage.Pacer) error {
	if err := pacer.Act(ctx, "move:"+id); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.moveCalls = append(m.moveCalls, id+"->"+targetDirID)
	if pacer != nil && pacer.DryRun {
		return nil
	}
	n, ok := m.nodes[id]
	if !ok {
		return &storage.StopRunError{Message: "move missing id: " + id}
	}
	if targetNode, tOK := m.nodes[targetDirID]; !tOK || !targetNode.isDir {
		return &storage.StopRunError{Message: "move target dir not found: " + targetDirID}
	}
	n.parentID = targetDirID
	if m.backend == config.BackendCD2 {
		newID := joinCD2ChildPath(targetDirID, n.name)
		delete(m.nodes, id)
		n.id = newID
		m.nodes[newID] = n
	}
	return nil
}

func (m *mockStorage) Delete(ctx context.Context, ids []string, pacer *storage.Pacer, what string) error {
	if err := pacer.Act(ctx, "delete:"+what); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteCalls = append(m.deleteCalls, slices.Clone(ids))
	if pacer != nil && pacer.DryRun {
		return nil
	}
	var deleteRec func(targetID string)
	deleteRec = func(targetID string) {
		for cid, cn := range m.nodes {
			if cn.parentID == targetID {
				deleteRec(cid)
			}
		}
		delete(m.nodes, targetID)
	}
	for _, id := range ids {
		if _, ok := m.nodes[id]; !ok {
			return &storage.StopRunError{Message: "delete missing id: " + id}
		}
		deleteRec(id)
	}
	return nil
}

func (m *mockStorage) setBlob(fileID string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blobs == nil {
		m.blobs = make(map[string][]byte)
	}
	m.blobs[fileID] = slices.Clone(data)
}

func (m *mockStorage) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sources != nil {
		if src, ok := m.sources[fileID]; ok {
			return src, nil
		}
	}
	return nil, errors.New("no mock download source")
}

func (m *mockStorage) DownloadBytes(_ context.Context, fileID string, _ int64, _ storage.DownloadOptions) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blobs != nil {
		if b, ok := m.blobs[fileID]; ok {
			return slices.Clone(b), nil
		}
	}
	return nil, errors.New("no mock blob")
}

func (m *mockStorage) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *storage.Pacer) (string, error) {
	if err := pacer.Act(ctx, "upload:"+fileName); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return joinCD2ChildPath(parentDirID, fileName), nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := fmt.Sprintf("upload-%d", m.seq+1)
	m.seq++
	if m.backend == config.BackendCD2 {
		id = joinCD2ChildPath(parentDirID, fileName)
	}
	m.nodes[id] = &mockNode{id: id, parentID: parentDirID, name: fileName, isDir: false, size: int64(len(data))}
	if m.blobs == nil {
		m.blobs = make(map[string][]byte)
	}
	m.blobs[id] = slices.Clone(data)
	return id, nil
}

// --- Test Helpers ---

func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

type mockScraperProvider struct {
	name   string
	search func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error)
	movie  func(ctx context.Context, id string) (*metadata.Movie, error)
}

func (p *mockScraperProvider) Name() string { return p.name }
func (p *mockScraperProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if p.search == nil {
		return nil, nil
	}
	return p.search(ctx, q)
}
func (p *mockScraperProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if p.movie == nil {
		return nil, metadata.ErrNotFound
	}
	return p.movie(ctx, id)
}

func newMockTranslatorServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		translated := strings.ReplaceAll(req.Text, "日本語タイトル", "日语标题") + "-译"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": translated,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func disabledBuiltinProviderMap(enable ...string) map[string]scraper.ProviderSettings {
	out := make(map[string]scraper.ProviderSettings)
	for _, name := range providers.Names() {
		out[strings.ToUpper(name)] = scraper.ProviderSettings{Enabled: false}
	}
	for _, name := range enable {
		out[strings.ToUpper(name)] = scraper.ProviderSettings{Enabled: true}
	}
	return out
}

func newMockScraperFactory(t *testing.T, trHits, searchHits *atomic.Int32) (func(config.AppConfig) (*scraper.Engine, error), string) {
	t.Helper()
	trSrv := newMockTranslatorServer(t)
	factory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		sc := scraper.Config{
			ProviderPriority: []string{"FANZA", "HEYZO", "JAVDB"},
			MaxSources:       1,
			FastWinGrace:     50 * time.Millisecond,
			Providers:        disabledBuiltinProviderMap("FANZA", "HEYZO", "JAVDB"),
			Translator:       buildTranslatorFromConfig(cfg),
		}
		eng, err := scraper.New(sc)
		if err != nil {
			return nil, err
		}
		eng.Register(&mockScraperProvider{
			name: "FANZA",
			search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
				if searchHits != nil {
					searchHits.Add(1)
				}
				num := strings.ToUpper(strings.TrimSpace(firstNonEmpty(q.Identity.Canonical, q.Number)))
				switch num {
				case "SSIS-001":
					return []metadata.SearchCandidate{
						{ID: "ssis001", Number: "SSIS-001", Title: "日本語タイトル", Provider: "FANZA", Score: 9.8},
					}, nil
				case "ABP-123":
					return []metadata.SearchCandidate{
						{ID: "abp-fanza", Number: "ABP-123", Title: "ABP FANZA", Provider: "FANZA", Score: 9.0, Actors: []string{"桃乃木かな"}},
					}, nil
				default:
					return nil, nil
				}
			},
			movie: func(ctx context.Context, id string) (*metadata.Movie, error) {
				switch id {
				case "ssis001":
					return &metadata.Movie{
						ID:          "ssis001",
						Number:      "SSIS-001",
						Title:       "日本語タイトル",
						Provider:    "FANZA",
						Actors:      []string{"三上悠亚"},
						ReleaseDate: "2023-05-01T00:00:00Z",
					}, nil
				case "abp-fanza":
					return &metadata.Movie{
						ID:       "abp-fanza",
						Number:   "ABP-123",
						Title:    "FANZA原版标题",
						Provider: "FANZA",
						Actors:   []string{"桃乃木かな"},
					}, nil
				default:
					return nil, metadata.ErrNotFound
				}
			},
		})
		eng.Register(&mockScraperProvider{
			name: "HEYZO",
			search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
				if searchHits != nil {
					searchHits.Add(1)
				}
				num := strings.ToUpper(strings.TrimSpace(firstNonEmpty(q.Identity.Canonical, q.Number)))
				if num == "HEYZO-3120" {
					return []metadata.SearchCandidate{
						{ID: "hz3120", Number: "HEYZO-3120", Title: "無修正作品", Provider: "HEYZO", Score: 9.5},
					}, nil
				}
				return nil, nil
			},
			movie: func(ctx context.Context, id string) (*metadata.Movie, error) {
				if id == "hz3120" {
					return &metadata.Movie{
						ID:          "hz3120",
						Number:      "HEYZO-3120",
						Title:       "無修正作品",
						Provider:    "HEYZO",
						Actors:      []string{"无码女优"},
						ReleaseDate: "2022-08-01",
					}, nil
				}
				return nil, metadata.ErrNotFound
			},
		})
		eng.Register(&mockScraperProvider{
			name: "JAVDB",
			search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
				if searchHits != nil {
					searchHits.Add(1)
				}
				num := strings.ToUpper(strings.TrimSpace(firstNonEmpty(q.Identity.Canonical, q.Number)))
				if num == "ABP-123" {
					return []metadata.SearchCandidate{
						{ID: "abp-db", Number: "ABP-123", Title: "ABP JAVDB", Provider: "JAVDB", Score: 8.5, Actors: []string{"桃乃木香奈"}},
					}, nil
				}
				return nil, nil
			},
			movie: func(ctx context.Context, id string) (*metadata.Movie, error) {
				if id == "abp-db" {
					return &metadata.Movie{
						ID:       "abp-db",
						Number:   "ABP-123",
						Title:    "JAVDB切换标题",
						Provider: "JAVDB",
						Actors:   []string{"桃乃木香奈"},
					}, nil
				}
				return nil, metadata.ErrNotFound
			},
		})
		_ = trHits
		return eng, nil
	}
	return factory, trSrv.URL
}

func testNames(nodes []mockNode) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.name
	}
	slices.Sort(out)
	return out
}

// --- Tests ---

func TestMixedInboxRoutingJavAndCnWithMultiPartsAndSubtitles(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	settlingMtime := now.Add(-2 * time.Minute).Unix()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			scraperFactory, trURL := newMockScraperFactory(t, nil, nil)
			ms := newMockStorage(backend)

			mixedID := ms.ensurePath("/downloads/mixed")
			ms.ensurePath("/media/jav")
			ms.ensurePath("/media/cn")

			// 1. Settling resource (must remain untouched)
			settlingDir := ms.addDir(mixedID, "SSIS-001-settling", settlingMtime)
			ms.addFile(settlingDir, "SSIS-001.mp4", 200*1024*1024, settlingMtime)

			// 2. Classified CN entry with no qualifying video (< 50MB) in move mode -> delete & record deleted_no_video
			noVidDir := ms.addDir(mixedID, "广告宣传片-无正片", settledMtime)
			ms.addFile(noVidDir, "sample.mp4", 5*1024*1024, settledMtime)
			ms.addFile(noVidDir, "readme.txt", 128, settledMtime)

			// 3. Multi-part JAV + multi-lang subtitles + junk
			javDir := ms.addDir(mixedID, "hhd800.com@SSIS-001-C", settledMtime)
			ms.addFile(javDir, "SSIS-001-CD1.mp4", 500*1024*1024, settledMtime)
			ms.addFile(javDir, "SSIS-001-CD2.mp4", 480*1024*1024, settledMtime)
			ms.addFile(javDir, "SSIS-001-CD1.zh.srt", 4096, settledMtime)
			ms.addFile(javDir, "SSIS-001-CD2.cht.ass", 4096, settledMtime)
			ms.addFile(javDir, "ad.jpg", 2048, settledMtime)
			ms.addFile(javDir, "promo.txt", 256, settledMtime)

			// 4. HEYZO A/B/C 3-part disambiguation (-C becomes -CD3, NOT Chinese sub)
			heyzoDir := ms.addDir(mixedID, "HEYZO-3120", settledMtime)
			ms.addFile(heyzoDir, "HEYZO-3120-A.mp4", 300*1024*1024, settledMtime)
			ms.addFile(heyzoDir, "HEYZO-3120-B.mp4", 300*1024*1024, settledMtime)
			ms.addFile(heyzoDir, "HEYZO-3120-C.mp4", 300*1024*1024, settledMtime)

			// 5. CN resource with ad words + date + junk
			cnDir := ms.addDir(mixedID, "[91porn.com][最新地址] 2025-02-14 深圳约拍实录 1080p", settledMtime)
			ms.addFile(cnDir, "video_1080p.mp4", 400*1024*1024, settledMtime)
			ms.addFile(cnDir, "small_preview.mp4", 2*1024*1024, settledMtime)
			ms.addFile(cnDir, "最新地址.url", 100, settledMtime)

			cfg := config.DefaultConfig()
			cfg.Backend = backend
			cfg.Cd2Address = "127.0.0.1:19798"
			cfg.Cd2Token = "tok"
			cfg.Cookies115 = "UID=1_a_2;CID=c;SEID=s"
			cfg.MixedInbox = "/downloads/mixed"
			cfg.JavLibrary = "/media/jav"
			cfg.CnLibrary = "/media/cn"
			cfg.Scraper.Enabled = true
			cfg.Translator.Enabled = true
			cfg.Translator.Provider = "deeplx"
			cfg.Translator.BaseURL = trURL
			cfg.Translator.TargetLang = "zh-CN"
			cfg.Translator.TranslateTitle = true
			cfg.Engine.DryRun = false
			cfg.Engine.SettleMinutes = 10
			cfg.Engine.MinVideoMB = 50
			cfg.Engine.ProtectUnknownFiles = false
			if err := database.SaveConfig(context.Background(), cfg); err != nil {
				t.Fatalf("SaveConfig error = %v", err)
			}

			eng := New(
				database,
				NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			live := false
			rec, err := eng.RunOnce(context.Background(), &live, "manual")
			if err != nil {
				t.Fatalf("RunOnce error = %v", err)
			}
			if rec.Status != "completed" || rec.EntriesTotal != 5 {
				t.Fatalf("RunRecord mismatch: %+v", rec)
			}
			if rec.JavCount != 2 || rec.CnCount != 1 || rec.SkippedCount != 1 || rec.DeletedCount < 4 {
				t.Fatalf("RunRecord counts unexpected: %+v", rec)
			}

			// Settling directory must still exist untouched.
			if !ms.exists(settlingDir) {
				t.Fatalf("settlingDir %q should remain untouched", settlingDir)
			}
			// No-video and processed source dirs must be removed.
			if ms.exists(noVidDir) || ms.exists(javDir) || ms.exists(heyzoDir) || ms.exists(cnDir) {
				t.Fatalf("processed source directories should have been cleaned up")
			}

			// Check JAV SSIS-001 target folder & kept video/subtitle files.
			ssisGot := testNames(ms.listChildrenByPath("/media/jav/三上悠亚/SSIS-001 日语标题-译"))
			ssisWant := []string{
				"SSIS-001-C-CD1.mp4",
				"SSIS-001-C-CD1.zh.srt",
				"SSIS-001-C-CD2.cht.ass",
				"SSIS-001-C-CD2.mp4",
			}
			if !slices.Equal(ssisGot, ssisWant) {
				t.Fatalf("SSIS-001 target files = %v, want %v", ssisGot, ssisWant)
			}

			// Check HEYZO A/B/C disambiguation: no false -C suffix! Pure Kanji title skips redundant translation.
			heyzoGot := testNames(ms.listChildrenByPath("/media/jav/无码女优/HEYZO-3120 無修正作品"))
			heyzoWant := []string{"HEYZO-3120-CD1.mp4", "HEYZO-3120-CD2.mp4", "HEYZO-3120-CD3.mp4"}
			if !slices.Equal(heyzoGot, heyzoWant) {
				t.Fatalf("HEYZO target files = %v, want %v", heyzoGot, heyzoWant)
			}

			// Check CN target folder & renamed main file (date & resolution stripped, pure keywords preserved).
			cnGot := testNames(ms.listChildrenByPath("/media/cn/深圳约拍实录"))
			cnWant := []string{"深圳约拍实录.mp4"}
			if !slices.Equal(cnGot, cnWant) {
				t.Fatalf("CN target files = %v, want %v", cnGot, cnWant)
			}

			// Check history action names.
			histItems, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{PageSize: 20})
			if err != nil {
				t.Fatalf("QueryHistory error = %v", err)
			}
			actions := make(map[string]bool)
			for _, h := range histItems {
				actions[h.Action] = true
			}
			for _, wantAction := range []string{"ingested", "skipped_settling", "deleted_no_video"} {
				if !actions[wantAction] {
					t.Errorf("expected history action %q in %v", wantAction, actions)
				}
			}
		})
	}
}

func TestScrapeFailPoliciesAndReviewQueueProtection(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	// 1. Policy = review -> item goes to review_queue and source dir is NEVER deleted.
	t.Run("policy_review", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		javInbox := ms.ensurePath("/downloads/jav")
		ms.ensurePath("/media/jav")

		missDir := ms.addDir(javInbox, "MISS-404", settledMtime)
		missVid := ms.addFile(missDir, "MISS-404-C.mp4", 200*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/downloads/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Scraper.OnScrapeFail = config.OnScrapeFailReview
		cfg.Engine.DryRun = false
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce error = %v", err)
		}
		if rec.ReviewCount != 1 || rec.DeletedCount != 0 {
			t.Fatalf("unexpected RunRecord: %+v", rec)
		}
		if !ms.exists(missDir) || !ms.exists(missVid) {
			t.Fatalf("source files MUST NOT be deleted on review policy")
		}
		if len(ms.deleteCalls) != 0 {
			t.Fatalf("expected 0 delete calls, got %v", ms.deleteCalls)
		}

		items, err := database.ListReviewItems(context.Background(), "pending")
		if err != nil || len(items) != 1 {
			t.Fatalf("expected 1 pending review item, got %d (err=%v)", len(items), err)
		}
		if items[0].DetectedNumber != "MISS-404" || items[0].JavSuffix != "-C" {
			t.Fatalf("unexpected review item: %+v", items[0])
		}
	})

	// 2. Policy = fallback_number -> uses number template without scraped metadata.
	t.Run("policy_fallback_number", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		javInbox := ms.ensurePath("/downloads/jav")
		ms.ensurePath("/media/jav")

		missDir := ms.addDir(javInbox, "MISS-404", settledMtime)
		ms.addFile(missDir, "MISS-404-C.mp4", 200*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/downloads/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Scraper.OnScrapeFail = config.OnScrapeFailFallbackNumber
		cfg.Engine.DryRun = false
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce error = %v", err)
		}
		if rec.JavCount != 1 {
			t.Fatalf("expected JavCount=1, got %+v", rec)
		}
		got := testNames(ms.listChildrenByPath("/media/jav/未知女优/MISS-404"))
		if !slices.Equal(got, []string{"MISS-404-C.mp4"}) {
			t.Fatalf("fallback_number output = %v, want [MISS-404-C.mp4]", got)
		}
	})

	// 3. Policy = skip -> keeps source untouched and records skipped.
	t.Run("policy_skip", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		javInbox := ms.ensurePath("/downloads/jav")
		ms.ensurePath("/media/jav")

		missDir := ms.addDir(javInbox, "MISS-404", settledMtime)
		ms.addFile(missDir, "MISS-404.mp4", 200*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/downloads/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Scraper.OnScrapeFail = config.OnScrapeFailSkip
		cfg.Engine.DryRun = false
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce error = %v", err)
		}
		if rec.SkippedCount != 1 || !ms.exists(missDir) {
			t.Fatalf("expected skipped=1 and source preserved, got %+v", rec)
		}
	})
}

func TestWorkbenchScanRescrapeCandidateSwitchAndApprove(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	ms := newMockStorage(config.BackendCD2)

	mixedID := ms.ensurePath("/downloads/mixed")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")

	// Folder with wrong/unmatched code BAD-000 (will be manually corrected to ABP-123)
	badDir := ms.addDir(mixedID, "BAD-000-C", settledMtime)
	badVid := ms.addFile(badDir, "movie_part.mp4", 200*1024*1024, settledMtime)
	ms.addFile(badDir, "spam.url", 64, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/downloads/mixed"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Translator.TranslateTitle = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Read-only scan to workbench
	scanned, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil {
		t.Fatalf("ScanToWorkbench error = %v", err)
	}
	if scanned != 1 || len(pending) != 1 {
		t.Fatalf("expected 1 scanned pending item, got scanned=%d len=%d", scanned, len(pending))
	}
	if len(ms.moveCalls) != 0 || len(ms.deleteCalls) != 0 {
		t.Fatalf("ScanToWorkbench must be strictly read-only")
	}

	itemID := pending[0].ID

	// 2. Manual number correction -> ABP-123 (FANZA selected first, 2 candidates returned)
	rescraped, err := eng.RescrapeReviewItem(context.Background(), itemID, "ABP-123", "jav", "", "")
	if err != nil {
		t.Fatalf("RescrapeReviewItem error = %v", err)
	}
	if rescraped.ManualNumber != "ABP-123" || rescraped.PreviewTargetDir != "/media/jav/桃乃木かな/ABP-123 FANZA原版标题" {
		t.Fatalf("unexpected rescrape preview: %+v", rescraped)
	}

	// 3. Candidate switch -> JAVDB / abp-db
	switched, err := eng.RescrapeReviewItem(context.Background(), itemID, "ABP-123", "jav", "JAVDB", "abp-db")
	if err != nil {
		t.Fatalf("RescrapeReviewItem(switch) error = %v", err)
	}
	if switched.PreviewTargetDir != "/media/jav/桃乃木香奈/ABP-123 JAVDB切换标题" {
		t.Fatalf("unexpected switched preview target dir: %q", switched.PreviewTargetDir)
	}
	_, cands := unmarshalScrapedPayload(switched.ScrapedJSON)
	if len(cands) != 2 {
		t.Fatalf("expected candidates preserved after switch, got %d", len(cands))
	}

	// 4. Dry-run approve -> keeps item pending & storage untouched
	dryHist, err := eng.ApproveReviewItem(context.Background(), itemID, true)
	if err != nil {
		t.Fatalf("ApproveReviewItem(dry) error = %v", err)
	}
	if !dryHist.DryRun || !ms.exists(badVid) {
		t.Fatalf("dry-run approve should not touch storage")
	}
	stillPending, _ := database.GetReviewItem(context.Background(), itemID)
	if stillPending.Status != "pending" {
		t.Fatalf("dry-run approve must leave status pending, got %q", stillPending.Status)
	}

	// 5. Live approve -> moves renamed video, deletes junk/source, marks approved
	liveHist, err := eng.ApproveReviewItem(context.Background(), itemID, false)
	if err != nil {
		t.Fatalf("ApproveReviewItem(live) error = %v", err)
	}
	if liveHist.DryRun || liveHist.Action != "ingested" {
		t.Fatalf("unexpected live history record: %+v", liveHist)
	}
	if ms.exists(badDir) {
		t.Fatalf("source dir should have been removed after live approve")
	}
	gotFiles := testNames(ms.listChildrenByPath("/media/jav/桃乃木香奈/ABP-123 JAVDB切换标题"))
	if !slices.Equal(gotFiles, []string{"ABP-123-C.mp4"}) {
		t.Fatalf("approved target files = %v, want [ABP-123-C.mp4]", gotFiles)
	}
	doneItem, _ := database.GetReviewItem(context.Background(), itemID)
	if doneItem.Status != "approved" {
		t.Fatalf("expected status approved, got %q", doneItem.Status)
	}
}

func TestPacerMaxOpsCapAndGracefulCancellation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	t.Run("max_ops_circuit_breaker", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/downloads/cn")
		ms.ensurePath("/media/cn")

		for i := 1; i <= 3; i++ {
			d := ms.addDir(cnInbox, fmt.Sprintf("测试视频合集_%d", i), settledMtime)
			ms.addFile(d, fmt.Sprintf("raw_%d.mp4", i), 200*1024*1024, settledMtime)
		}

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Engine.DryRun = false
		cfg.Engine.MaxOpsPerRun = 2 // 1 item takes ~4 ops, so it MUST trip StopRunError at cap 2
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		var stopErr *storage.StopRunError
		if !errors.As(err, &stopErr) {
			t.Fatalf("expected *storage.StopRunError, got %v", err)
		}
		if rec.Status != "failed" || rec.OpsUsed != 2 {
			t.Fatalf("expected failed run with OpsUsed=2, got %+v", rec)
		}
	})

	t.Run("graceful_cancellation", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/downloads/cn")
		ms.ensurePath("/media/cn")

		d := ms.addDir(cnInbox, "测试视频长片_01", settledMtime)
		ms.addFile(d, "raw.mp4", 200*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Engine.DryRun = false
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(500*time.Millisecond, 500*time.Millisecond),
		)

		runID, err := eng.StartRun(nil, "manual")
		if err != nil {
			t.Fatalf("StartRun error = %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		if ok := eng.CancelCurrentRun(); !ok {
			t.Fatalf("expected CancelCurrentRun to return true")
		}

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if !eng.Status().Running {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if eng.Status().Running {
			t.Fatalf("engine did not stop after cancellation")
		}
		rec, err := database.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("GetRun error = %v", err)
		}
		if rec.Status != "cancelled" {
			t.Fatalf("expected run status cancelled, got %q", rec.Status)
		}
	})
}

func TestCnAiAdvisorPickMainAndRefineTitle(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := ""
		if len(req.Messages) > 1 {
			prompt = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		reply := `{"ok": false}`
		if strings.Contains(prompt, "只有一个是正片") {
			reply = `{"ok": true, "index": 1}`
		} else if strings.Contains(prompt, "规则清洗出的标题") {
			reply = `{"ok": true, "title": "2025-02-14 酒店高清完整版"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": reply}},
			},
		})
	}))
	defer aiSrv.Close()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/downloads/cn")
	ms.ensurePath("/media/cn")

	// Folder name is generic -> ChooseTitleSource picks selected main video name ("小美.mp4", < 4 chars -> RefineTitle!)
	dir := ms.addDir(cnInbox, "新建文件夹", settledMtime)
	ms.addFile(dir, "ad_promo_video.mp4", 100*1024*1024, settledMtime) // larger, index 0
	ms.addFile(dir, "小美.mp4", 80*1024*1024, settledMtime)              // >= 70% of largest, index 1

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Ai = config.AiConfig{
		Enabled: true,
		BaseURL: aiSrv.URL,
		APIKey:  "sk-test",
		Model:   "gpt-4o-mini",
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 2 || rec.AiCalls != 1 || rec.AiFailures != 0 {
		t.Fatalf("unexpected multi-work split AI run stats: %+v", rec)
	}
	got := testNames(ms.listChildrenByPath("/media/cn/2025-02-14 酒店高清完整版"))
	if !slices.Equal(got, []string{"2025-02-14 酒店高清完整版.mp4"}) {
		t.Fatalf("AI refined target files = %v", got)
	}
	// Verify PickMainIndex selects the AI-picked representative video for title refinement
	// while numbering both qualifying CN videos sequentially without protecting either.
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	plan, pErr := buildResourcePlan(context.Background(), storage.Entry{ID: dir, Name: "新建文件夹", IsDir: true}, []storage.Entry{
		{ID: dir + "/ad_promo_video.mp4", Name: "ad_promo_video.mp4", Size: 100 * 1024 * 1024, Mtime: settledMtime},
		{ID: dir + "/小美.mp4", Name: "小美.mp4", Size: 80 * 1024 * 1024, Mtime: settledMtime},
	}, "cn", cfg, nil, advisor, planOptions{AllowAI: true})
	if pErr != nil || !plan.AiUsed || plan.NeedsReview || len(plan.Junk) != 0 || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 2 || plan.CleanTitle != "2025-02-14 酒店高清完整版" {
		t.Fatalf("expected AI PickMainIndex with both CN videos numbered and none protected, got %+v err=%v", plan, pErr)
	}
}

func TestHubNonBlockingAndSubscribeUnsubscribe(t *testing.T) {
	hub := NewHub()
	slowCh, unsubSlow := hub.Subscribe()
	defer unsubSlow()
	fastCh, unsubFast := hub.Subscribe()
	defer unsubFast()

	if hub.SubscriberCount() != 2 {
		t.Fatalf("SubscriberCount = %d, want 2", hub.SubscriberCount())
	}

	// Overfill slowCh completely without reading from it; Publish must never block.
	for i := 0; i < defaultSubscriberBuffer+20; i++ {
		hub.PublishStatus(SystemStatus{Processed: i})
	}
	if len(slowCh) != defaultSubscriberBuffer {
		t.Fatalf("slowCh len = %d, want %d", len(slowCh), defaultSubscriberBuffer)
	}

	select {
	case ev := <-fastCh:
		if ev.Type != "status" {
			t.Fatalf("unexpected event type %q", ev.Type)
		}
	default:
		t.Fatal("expected event on fastCh")
	}

	unsubSlow()
	unsubSlow() // idempotent
	if hub.SubscriberCount() != 1 {
		t.Fatalf("SubscriberCount after unsub = %d, want 1", hub.SubscriberCount())
	}
}

func TestForcedInboxRoutesAndDryRunPreservation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	ms := newMockStorage(config.BackendCD2)

	javInbox := ms.ensurePath("/downloads/jav")
	cnInbox := ms.ensurePath("/downloads/cn")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")

	// Ambiguous file in forced jav_inbox -> should NOT route to CN; goes to review_queue when no number found
	noCodeDir := ms.addDir(javInbox, "纯中文名称没有番号", settledMtime)
	ms.addFile(noCodeDir, "video.mp4", 200*1024*1024, settledMtime)

	// JAV-named file in forced cn_inbox -> forced CN cleaning
	cnDir := ms.addDir(cnInbox, "SSIS-001 国产误标合集 [1080p]", settledMtime)
	ms.addFile(cnDir, "clip.mp4", 200*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/downloads/jav"
	cfg.CnInbox = "/downloads/cn"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = true
	cfg.Engine.DryRun = true
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.Mode != "dry_run" || rec.ReviewCount != 1 || rec.CnCount != 1 {
		t.Fatalf("unexpected dry_run forced-route RunRecord: %+v", rec)
	}
	// Dry-run must leave all cloud directories untouched.
	if !ms.exists(noCodeDir) || !ms.exists(cnDir) {
		t.Fatalf("dry-run modified cloud storage directories")
	}
}

func TestCnFolderKeywordWithSerialSubfiles(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/downloads/cn")
	ms.ensurePath("/media/cn")

	// Folder contains cleanable keywords, while subfiles inside are purely serial indices + 1 small ad.
	dir := ms.addDir(cnInbox, "www.98T.la@3月11日新作日理万机女房东-娜娜（4K修复版60帧率）", settledMtime)
	ms.addFile(dir, "01.mp4", 400*1024*1024, settledMtime)
	ms.addFile(dir, "02.mp4", 420*1024*1024, settledMtime)
	ms.addFile(dir, "P3.mkv", 380*1024*1024, settledMtime)
	ms.addFile(dir, "promo.mp4", 5*1024*1024, settledMtime) // < MinVideoMB, treated as junk
	ms.addFile(dir, "ad.txt", 128, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 || rec.DeletedCount < 2 {
		t.Fatalf("unexpected RunRecord: %+v", rec)
	}
	if ms.exists(dir) {
		t.Fatalf("source folder should have been removed after ingest")
	}

	got := testNames(ms.listChildrenByPath("/media/cn/日理万机女房东 娜娜"))
	want := []string{
		"01.mp4",
		"02.mp4",
		"03.mkv",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("serial folder target files = %v, want %v", got, want)
	}
}

func TestJavFolderWithNumericSerialParts(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	scraperFactory, trURL := newMockScraperFactory(t, nil, nil)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/downloads/mixed")
	ms.ensurePath("/media/jav")

	dir := ms.addDir(mixedInbox, "www.98T.la@SSIS-001-C", settledMtime)
	ms.addFile(dir, "01.mp4", 450*1024*1024, settledMtime)
	ms.addFile(dir, "02.mp4", 460*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/downloads/mixed"
	cfg.JavLibrary = "/media/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = true
	cfg.Translator.Provider = "deeplx"
	cfg.Translator.BaseURL = trURL
	cfg.Translator.TargetLang = "zh-CN"
	cfg.Translator.TranslateTitle = true
	cfg.Engine.DryRun = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.JavCount != 1 {
		t.Fatalf("unexpected RunRecord: %+v", rec)
	}
	got := testNames(ms.listChildrenByPath("/media/jav/三上悠亚/SSIS-001 日语标题-译"))
	want := []string{"SSIS-001-C-CD1.mp4", "SSIS-001-C-CD2.mp4"}
	if !slices.Equal(got, want) {
		t.Fatalf("JAV numeric serial target files = %v, want %v", got, want)
	}
}

func TestSandboxFolderSerialPaths(t *testing.T) {
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/media/cn"
	cfg.JavLibrary = "/media/jav"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub())
	results, err := eng.TestSandbox(context.Background(), []string{
		"www.98T.la@3月11日新作日理万机女房东-娜娜（4K修复版60帧率）/01.mp4",
		"www.98T.la@3月11日新作日理万机女房东-娜娜（4K修复版60帧率）/02.mp4",
		"SSIS-001-C/01.mp4",
		"SSIS-001-C/02.mp4",
	}, "mixed", false)
	if err != nil {
		t.Fatalf("TestSandbox error = %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	if results[0].TargetPath != "/media/cn/日理万机女房东 娜娜/01.mp4" {
		t.Errorf("sandbox CN[0] = %q", results[0].TargetPath)
	}
	if results[1].TargetPath != "/media/cn/日理万机女房东 娜娜/02.mp4" {
		t.Errorf("sandbox CN[1] = %q", results[1].TargetPath)
	}
	if results[2].TargetFile != "SSIS-001-C-CD1.mp4" || results[3].TargetFile != "SSIS-001-C-CD2.mp4" {
		t.Errorf("sandbox JAV parts = %q, %q", results[2].TargetFile, results[3].TargetFile)
	}
}

func makeEngineTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: uint8((x + y) % 255),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestCnBundledCoverLocalStrmCloudUploadAndManualReplace(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/downloads/cn")
	ms.ensurePath("/media/cn")

	strmRoot := t.TempDir()
	dir := ms.addDir(cnInbox, "98t.la@高清国产剧情测试", settledMtime)
	ms.addFile(dir, "main.mp4", 400*1024*1024, settledMtime)
	qrImg := ms.addFile(dir, "扫码加群二维码.jpg", 80*1024, settledMtime)
	ms.setBlob(qrImg, makeEngineTestJPEG(t, 600, 600))
	posterImg := ms.addFile(dir, "poster.jpg", 120*1024, settledMtime)
	ms.setBlob(posterImg, makeEngineTestJPEG(t, 800, 600))

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeBoth,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: true,
		CaptureEnabled:     false,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     true,
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 {
		t.Fatalf("expected CnCount=1, got %+v", rec)
	}

	// Verify local STRM cover files exist (CleanTitle strips domain and "高清").
	localPoster := filepath.Join(strmRoot, "国产剧情测试", "poster.jpg")
	localFanart := filepath.Join(strmRoot, "国产剧情测试", "fanart.jpg")
	if _, err := os.Stat(localPoster); err != nil {
		t.Fatalf("expected local STRM poster at %s: %v", localPoster, err)
	}
	if _, err := os.Stat(localFanart); err != nil {
		t.Fatalf("expected local STRM fanart at %s: %v", localFanart, err)
	}

	// Verify cloud folder received poster.jpg & fanart.jpg along with video (generic main.mp4 inherits cleaned folder name without quality tags).
	cloudFiles := testNames(ms.listChildrenByPath("/media/cn/国产剧情测试"))
	wantCloud := []string{"fanart.jpg", "poster.jpg", "国产剧情测试.mp4"}
	if !slices.Equal(cloudFiles, wantCloud) {
		t.Fatalf("cloud target files = %v, want %v", cloudFiles, wantCloud)
	}

	// Verify history metadata recorded cover_file & cover_source="bundled".
	items, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "cn"})
	if err != nil || len(items) != 1 {
		t.Fatalf("QueryHistory = (%d, %v)", len(items), err)
	}
	if items[0].CoverSource != "bundled" || items[0].CoverFile == "" || items[0].PrimaryFileID == "" {
		t.Fatalf("unexpected history cover fields: %+v", items[0])
	}

	// Verify GET cache bytes + manual UploadHistoryCover replacement.
	cachedBytes, err := eng.GetHistoryCoverBytes(context.Background(), items[0].ID)
	if err != nil || len(cachedBytes) == 0 {
		t.Fatalf("GetHistoryCoverBytes error = %v", err)
	}
	updated, err := eng.UploadHistoryCover(context.Background(), items[0].ID, makeEngineTestJPEG(t, 640, 480))
	if err != nil {
		t.Fatalf("UploadHistoryCover error = %v", err)
	}
	if updated.CoverSource != "manual" || updated.CoverFile == "" {
		t.Fatalf("expected CoverSource=manual after upload, got %+v", updated)
	}
}

func TestNestedInboxAndLibraryDirsAreSkipped(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/115open/kurakeep/download")
	javInbox := ms.addDir(mixedInbox, "日区", settledMtime)
	ms.ensurePath("/115open/kurakeep/日区")

	v1 := ms.addFile(javInbox, "489155.com@IPZZ-938-U.mp4", 400*1024*1024, settledMtime)
	v2 := ms.addFile(javInbox, "489155.com@JUR-107_4K60FPS.mp4", 350*1024*1024, settledMtime)

	// Pre-seed a stale bad pending review row representing the nested "日区" directory.
	if err := database.UpsertReviewItem(context.Background(), &db.ReviewItem{
		SourceKey:  "cd2:mixed:" + javInbox,
		SourceDir:  "/115open/kurakeep/download",
		SourceID:   javInbox,
		SourceName: "日区",
		IsDir:      true,
		RouteHint:  "mixed",
		Status:     "pending",
	}); err != nil {
		t.Fatalf("seed stale review item: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/115open/kurakeep/download"
	cfg.JavInbox = "/115open/kurakeep/download/日区"
	cfg.JavLibrary = "/115open/kurakeep/日区"
	cfg.Scraper.Enabled = false
	cfg.Scraper.OnScrapeFail = config.OnScrapeFailFallbackNumber
	cfg.Engine.DryRun = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. ScanToWorkbench must skip "日区" dir itself, dismiss stale pending "日区", and only scan the 2 actual movies.
	scanned, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil {
		t.Fatalf("ScanToWorkbench error = %v", err)
	}
	if scanned != 2 || len(pending) != 2 {
		t.Fatalf("expected 2 movie items in workbench (not the nested dir), got scanned=%d pending=%+v", scanned, pending)
	}
	for _, p := range pending {
		if p.SourceName == "日区" {
			t.Fatalf("nested inbox directory '日区' must never appear in pending workbench")
		}
	}

	// Reset workbench status or run directly: collectInboxWorkItems and RunOnce must also preserve "日区" and both movies.
	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.JavCount != 2 || rec.DeletedCount != 0 {
		t.Fatalf("expected 2 movies archived with 0 deletions, got %+v", rec)
	}
	if !ms.exists(javInbox) {
		t.Fatalf("nested jav_inbox directory '日区' must NEVER be deleted")
	}
	if ms.exists(v1) || ms.exists(v2) {
		t.Fatalf("source videos should have been moved to jav_library")
	}
	got1 := testNames(ms.listChildrenByPath("/115open/kurakeep/日区/未知女优/IPZZ-938"))
	got2 := testNames(ms.listChildrenByPath("/115open/kurakeep/日区/未知女优/JUR-107"))
	if !slices.Equal(got1, []string{"IPZZ-938-U.mp4"}) {
		t.Fatalf("IPZZ-938 target = %v, want [IPZZ-938-U.mp4]", got1)
	}
	if !slices.Equal(got2, []string{"JUR-107.mp4"}) {
		t.Fatalf("JUR-107 target = %v, want [JUR-107.mp4]", got2)
	}
}
