package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/version"
)

func TestSplitImageRef(t *testing.T) {
	cases := []struct {
		in   string
		repo string
		tag  string
	}{
		{"ghcr.io/agonie0v0/kurakeep:latest", "ghcr.io/agonie0v0/kurakeep", "latest"},
		{"ghcr.io/agonie0v0/kurakeep:v1.2.3", "ghcr.io/agonie0v0/kurakeep", "v1.2.3"},
		{"localhost:5000/kurakeep", "localhost:5000/kurakeep", "latest"},
		{"localhost:5000/kurakeep:dev", "localhost:5000/kurakeep", "dev"},
		{"kurakeep", "kurakeep", "latest"},
		{"ghcr.io/agonie0v0/kurakeep@sha256:123456", "ghcr.io/agonie0v0/kurakeep", "latest"},
	}
	for _, tc := range cases {
		repo, tag := SplitImageRef(tc.in)
		if repo != tc.repo || tag != tc.tag {
			t.Fatalf("SplitImageRef(%q) = (%q, %q), want (%q, %q)", tc.in, repo, tag, tc.repo, tc.tag)
		}
	}
}

func TestCheckGitHubCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/commits"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"sha":      "abcdef1234567890abcdef1234567890abcdef12",
					"html_url": "https://github.com/Agonie0v0/kurakeep/commit/abcdef1",
					"commit": map[string]any{
						"message": "feat: add cover support\n\nmore body",
						"author":  map[string]any{"date": "2026-12-06T12:00:00Z"},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/releases/latest"):
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	// 1. Outdated commit in Docker -> UpdateAvailable=true
	outdated := version.Info{Version: "main-old1111", Commit: "1111111222222", ShortCommit: "1111111", Repo: "Agonie0v0/kurakeep"}
	res := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", outdated, EnvStatus{InDocker: true})
	if !res.UpdateAvailable || res.LatestShortCommit != "abcdef1" || res.LatestMessage != "feat: add cover support" {
		t.Fatalf("expected UpdateAvailable=true, got %+v", res)
	}

	// 2. Matching commit -> UpdateAvailable=false
	upToDate := version.Info{Version: "main-abcdef1", Commit: "abcdef1234567890", ShortCommit: "abcdef1", Repo: "Agonie0v0/kurakeep"}
	res2 := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", upToDate, EnvStatus{InDocker: true})
	if res2.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for matching commit, got %+v", res2)
	}

	// 3. Old Docker image without commit metadata -> UpdateAvailable=true
	oldDocker := version.Info{Version: "dev", Commit: "none", ShortCommit: "none", Repo: "Agonie0v0/kurakeep"}
	res3 := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", oldDocker, EnvStatus{InDocker: true})
	if !res3.UpdateAvailable || res3.IsDev {
		t.Fatalf("expected old docker container to see update available, got %+v", res3)
	}

	// 4. Local dev outside Docker -> IsDev=true, UpdateAvailable=false
	res4 := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", oldDocker, EnvStatus{InDocker: false})
	if !res4.IsDev || res4.UpdateAvailable {
		t.Fatalf("expected local dev IsDev=true UpdateAvailable=false, got %+v", res4)
	}
}

func TestCheckGitHubSameVersionDifferentCommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/commits"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"sha":      "fedcba9876543210fedcba9876543210fedcba98",
					"html_url": "https://github.com/Agonie0v0/kurakeep/commit/fedcba9",
					"commit": map[string]any{
						"message": "fix: nested inbox dedup",
						"author":  map[string]any{"date": "2026-12-10T12:00:00Z"},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.1",
				"name":     "v1.0.1",
				"html_url": "https://github.com/Agonie0v0/kurakeep/releases/tag/v1.0.1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	// Same tag version (v1.0.1 == v1.0.1) but main has newer commit -> UpdateAvailable=true.
	current := version.Info{Version: "v1.0.1", Commit: "1111111222222333333", ShortCommit: "1111111", Repo: "Agonie0v0/kurakeep"}
	res := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", current, EnvStatus{InDocker: true})
	if res.LatestVersion != "v1.0.1" {
		t.Fatalf("LatestVersion = %q, want v1.0.1", res.LatestVersion)
	}
	if res.IsDev || !res.UpdateAvailable {
		t.Fatalf("expected same version with different commit to report UpdateAvailable=true & IsDev=false, got %+v", res)
	}

	// Same tag version and matching commit -> UpdateAvailable=false.
	sameCommitInfo := version.Info{Version: "v1.0.1", Commit: "fedcba9876543210", ShortCommit: "fedcba9", Repo: "Agonie0v0/kurakeep"}
	resSame := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", sameCommitInfo, EnvStatus{InDocker: true})
	if resSame.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false when both version and commit match, got %+v", resSame)
	}

	// Default v1.0.1 with Commit="none" outside Docker -> IsDev=true, UpdateAvailable=false.
	localDefault := version.Info{Version: "v1.0.1", Commit: "none", ShortCommit: "none", Repo: "Agonie0v0/kurakeep"}
	resLocal := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep", localDefault, EnvStatus{InDocker: false})
	if !resLocal.IsDev || resLocal.UpdateAvailable {
		t.Fatalf("expected local default v1.0.1 without commit to stay IsDev=true & UpdateAvailable=false, got %+v", resLocal)
	}
}

func TestPullImageAndManagerStartUpdate(t *testing.T) {
	var mu sync.Mutex
	createdHelper := false
	startedHelper := false
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Version": "26.0.0"})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/"+oldID+"/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    oldID,
				"Name":  "/kurakeep",
				"Image": "sha256:oldimage",
				"Config": map[string]any{
					"Image":    "ghcr.io/agonie0v0/kurakeep:latest",
					"Hostname": oldID[:12],
				},
				"Mounts": []map[string]any{
					{"Type": "bind", "Source": "/host/docker.sock", "Destination": "/var/run/docker.sock"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/images/create":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"layer1","status":"Downloading","progressDetail":{"current":50,"total":100}}` + "\n"))
			_, _ = w.Write([]byte(`{"id":"layer1","status":"Pull complete","progressDetail":{"current":100,"total":100}}` + "\n"))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:newimage"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			mu.Lock()
			createdHelper = true
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "helper123456"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/helper123456/start":
			mu.Lock()
			startedHelper = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var states []UpdateState
	var stMu sync.Mutex
	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	dc.sockPath = "/var/run/docker.sock"

	mgr := NewManager(
		WithDockerClient(dc),
		WithEnvOverride(true, oldID),
		WithProgressCallback(func(st UpdateState) {
			stMu.Lock()
			states = append(states, st)
			stMu.Unlock()
		}),
	)

	ver := mgr.VersionStatus(context.Background())
	if !ver.CanSelfUpdate || ver.ContainerName != "kurakeep" {
		t.Fatalf("unexpected VersionStatus: %+v", ver)
	}

	if _, err := mgr.StartUpdate(context.Background(), false); err != nil {
		t.Fatalf("StartUpdate failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.State().Status == "restarting" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if mgr.State().Status != "restarting" {
		t.Fatalf("expected restarting state, got %+v", mgr.State())
	}
	mu.Lock()
	ok := createdHelper && startedHelper
	mu.Unlock()
	if !ok {
		t.Fatalf("expected helper container created and started")
	}

	stMu.Lock()
	defer stMu.Unlock()
	if len(states) < 3 {
		t.Fatalf("expected progress transitions, got %+v", states)
	}
}

func TestRunSelfUpdateHelperHappyAndMultiNetwork(t *testing.T) {
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	newID := "aaaa222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"

	var (
		mu             sync.Mutex
		ops            []string
		createdPayload map[string]any
		connectedNet   string
		connectedBody  map[string]any
		removedOld     bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+oldID+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    oldID,
				"Name":  "/kurakeep",
				"Image": "sha256:old",
				"Config": map[string]any{
					"Image":    "ghcr.io/agonie0v0/kurakeep:latest",
					"Hostname": oldID[:12],
					"Env":      []string{"TZ=Asia/Shanghai"},
				},
				"HostConfig": map[string]any{
					"NetworkMode": "app_net",
					"Binds":       []string{"./data:/data"},
				},
				"NetworkSettings": map[string]any{
					"Networks": map[string]any{
						"app_net": map[string]any{
							"Aliases": []string{"kurakeep", oldID[:12]},
						},
						"extra_net": map[string]any{
							"Aliases": []string{"alias2", oldID[:12]},
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/stop":
			ops = append(ops, "stop-old")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/rename":
			ops = append(ops, "rename-old:"+r.URL.Query().Get("name"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			ops = append(ops, "create:"+r.URL.Query().Get("name"))
			_ = json.NewDecoder(r.Body).Decode(&createdPayload)
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": newID})
		case r.Method == http.MethodPost && r.URL.Path == "/networks/extra_net/connect":
			ops = append(ops, "connect-extra")
			connectedNet = "extra_net"
			_ = json.NewDecoder(r.Body).Decode(&connectedBody)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+newID+"/start":
			ops = append(ops, "start-new")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+newID+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": newID,
				"State": map[string]any{
					"Running":    true,
					"Restarting": false,
					"ExitCode":   0,
					"StartedAt":  "2026-12-06T12:30:00Z",
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/"+oldID:
			ops = append(ops, "remove-old")
			removedOld = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	err := RunSelfUpdateHelper(context.Background(), HelperOptions{
		TargetID:           oldID,
		TargetName:         "kurakeep",
		NewImage:           "ghcr.io/agonie0v0/kurakeep:latest",
		Client:             dc,
		SettleDelay:        5 * time.Millisecond,
		HealthPollInterval: 5 * time.Millisecond,
		HealthWaitDuration: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunSelfUpdateHelper failed: %v", err)
	}

	if !removedOld {
		t.Fatalf("expected backup container to be removed after healthy swap")
	}
	if _, hasHost := createdPayload["Hostname"]; hasHost {
		t.Fatalf("expected auto-generated short container ID Hostname to be stripped")
	}
	if connectedNet != "extra_net" || connectedBody["Container"] != newID {
		t.Fatalf("expected extra_net connected to %s, got net=%s body=%v", newID, connectedNet, connectedBody)
	}
	wantSeq := []string{"stop-old", "create:kurakeep", "connect-extra", "start-new", "remove-old"}
	joined := strings.Join(ops, "|")
	for _, w := range wantSeq {
		if !strings.Contains(joined, w) {
			t.Fatalf("missing expected op %q in %v", w, ops)
		}
	}
}

func TestRunSelfUpdateHelperRollbackOnCrash(t *testing.T) {
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	newID := "bad0222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"

	var (
		mu          sync.Mutex
		ops         []string
		removedNew  bool
		restoredOld bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+oldID+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     oldID,
				"Name":   "/kurakeep",
				"Config": map[string]any{"Image": "ghcr.io/agonie0v0/kurakeep:latest"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/stop":
			ops = append(ops, "stop-old")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/rename":
			name := r.URL.Query().Get("name")
			ops = append(ops, fmt.Sprintf("rename:%s", name))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": newID})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+newID+"/start":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+newID+"/json":
			// Simulate immediate crash of bad container
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": newID,
				"State": map[string]any{
					"Running":  false,
					"ExitCode": 1,
					"Error":    "panic",
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/"+newID:
			removedNew = true
			ops = append(ops, "remove-bad-new")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/start":
			restoredOld = true
			ops = append(ops, "restart-old")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	err := RunSelfUpdateHelper(context.Background(), HelperOptions{
		TargetID:           oldID,
		TargetName:         "kurakeep",
		NewImage:           "ghcr.io/agonie0v0/kurakeep:latest",
		Client:             dc,
		SettleDelay:        5 * time.Millisecond,
		HealthPollInterval: 5 * time.Millisecond,
		HealthWaitDuration: 500 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "已自动回滚") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if !removedNew || !restoredOld {
		t.Fatalf("expected bad container deleted (%t) and old container restarted (%t); ops=%v", removedNew, restoredOld, ops)
	}
	// Last rename must restore original "kurakeep" name before starting old container.
	foundRestoreRename := false
	for _, op := range ops {
		if op == "rename:kurakeep" {
			foundRestoreRename = true
		}
	}
	if !foundRestoreRename {
		t.Fatalf("expected rollback rename to kurakeep, got ops=%v", ops)
	}
}
