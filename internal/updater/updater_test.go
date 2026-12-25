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

func TestCheckGitHubReleaseIgnoresUnpublishedCommits(t *testing.T) {
	const releaseCommit = "eb3af3e63963fefd2261e326d13eb4e3093e715b"
	const docsCommit = "1e2abcd606e35cc13bac63defcaa7301fc799677"
	const releaseURL = "https://github.com/Agonie0v0/kurakeep/releases/tag/v1.1.3"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Agonie0v0/kurakeep/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"tag_name": "v1.1.3", "name": "KuraKeep v1.1.3", "html_url": releaseURL,
				"published_at": "2026-12-16T03:21:32Z", "target_commitish": releaseCommit,
			})
		case "/repos/Agonie0v0/kurakeep/commits":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"sha": docsCommit, "commit": map[string]string{"message": "docs: rewrite README"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name, current, commit         string
		inDocker, wantUpdate, wantDev bool
	}{
		{"readme after release", "v1.1.3", releaseCommit, true, false, false},
		{"same version rebuilt", "1.1.3+local", "0123456", true, false, false},
		{"newer running image", "v1.1.4", "0123456", true, false, false},
		{"older release", "v1.1.2", "b651ddb", true, true, false},
		{"matching main but older version", "v1.1.2", docsCommit, true, true, false},
		{"prerelease", "v1.1.3-rc.1", releaseCommit, true, true, false},
		{"local development", "v1.1.2", "none", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := version.Info{Version: tc.current, Commit: tc.commit}
			res := CheckGitHub(t.Context(), srv.Client(), srv.URL, "Agonie0v0/kurakeep", cur, EnvStatus{InDocker: tc.inDocker})
			if res.Error != "" || res.UpdateAvailable != tc.wantUpdate || res.IsDev != tc.wantDev {
				t.Fatalf("unexpected release comparison: %+v", res)
			}
			if res.LatestVersion != "v1.1.3" || res.ReleaseURL != releaseURL || res.LatestCommit != releaseCommit ||
				res.LatestShortCommit != "eb3af3e" || res.LatestMessage != "KuraKeep v1.1.3" || res.LatestDate != "2026-12-16T03:21:32Z" {
				t.Fatalf("expected consistent release metadata: %+v", res)
			}
		})
	}
}

func TestCheckGitHubVersionedBuildWithoutRelease(t *testing.T) {
	for _, tc := range []struct {
		name, tags, wantVersion string
		wantUpdate, wantError   bool
	}{
		{"same stable tag", `[{"name":"v1.2.0-rc.1"},{"name":"v1.1.3"}]`, "v1.1.3", false, false},
		{"newer tag", `[{"name":"v1.1.2"},{"name":"v1.1.4"}]`, "v1.1.4", true, false},
		{"no comparable tag", `[{"name":"main"}]`, "", false, true},
		{"unavailable", "", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/test/repo/releases", "/repos/test/repo/releases/latest":
					http.NotFound(w, r)
				case "/repos/test/repo/tags":
					if tc.tags == "" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = w.Write([]byte(tc.tags))
				default:
					t.Errorf("unexpected request for versioned build: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cur := version.Info{Version: "v1.1.3", Commit: "eb3af3e"}
			res := CheckGitHub(t.Context(), srv.Client(), srv.URL, "test/repo", cur, EnvStatus{InDocker: true})
			if (res.Error != "") != tc.wantError || res.UpdateAvailable != tc.wantUpdate || res.LatestVersion != tc.wantVersion {
				t.Fatalf("unexpected tag fallback: %+v", res)
			}
		})
	}
}

func TestUnchangedImageRechecksReleaseWithoutRestart(t *testing.T) {
	const image = "ghcr.io/agonie0v0/kurakeep:latest"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"Version":"26.0.0"}`))
		case "/containers/kurakeep/json":
			_, _ = w.Write([]byte(`{"Id":"kurakeep","Image":"sha256:same","HostConfig":{"Binds":["/host/data:/data"]}}`))
		case "/images/create":
			_, _ = w.Write([]byte(`{"status":"Already exists"}`))
		case "/images/" + image + "/json":
			_, _ = w.Write([]byte(`{"Id":"sha256:same"}`))
		case "/repos/" + version.Current().Repo + "/releases":
			http.NotFound(w, r)
		case "/repos/" + version.Current().Repo + "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": version.Current().Version, "target_commitish": "main"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	mgr := NewManager(
		WithEnvOverride(true, "kurakeep"),
		WithDockerClient(NewHTTPDockerClient(srv.URL, srv.Client())),
		WithGitHubClient(srv.URL, srv.Client()),
	)
	mgr.cachedCheck = &CheckResult{UpdateAvailable: true}
	mgr.cachedAt = time.Now()
	mgr.runUpdate(t.Context(), EnvStatus{ContainerID: "kurakeep"}, image, false)
	if st := mgr.State(); st.Status != "succeeded" || !strings.Contains(st.Detail, image) {
		t.Fatalf("expected unchanged image: %+v", st)
	}
	for _, force := range []bool{false, true} {
		res := mgr.Check(t.Context(), force)
		if res.Error != "" || res.UpdateAvailable || res.LatestVersion != version.Current().Version || res.LatestCommit != "" {
			t.Fatalf("unexpected result after pull (force=%t): %+v", force, res)
		}
	}
}

func TestPullImageAndManagerStartUpdate(t *testing.T) {
	var mu sync.Mutex
	createdHelper := false
	startedHelper := false
	var helperPayload map[string]any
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
				"HostConfig": map[string]any{
					"Binds":       []string{"/host/data:/data", "/host/docker.sock:/var/run/docker.sock"},
					"SecurityOpt": []string{"label=disable"},
					"GroupAdd":    []string{"998"},
				},
				"Mounts": []map[string]any{
					{"Type": "bind", "Source": "/host/docker.sock", "Destination": "/var/run/docker.sock"},
					{"Type": "bind", "Source": "/host/data", "Destination": "/data"},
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
			_ = json.NewDecoder(r.Body).Decode(&helperPayload)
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
	hc, _ := helperPayload["HostConfig"].(map[string]any)
	mu.Unlock()
	if !ok {
		t.Fatalf("expected helper container created and started")
	}
	if secOpt, _ := toStringSliceAny(hc["SecurityOpt"]); len(secOpt) != 1 || secOpt[0] != "label=disable" {
		t.Fatalf("expected helper container to inherit SecurityOpt, got %v", hc["SecurityOpt"])
	}
	if grpAdd, _ := toStringSliceAny(hc["GroupAdd"]); len(grpAdd) != 1 || grpAdd[0] != "998" {
		t.Fatalf("expected helper container to inherit GroupAdd, got %v", hc["GroupAdd"])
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
				"Id":         oldID,
				"Name":       "/kurakeep",
				"Config":     map[string]any{"Image": "ghcr.io/agonie0v0/kurakeep:latest"},
				"HostConfig": map[string]any{"Binds": []string{"/host/data:/data"}},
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

func TestRunSelfUpdateHelperRollbackSucceedsWhenOuterContextExpires(t *testing.T) {
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	newID := "slow222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"

	var (
		mu          sync.Mutex
		removedNew  bool
		renamedBack bool
		restoredOld bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+oldID+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":         oldID,
				"Name":       "/kurakeep",
				"Config":     map[string]any{"Image": "ghcr.io/agonie0v0/kurakeep:latest"},
				"HostConfig": map[string]any{"Binds": []string{"kurakeep_data:/data:rw"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/stop":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/rename":
			if r.URL.Query().Get("name") == "kurakeep" {
				renamedBack = true
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": newID})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+newID+"/start":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+newID+"/json":
			// New container stays in starting/not-yet-running state until outer ctx expires!
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": newID,
				"State": map[string]any{
					"Running":  false,
					"ExitCode": 0,
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/"+newID:
			removedNew = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/start":
			restoredOld = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	shortCtx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()

	err := RunSelfUpdateHelper(shortCtx, HelperOptions{
		TargetID:           oldID,
		TargetName:         "kurakeep",
		NewImage:           "ghcr.io/agonie0v0/kurakeep:latest",
		Client:             dc,
		SettleDelay:        5 * time.Millisecond,
		HealthPollInterval: 15 * time.Millisecond,
		HealthWaitDuration: 10 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "已自动回滚") {
		t.Fatalf("expected successful automatic rollback on ctx timeout, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !removedNew || !renamedBack || !restoredOld {
		t.Fatalf("expected RemoveContainer(new)=%t, RenameContainer(kurakeep)=%t, StartContainer(old)=%t on expired ctx", removedNew, renamedBack, restoredOld)
	}
}

func TestAnonymousDataVolumeGuardAndRecreateEntrypointInheritance(t *testing.T) {
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	anonVol := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"

	// 1. Anonymous 64-hex volume on /data must be refused BEFORE stopping old container.
	stopped := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+oldID+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     oldID,
				"Name":   "/kurakeep",
				"Config": map[string]any{"Image": "ghcr.io/agonie0v0/kurakeep:latest"},
				"Mounts": []map[string]any{
					{
						"Type":        "volume",
						"Name":        anonVol,
						"Source":      "/var/lib/docker/volumes/" + anonVol + "/_data",
						"Destination": "/data",
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+oldID+"/stop":
			stopped = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	err := RunSelfUpdateHelper(context.Background(), HelperOptions{
		TargetID:    oldID,
		TargetName:  "kurakeep",
		NewImage:    "ghcr.io/agonie0v0/kurakeep:latest",
		Client:      dc,
		SettleDelay: 2 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "匿名卷") {
		t.Fatalf("expected anonymous volume data-loss guard error, got %v", err)
	}
	if stopped {
		t.Fatal("must refuse self-update BEFORE stopping old container when /data is an anonymous volume")
	}

	// 2. Named volume must pass validatePersistentDataMount.
	namedInspect := &ContainerInspectRaw{
		ID: oldID,
		Mounts: []struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
		}{
			{Type: "volume", Name: "kurakeep_prod_data", Source: "/var/lib/docker/volumes/kurakeep_prod_data/_data", Destination: "/data"},
		},
	}
	if err := validatePersistentDataMount(namedInspect); err != nil {
		t.Fatalf("expected named volume to be accepted, got %v", err)
	}

	// 3. buildRecreatePayloadWithOldImage strips old image default Entrypoint/WorkingDir while preserving custom ones & SecurityOpt/GroupAdd.
	oldImgCfg := map[string]any{
		"Entrypoint": []any{"/legacy/kurakeep"},
		"WorkingDir": "/legacy",
	}
	defaultInspect := &ContainerInspectRaw{
		ID: oldID,
		Config: map[string]any{
			"Entrypoint": []any{"/legacy/kurakeep"},
			"WorkingDir": "/legacy",
			"Env":        []any{"TZ=Asia/Shanghai"},
		},
		HostConfig: map[string]any{
			"SecurityOpt": []any{"apparmor=unconfined"},
			"GroupAdd":    []any{"999"},
		},
	}
	defPayload, _ := buildRecreatePayloadWithOldImage(defaultInspect, oldImgCfg, "ghcr.io/agonie0v0/kurakeep:v2")
	if _, hasEP := defPayload["Entrypoint"]; hasEP {
		t.Fatalf("expected uncustomized old image Entrypoint to be stripped, got %v", defPayload["Entrypoint"])
	}
	if _, hasWD := defPayload["WorkingDir"]; hasWD {
		t.Fatalf("expected uncustomized old image WorkingDir to be stripped, got %v", defPayload["WorkingDir"])
	}
	hc, _ := defPayload["HostConfig"].(map[string]any)
	if sec, _ := toStringSliceAny(hc["SecurityOpt"]); len(sec) != 1 || sec[0] != "apparmor=unconfined" {
		t.Fatalf("expected HostConfig.SecurityOpt inherited, got %v", hc["SecurityOpt"])
	}
	if grp, _ := toStringSliceAny(hc["GroupAdd"]); len(grp) != 1 || grp[0] != "999" {
		t.Fatalf("expected HostConfig.GroupAdd inherited, got %v", hc["GroupAdd"])
	}

	customInspect := &ContainerInspectRaw{
		ID: oldID,
		Config: map[string]any{
			"Entrypoint": []any{"/custom/wrapper.sh", "/usr/local/bin/kurakeep"},
			"WorkingDir": "/srv/custom",
		},
	}
	custPayload, _ := buildRecreatePayloadWithOldImage(customInspect, oldImgCfg, "ghcr.io/agonie0v0/kurakeep:v2")
	if ep, _ := toStringSliceAny(custPayload["Entrypoint"]); len(ep) != 2 || ep[0] != "/custom/wrapper.sh" {
		t.Fatalf("expected customized Entrypoint preserved, got %v", custPayload["Entrypoint"])
	}
	if custPayload["WorkingDir"] != "/srv/custom" {
		t.Fatalf("expected customized WorkingDir preserved, got %v", custPayload["WorkingDir"])
	}
}

func TestManagerResetsStuckRestartingAndMountinfoCandidates(t *testing.T) {
	// 1. mountinfo scanning prioritizes /containers/<64hex>/ even after >4 overlay2/volume 64-hex hashes.
	realID := "9999888877776666555544443333222211110000aaaabbbbccccddddeeeeffff"
	noise := []string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
		"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	}
	var mountLines strings.Builder
	for i, h := range noise {
		fmt.Fprintf(&mountLines, "%d 1 0:40 / /data rw - ext4 /var/lib/docker/volumes/%s/_data rw\n", 100+i, h)
	}
	fmt.Fprintf(&mountLines, "200 1 0:41 /containers/%s/resolv.conf /etc/resolv.conf rw - ext4 /dev/sda1 rw\n", realID)

	cands := parseContainerCandidatesFromProc("", "", "0::/\n", mountLines.String(), "custom-host")
	if len(cands) == 0 || cands[0] != realID {
		t.Fatalf("expected /containers/<64hex>/ match %q first, got %v", realID, cands)
	}

	// 2. Manager resets stuck "restarting" to "failed" if helper exits without stopping current container.
	oldID := "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"Version": "26.0.0"})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/"+oldID+"/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":         oldID,
				"Name":       "/kurakeep",
				"Image":      "sha256:oldimage",
				"Config":     map[string]any{"Image": "ghcr.io/agonie0v0/kurakeep:latest"},
				"HostConfig": map[string]any{"Binds": []string{"/host/data:/data"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/images/create":
			_, _ = w.Write([]byte(`{"id":"l1","status":"Pull complete","progressDetail":{"current":10,"total":10}}` + "\n"))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/images/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:newimage"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "helper-crashed"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/helper-crashed/start":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/helper-crashed/json":
			// Simulate helper exited with error before stopping old container.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": "helper-crashed",
				"State": map[string]any{
					"Running":  false,
					"ExitCode": 1,
					"Error":    "permission denied on docker.sock",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dc := NewHTTPDockerClient(srv.URL, srv.Client())
	mgr := NewManager(WithDockerClient(dc), WithEnvOverride(true, oldID))
	mgr.helperWatchDelay = 20 * time.Millisecond
	mgr.helperWatchPoll = 10 * time.Millisecond
	mgr.helperWatchTimeout = 200 * time.Millisecond

	if _, err := mgr.StartUpdate(context.Background(), false); err != nil {
		t.Fatalf("StartUpdate failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.State().Status == "failed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if mgr.State().Status != "failed" || !strings.Contains(mgr.State().Error, "异常退出") {
		t.Fatalf("expected stuck restarting state reset to failed, got %+v", mgr.State())
	}
}

func TestCheckGitHubSemverComparisonLocalDockerBuild(t *testing.T) {
	var releaseTag = "v1.0.3"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/commits"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"sha":      "abcdef1234567890abcdef1234567890abcdef12",
					"html_url": "https://github.com/Agonie0v0/kurakeep/commit/abcdef1",
					"commit": map[string]any{
						"message": "chore: release v1.0.3",
						"author":  map[string]any{"date": "2026-12-12T00:00:00Z"},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/releases/latest"):
			if releaseTag == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": releaseTag,
				"name":     releaseTag,
				"html_url": "https://github.com/Agonie0v0/kurakeep/releases/tag/" + releaseTag,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	dockerEnv := EnvStatus{InDocker: true}

	// Same version local Docker build (Commit="none") -> UpdateAvailable=false!
	same := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v1.0.3", Commit: "none", Repo: "Agonie0v0/kurakeep"}, dockerEnv)
	if same.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for local Docker build on same semver v1.0.3, got %+v", same)
	}

	// Newer local Docker build (v1.1.0 > v1.0.3) -> UpdateAvailable=false!
	newer := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v1.1.0", Commit: "none", Repo: "Agonie0v0/kurakeep"}, dockerEnv)
	if newer.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for newer local Docker build v1.1.0, got %+v", newer)
	}

	// Older local Docker build (v1.0.2 < v1.0.3) -> UpdateAvailable=true!
	older := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v1.0.2", Commit: "none", Repo: "Agonie0v0/kurakeep"}, dockerEnv)
	if !older.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=true for older local Docker build v1.0.2 < v1.0.3, got %+v", older)
	}

	// Pre-release local build (v1.0.3-rc.1 < v1.0.3) -> UpdateAvailable=true!
	prerelease := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v1.0.3-rc.1", Commit: "none", Repo: "Agonie0v0/kurakeep"}, dockerEnv)
	if !prerelease.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=true for v1.0.3-rc.1 < v1.0.3, got %+v", prerelease)
	}

	// Repo with no GitHub releases/tags yet + local semver v1.0.3 (Commit="none") -> UpdateAvailable=false!
	releaseTag = ""
	noRel := CheckGitHub(ctx, srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v1.0.3", Commit: "none", Repo: "Agonie0v0/kurakeep"}, dockerEnv)
	if noRel.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false when local Docker has semver v1.0.3 and repo has no newer release, got %+v", noRel)
	}
}

func TestCheckGitHubReleasesListAndChangelog(t *testing.T) {
	const stableSHA = "eb3af3e63963fefd2261e326d13eb4e3093e715b"
	var releasesCalls, latestCalls, tagsCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Agonie0v0/kurakeep/releases":
			releasesCalls++
			if r.URL.Query().Get("per_page") != "15" {
				t.Errorf("expected per_page=15, got %q", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name":     "v2.7.0",
					"name":         "Draft v2.7.0",
					"body":         "should be ignored",
					"published_at": "2026-12-25T10:00:00Z",
					"html_url":     "https://github.com/Agonie0v0/kurakeep/releases/tag/v2.7.0",
					"draft":        true,
					"prerelease":   false,
				},
				{
					"tag_name":     "v2.6.0-rc.1",
					"name":         "KuraKeep v2.6.0-rc.1",
					"body":         "## 预发布说明\n- 实验性功能",
					"published_at": "2026-12-24T10:00:00Z",
					"html_url":     "https://github.com/Agonie0v0/kurakeep/releases/tag/v2.6.0-rc.1",
					"draft":        false,
					"prerelease":   true,
				},
				{
					"tag_name":         "v2.5.1",
					"name":             "KuraKeep v2.5.1",
					"body":             "## 新特性\r\n- 支持版本更新日志\r\n- 优化 115 多端扫码",
					"published_at":     "2026-12-23T08:00:00Z",
					"html_url":         "https://github.com/Agonie0v0/kurakeep/releases/tag/v2.5.1",
					"target_commitish": stableSHA,
					"draft":            false,
					"prerelease":       false,
				},
				{
					"tag_name":     "v2.5.0",
					"name":         "KuraKeep v2.5.0",
					"body":         "## 修复\n- 修复已知问题",
					"published_at": "2026-12-20T08:00:00Z",
					"html_url":     "https://github.com/Agonie0v0/kurakeep/releases/tag/v2.5.0",
					"draft":        false,
					"prerelease":   false,
				},
			})
		case "/repos/Agonie0v0/kurakeep/commits":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"sha":      stableSHA,
				"html_url": "https://github.com/Agonie0v0/kurakeep/commit/eb3af3e",
				"commit": map[string]any{
					"message": "feat: changelog",
					"author":  map[string]any{"date": "2026-12-24T12:00:00Z"},
				},
			}})
		case "/repos/Agonie0v0/kurakeep/releases/latest":
			latestCalls++
			http.NotFound(w, r)
		case "/repos/Agonie0v0/kurakeep/tags":
			tagsCalls++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Versioned build on older v2.5.0 -> detects v2.5.1 (skips draft & prerelease) in 1 single API call.
	res := CheckGitHub(t.Context(), srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v2.5.0", Commit: "0000000"}, EnvStatus{InDocker: true})
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	if !res.UpdateAvailable || res.LatestVersion != "v2.5.1" || res.LatestShortCommit != "eb3af3e" {
		t.Fatalf("unexpected latest version comparison: %+v", res)
	}
	if res.LatestBody != "## 新特性\n- 支持版本更新日志\n- 优化 115 多端扫码" {
		t.Fatalf("unexpected LatestBody: %q", res.LatestBody)
	}
	if len(res.Releases) != 3 {
		t.Fatalf("expected 3 non-draft releases, got %d: %+v", len(res.Releases), res.Releases)
	}
	if res.Releases[0].TagName != "v2.6.0-rc.1" || !res.Releases[0].Prerelease {
		t.Fatalf("expected first release to be prerelease v2.6.0-rc.1, got %+v", res.Releases[0])
	}
	if res.Releases[1].TagName != "v2.5.1" || res.Releases[1].Prerelease || !strings.Contains(res.Releases[1].Body, "支持版本更新日志") {
		t.Fatalf("unexpected second release: %+v", res.Releases[1])
	}
	if releasesCalls != 1 || latestCalls != 0 || tagsCalls != 0 {
		t.Fatalf("expected single /releases API call, got releases=%d latest=%d tags=%d", releasesCalls, latestCalls, tagsCalls)
	}

	// 2. Same version v2.5.1 -> UpdateAvailable=false (prerelease v2.6.0-rc.1 does not trigger update).
	same := CheckGitHub(t.Context(), srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v2.5.1", Commit: stableSHA}, EnvStatus{InDocker: true})
	if same.UpdateAvailable || same.LatestVersion != "v2.5.1" {
		t.Fatalf("expected no update for v2.5.1, got %+v", same)
	}

	// 3. Unversioned dev build -> still populates Releases best-effort alongside Commits.
	dev := CheckGitHub(t.Context(), srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "dev", Commit: "none"}, EnvStatus{InDocker: false})
	if dev.Error != "" || len(dev.Commits) != 1 || len(dev.Releases) != 3 {
		t.Fatalf("expected dev build to include commits and releases, got %+v", dev)
	}
}

func TestCheckGitHubReleasesFallbackToLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Agonie0v0/kurakeep/releases":
			http.NotFound(w, r)
		case "/repos/Agonie0v0/kurakeep/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v2.5.1",
				"name":         "KuraKeep v2.5.1",
				"body":         "## 更新点\n- 兼容回退测试",
				"published_at": "2026-12-23T08:00:00Z",
				"html_url":     "https://github.com/Agonie0v0/kurakeep/releases/tag/v2.5.1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res := CheckGitHub(t.Context(), srv.Client(), srv.URL, "Agonie0v0/kurakeep",
		version.Info{Version: "v2.5.0", Commit: "1111111"}, EnvStatus{InDocker: true})
	if res.Error != "" || !res.UpdateAvailable || res.LatestVersion != "v2.5.1" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	if res.LatestBody != "## 更新点\n- 兼容回退测试" {
		t.Fatalf("unexpected LatestBody on fallback: %q", res.LatestBody)
	}
	if len(res.Releases) != 1 || res.Releases[0].TagName != "v2.5.1" || res.Releases[0].Body != "## 更新点\n- 兼容回退测试" {
		t.Fatalf("expected single ReleaseSummary from /releases/latest fallback, got %+v", res.Releases)
	}
}
