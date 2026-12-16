package updater

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/version"
)

const (
	defaultDockerSocket = "/var/run/docker.sock"
	defaultFallbackImg  = "ghcr.io/agonie0v0/kurakeep:latest"
)

var (
	// ErrUpdateInProgress is returned when a self-update is already running.
	ErrUpdateInProgress = errors.New("系统更新正在执行中，请勿重复触发")
	// ErrSelfUpdateUnavailable is returned when Docker Socket or self container cannot be accessed.
	ErrSelfUpdateUnavailable = errors.New("当前环境未挂载 Docker Socket 或无法识别当前容器，请使用命令行更新")

	containerIDHexRe   = regexp.MustCompile(`[0-9a-f]{64}`)
	mountContainerIDRe = regexp.MustCompile(`(?i)/containers/([0-9a-f]{64})(?:/|$|\s)`)
	cgroupContainerRe  = regexp.MustCompile(`(?i)(?:/docker/|docker-|containerd-)([0-9a-f]{64})`)
)

// UpdateState represents the real-time self-update lifecycle published via REST and SSE.
type UpdateState struct {
	Status      string `json:"status"` // idle | pulling | recreating | restarting | succeeded | failed
	Percent     int    `json:"percent"`
	Stage       string `json:"stage"`
	Detail      string `json:"detail"`
	TargetImage string `json:"target_image,omitempty"`
	Error       string `json:"error,omitempty"`
	StartedAt   int64  `json:"started_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

// SystemVersionResponse describes local version, environment capabilities, and update state.
type SystemVersionResponse struct {
	Current               version.Info `json:"current"`
	InDocker              bool         `json:"in_docker"`
	DockerSocketAvailable bool         `json:"docker_socket_available"`
	DockerSocketPath      string       `json:"docker_socket_path"`
	CanSelfUpdate         bool         `json:"can_self_update"`
	ContainerName         string       `json:"container_name"`
	CurrentImage          string       `json:"current_image"`
	FFmpegAvailable       bool         `json:"ffmpeg_available"`
	State                 UpdateState  `json:"state"`
}

// DockerClient communicates with the Docker Engine HTTP API over Unix socket (or custom baseURL for tests).
type DockerClient struct {
	sockPath   string
	baseURL    string
	httpClient *http.Client
}

// NewDockerClient constructs a DockerClient using unix socket sockPath when baseURL is empty.
func NewDockerClient(sockPath string) *DockerClient {
	sock := strings.TrimSpace(sockPath)
	if sock == "" {
		sock = envOrDefault("KURAKEEP_DOCKER_SOCK", defaultDockerSocket)
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sock)
		},
	}
	return &DockerClient{
		sockPath:   sock,
		baseURL:    "http://docker",
		httpClient: &http.Client{Transport: tr},
	}
}

// NewHTTPDockerClient constructs a DockerClient targeting an explicit HTTP base URL (primarily for tests).
func NewHTTPDockerClient(baseURL string, httpClient *http.Client) *DockerClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &DockerClient{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		httpClient: httpClient,
	}
}

// SocketPath returns the configured Docker Unix socket path.
func (c *DockerClient) SocketPath() string {
	return c.sockPath
}

func (c *DockerClient) doRequest(ctx context.Context, method, pathWithQuery string, body any) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	endpoint := c.baseURL + pathWithQuery
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.httpClient.Do(req)
}

func decodeDockerError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var msg struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &msg) == nil && strings.TrimSpace(msg.Message) != "" {
		return fmt.Errorf("Docker API HTTP %d: %s", resp.StatusCode, msg.Message)
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed != "" {
		return fmt.Errorf("Docker API HTTP %d: %s", resp.StatusCode, trimmed)
	}
	return fmt.Errorf("Docker API HTTP %d", resp.StatusCode)
}

// Ping checks Docker Engine availability via GET /version.
func (c *DockerClient) Ping(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	resp, err := c.doRequest(pctx, http.MethodGet, "/version", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("docker /version HTTP %d", resp.StatusCode)
	}
	return nil
}

// ContainerInspectRaw captures raw container inspect JSON plus common fields.
type ContainerInspectRaw struct {
	ID              string         `json:"Id"`
	Name            string         `json:"Name"`
	Image           string         `json:"Image"`
	Raw             map[string]any `json:"-"`
	Config          map[string]any `json:"Config"`
	HostConfig      map[string]any `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]map[string]any `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	State struct {
		Status     string `json:"Status"`
		Running    bool   `json:"Running"`
		Restarting bool   `json:"Restarting"`
		ExitCode   int    `json:"ExitCode"`
		StartedAt  string `json:"StartedAt"`
		Error      string `json:"Error"`
	} `json:"State"`
}

// InspectContainer retrieves complete Docker container metadata.
func (c *DockerClient) InspectContainer(ctx context.Context, idOrName string) (*ContainerInspectRaw, error) {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.doRequest(pctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, decodeDockerError(resp)
	}
	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var out ContainerInspectRaw
	if err := json.Unmarshal(rawBytes, &out); err != nil {
		return nil, err
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rawBytes, &rawMap); err == nil {
		out.Raw = rawMap
	}
	return &out, nil
}

type imageInspect struct {
	ID     string         `json:"Id"`
	Config map[string]any `json:"Config"`
}

// InspectImage returns the local Docker image ID (digest/sha256) for ref.
func (c *DockerClient) InspectImage(ctx context.Context, ref string) (string, error) {
	id, _, err := c.inspectImageDetail(ctx, ref)
	return id, err
}

func (c *DockerClient) inspectImageDetail(ctx context.Context, ref string) (string, map[string]any, error) {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.doRequest(pctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, decodeDockerError(resp)
	}
	var img imageInspect
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&img); err != nil {
		return "", nil, err
	}
	return img.ID, img.Config, nil
}

type pullProgressLine struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	Progress       string `json:"progress"`
	Error          string `json:"error"`
	ErrorDetail    *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
	ProgressDetail struct {
		Current int64 `json:"current"`
		Total   int64 `json:"total"`
	} `json:"progressDetail"`
}

// PullImage pulls repo:tag via POST /images/create and reports byte-weighted progress (5-90%).
func (c *DockerClient) PullImage(ctx context.Context, repo, tag string, onProgress func(percent int, detail string)) error {
	q := url.Values{}
	q.Set("fromImage", repo)
	if tag != "" {
		q.Set("tag", tag)
	}
	resp, err := c.doRequest(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}

	type layerState struct {
		current int64
		total   int64
		done    bool
	}
	layers := make(map[string]*layerState)
	lastPct := 5

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev pullProgressLine
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Error != "" {
			return errors.New(ev.Error)
		}
		if ev.ErrorDetail != nil && ev.ErrorDetail.Message != "" {
			return errors.New(ev.ErrorDetail.Message)
		}

		if ev.ID != "" {
			ls, ok := layers[ev.ID]
			if !ok {
				ls = &layerState{}
				layers[ev.ID] = ls
			}
			if ev.ProgressDetail.Total > ls.total {
				ls.total = ev.ProgressDetail.Total
			}
			if ev.ProgressDetail.Current > ls.current {
				ls.current = ev.ProgressDetail.Current
			}
			if ls.total > 0 && ls.current > ls.total {
				ls.current = ls.total
			}
			lower := strings.ToLower(ev.Status)
			if strings.Contains(lower, "pull complete") || strings.Contains(lower, "already exists") {
				ls.done = true
				if ls.total > 0 {
					ls.current = ls.total
				}
			}
		}

		var totalBytes, curBytes int64
		doneCount := 0
		for _, ls := range layers {
			if ls.total > 0 {
				totalBytes += ls.total
				curBytes += ls.current
			}
			if ls.done {
				doneCount++
			}
		}

		pct := lastPct
		if totalBytes > 0 {
			p := 5 + int((curBytes*85)/totalBytes)
			if p > pct {
				pct = p
			}
		} else if len(layers) > 0 {
			p := 5 + (doneCount*85)/len(layers)
			if p > pct {
				pct = p
			}
		}
		if pct > 90 {
			pct = 90
		}
		lastPct = pct

		if onProgress != nil {
			detail := strings.TrimSpace(ev.Status)
			if ev.ID != "" {
				detail = fmt.Sprintf("%s (%s)", detail, ev.ID)
			}
			onProgress(pct, detail)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if onProgress != nil {
		onProgress(90, "镜像层下载与校验完成")
	}
	return nil
}

// CreateContainer calls POST /containers/create and returns the created container ID.
func (c *DockerClient) CreateContainer(ctx context.Context, name string, payload map[string]any) (string, error) {
	path := "/containers/create"
	if strings.TrimSpace(name) != "" {
		path += "?name=" + url.QueryEscape(strings.TrimSpace(name))
	}
	resp, err := c.doRequest(ctx, http.MethodPost, path, payload)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", decodeDockerError(resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("Docker 未返回新容器 ID")
	}
	return out.ID, nil
}

// StartContainer starts an existing container by ID.
func (c *DockerClient) StartContainer(ctx context.Context, id string) error {
	resp, err := c.doRequest(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}
	return nil
}

// StopContainer gracefully stops a container with timeoutSec grace period.
func (c *DockerClient) StopContainer(ctx context.Context, id string, timeoutSec int) error {
	path := fmt.Sprintf("/containers/%s/stop?t=%d", url.PathEscape(id), max(1, timeoutSec))
	resp, err := c.doRequest(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}
	return nil
}

// RenameContainer renames a container.
func (c *DockerClient) RenameContainer(ctx context.Context, id, newName string) error {
	path := fmt.Sprintf("/containers/%s/rename?name=%s", url.PathEscape(id), url.QueryEscape(newName))
	resp, err := c.doRequest(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}
	return nil
}

// RemoveContainer removes a container, optionally forcing removal.
func (c *DockerClient) RemoveContainer(ctx context.Context, id string, force bool) error {
	path := fmt.Sprintf("/containers/%s?force=%t", url.PathEscape(id), force)
	resp, err := c.doRequest(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}
	return nil
}

// ConnectNetwork attaches container to networkName with optional endpoint config.
func (c *DockerClient) ConnectNetwork(ctx context.Context, networkName string, payload map[string]any) error {
	path := fmt.Sprintf("/networks/%s/connect", url.PathEscape(networkName))
	resp, err := c.doRequest(ctx, http.MethodPost, path, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeDockerError(resp)
	}
	return nil
}

// SplitImageRef splits a Docker image reference into repository and tag (default "latest").
func SplitImageRef(ref string) (repo string, tag string) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return SplitImageRef(defaultFallbackImg)
	}
	if at := strings.IndexByte(trimmed, '@'); at >= 0 {
		trimmed = trimmed[:at]
	}
	lastColon := strings.LastIndexByte(trimmed, ':')
	lastSlash := strings.LastIndexByte(trimmed, '/')
	if lastColon > lastSlash {
		repo = trimmed[:lastColon]
		tag = trimmed[lastColon+1:]
	} else {
		repo = trimmed
		tag = "latest"
	}
	if repo == "" {
		repo = "ghcr.io/agonie0v0/kurakeep"
	}
	if tag == "" {
		tag = "latest"
	}
	return repo, tag
}

// ManagerOption configures an updater Manager.
type ManagerOption func(*Manager)

// WithDockerClient injects a custom DockerClient (e.g. HTTP mock for unit tests).
func WithDockerClient(dc *DockerClient) ManagerOption {
	return func(m *Manager) {
		if dc != nil {
			m.docker = dc
		}
	}
}

// WithGitHubClient injects a custom HTTP client and base URL for GitHub checks.
func WithGitHubClient(baseURL string, client *http.Client) ManagerOption {
	return func(m *Manager) {
		if baseURL != "" {
			m.githubBaseURL = baseURL
		}
		if client != nil {
			m.githubClient = client
		}
	}
}

// WithProgressCallback registers a listener invoked whenever UpdateState changes.
func WithProgressCallback(fn func(UpdateState)) ManagerOption {
	return func(m *Manager) {
		m.onProgress = fn
	}
}

// WithFFmpegChecker sets a function returning whether ffmpeg is installed locally.
func WithFFmpegChecker(fn func() bool) ManagerOption {
	return func(m *Manager) {
		m.ffmpegAvailable = fn
	}
}

// WithEnvOverride overrides container detection for deterministic unit tests.
func WithEnvOverride(inDocker bool, containerID string) ManagerOption {
	return func(m *Manager) {
		m.forceInDocker = &inDocker
		m.overrideContainerID = containerID
	}
}

// Manager coordinates GitHub version checks and Docker socket self-updates.
type Manager struct {
	docker              *DockerClient
	githubBaseURL       string
	githubClient        *http.Client
	onProgress          func(UpdateState)
	ffmpegAvailable     func() bool
	forceInDocker       *bool
	overrideContainerID string
	helperWatchDelay    time.Duration
	helperWatchPoll     time.Duration
	helperWatchTimeout  time.Duration

	mu          sync.Mutex
	cachedCheck *CheckResult
	cachedAt    time.Time
	state       UpdateState
}

// NewManager creates a self-update Manager using default Docker socket and GitHub settings.
func NewManager(opts ...ManagerOption) *Manager {
	sock := envOrDefault("KURAKEEP_DOCKER_SOCK", defaultDockerSocket)
	m := &Manager{
		docker:             NewDockerClient(sock),
		githubBaseURL:      defaultGitHubAPIBase,
		githubClient:       &http.Client{Timeout: githubCheckTimeout},
		helperWatchDelay:   2 * time.Second,
		helperWatchPoll:    1500 * time.Millisecond,
		helperWatchTimeout: 2 * time.Minute,
		state: UpdateState{
			Status: "idle",
			Stage:  "就绪",
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// SetProgressCallback updates the callback notified on every UpdateState transition.
func (m *Manager) SetProgressCallback(fn func(UpdateState)) {
	m.mu.Lock()
	m.onProgress = fn
	m.mu.Unlock()
}

// State returns a snapshot of the current UpdateState.
func (m *Manager) State() UpdateState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// VersionStatus returns current build metadata and local Docker/ffmpeg readiness without calling GitHub.
func (m *Manager) VersionStatus(ctx context.Context) SystemVersionResponse {
	env := m.detectEnv(ctx)
	return SystemVersionResponse{
		Current:               version.Current(),
		InDocker:              env.InDocker,
		DockerSocketAvailable: env.DockerSocketAvailable,
		DockerSocketPath:      env.DockerSocketPath,
		CanSelfUpdate:         env.CanSelfUpdate,
		ContainerName:         env.ContainerName,
		CurrentImage:          env.CurrentImage,
		FFmpegAvailable:       env.FFmpegAvailable,
		State:                 m.State(),
	}
}

// Check returns cached or fresh GitHub version comparison results combined with live runtime env flags.
func (m *Manager) Check(ctx context.Context, force bool) CheckResult {
	env := m.detectEnv(ctx)

	m.mu.Lock()
	if !force && m.cachedCheck != nil && time.Since(m.cachedAt) < updateCheckCacheTTL && m.cachedCheck.Error == "" {
		res := *m.cachedCheck
		m.mu.Unlock()
		res.InDocker = env.InDocker
		res.DockerSocketAvailable = env.DockerSocketAvailable
		res.DockerSocketPath = env.DockerSocketPath
		res.CanSelfUpdate = env.CanSelfUpdate
		res.ContainerName = env.ContainerName
		res.CurrentImage = env.CurrentImage
		res.FFmpegAvailable = env.FFmpegAvailable
		return res
	}
	m.mu.Unlock()

	cur := version.Current()
	res := CheckGitHub(ctx, m.githubClient, m.githubBaseURL, cur.Repo, cur, env)

	m.mu.Lock()
	if res.Error == "" {
		copied := res
		m.cachedCheck = &copied
		m.cachedAt = time.Now()
	}
	m.mu.Unlock()
	return res
}

// StartUpdate validates permissions, starts async image pull + helper launch, and returns initial UpdateState.
func (m *Manager) StartUpdate(ctx context.Context, force bool) (UpdateState, error) {
	m.mu.Lock()
	switch m.state.Status {
	case "pulling", "recreating", "restarting":
		st := m.state
		m.mu.Unlock()
		return st, ErrUpdateInProgress
	}
	m.mu.Unlock()

	env := m.detectEnv(ctx)
	if !env.CanSelfUpdate || env.ContainerID == "" {
		return m.State(), ErrSelfUpdateUnavailable
	}

	targetImage := strings.TrimSpace(os.Getenv("KURAKEEP_UPDATE_IMAGE"))
	if targetImage == "" {
		targetImage = strings.TrimSpace(env.CurrentImage)
	}
	if targetImage == "" {
		targetImage = defaultFallbackImg
	}

	now := time.Now().Unix()
	initState := UpdateState{
		Status:      "pulling",
		Percent:     2,
		Stage:       "准备拉取镜像",
		Detail:      targetImage,
		TargetImage: targetImage,
		StartedAt:   now,
		UpdatedAt:   now,
	}
	m.setState(initState)

	go m.runUpdate(context.Background(), env, targetImage, force)
	return initState, nil
}

func (m *Manager) runUpdate(ctx context.Context, env EnvStatus, targetImage string, force bool) {
	fail := func(msg string) {
		st := m.State()
		st.Status = "failed"
		st.Stage = "更新失败"
		st.Error = msg
		st.Detail = msg
		st.UpdatedAt = time.Now().Unix()
		m.setState(st)
	}

	inspect, err := m.docker.InspectContainer(ctx, env.ContainerID)
	if err != nil {
		fail("读取当前容器配置失败: " + err.Error())
		return
	}
	if err := validatePersistentDataMount(inspect); err != nil {
		fail(err.Error())
		return
	}

	repo, tag := SplitImageRef(targetImage)
	lastEmit := time.Time{}
	err = m.docker.PullImage(ctx, repo, tag, func(pct int, detail string) {
		now := time.Now()
		if pct < 90 && !lastEmit.IsZero() && now.Sub(lastEmit) < 350*time.Millisecond {
			return
		}
		lastEmit = now
		st := m.State()
		st.Status = "pulling"
		st.Percent = pct
		st.Stage = "正在拉取最新镜像"
		st.Detail = detail
		st.UpdatedAt = now.Unix()
		m.setState(st)
	})
	if err != nil {
		fail("拉取镜像失败: " + err.Error())
		return
	}

	newImageID, err := m.docker.InspectImage(ctx, targetImage)
	if err == nil && !force && newImageID != "" && inspect.Image != "" && newImageID == inspect.Image {
		st := m.State()
		st.Status = "succeeded"
		st.Percent = 100
		st.Stage = "镜像未变化，已跳过重启"
		st.Detail = fmt.Sprintf("拉取的 %s 与当前镜像一致。若有更高版本，请检查是否固定了镜像标签，或等待镜像源同步。", targetImage)
		st.UpdatedAt = time.Now().Unix()
		m.setState(st)
		return
	}

	st := m.State()
	st.Status = "recreating"
	st.Percent = 93
	st.Stage = "启动自更新辅助容器"
	st.Detail = "准备平滑停止旧容器并使用原配置重建新容器"
	st.UpdatedAt = time.Now().Unix()
	m.setState(st)

	targetName := strings.TrimPrefix(inspect.Name, "/")
	if targetName == "" {
		targetName = "kurakeep"
	}

	sockInContainer := m.docker.SocketPath()
	if sockInContainer == "" {
		sockInContainer = defaultDockerSocket
	}
	hostSock := sockInContainer
	for _, mt := range inspect.Mounts {
		if mt.Destination == sockInContainer && strings.TrimSpace(mt.Source) != "" {
			hostSock = mt.Source
			break
		}
	}

	helperHostConfig := map[string]any{
		"AutoRemove": true,
		"Binds":      []string{hostSock + ":" + sockInContainer},
	}
	if inspect.HostConfig != nil {
		if secOpt, ok := inspect.HostConfig["SecurityOpt"]; ok && nonEmptySliceAny(secOpt) {
			helperHostConfig["SecurityOpt"] = deepCloneValue(secOpt)
		}
		if groupAdd, ok := inspect.HostConfig["GroupAdd"]; ok && nonEmptySliceAny(groupAdd) {
			helperHostConfig["GroupAdd"] = deepCloneValue(groupAdd)
		}
	}

	helperPayload := map[string]any{
		"Image": targetImage,
		"Entrypoint": []string{
			"/usr/local/bin/kurakeep",
		},
		"Cmd": []string{
			"--self-update-helper",
			"--target-id", inspect.ID,
			"--target-name", targetName,
			"--new-image", targetImage,
			"--docker-sock", sockInContainer,
		},
		"HostConfig": helperHostConfig,
	}

	helperName := fmt.Sprintf("kurakeep-updater-%d", time.Now().Unix())
	helperID, err := m.docker.CreateContainer(ctx, helperName, helperPayload)
	if err != nil {
		fail("创建更新辅助容器失败: " + err.Error())
		return
	}
	if err := m.docker.StartContainer(ctx, helperID); err != nil {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = m.docker.RemoveContainer(cleanCtx, helperID, true)
		cleanCancel()
		fail("启动更新辅助容器失败: " + err.Error())
		return
	}

	st = m.State()
	st.Status = "restarting"
	st.Percent = 98
	st.Stage = "正在切换新容器"
	st.Detail = "旧容器即将重启并切换至新版，完成后页面将自动重连"
	st.UpdatedAt = time.Now().Unix()
	m.setState(st)

	m.watchHelperLifecycle(ctx, helperID, fail)
}

func (m *Manager) watchHelperLifecycle(ctx context.Context, helperID string, fail func(string)) {
	delay := m.helperWatchDelay
	if delay <= 0 {
		delay = 2 * time.Second
	}
	poll := m.helperWatchPoll
	if poll <= 0 {
		poll = 1500 * time.Millisecond
	}
	timeout := m.helperWatchTimeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}

	deadline := time.Now().Add(timeout)
	select {
	case <-ctx.Done():
		return
	case <-time.After(delay):
	}

	for {
		if m.State().Status != "restarting" {
			return
		}
		hInspect, err := m.docker.InspectContainer(ctx, helperID)
		if err == nil && hInspect != nil {
			if !hInspect.State.Running && !hInspect.State.Restarting {
				detail := strings.TrimSpace(hInspect.State.Error)
				if detail != "" {
					fail(fmt.Sprintf("更新辅助容器异常退出 (code=%d: %s)，当前容器未完成切换", hInspect.State.ExitCode, detail))
				} else {
					fail(fmt.Sprintf("更新辅助容器异常退出 (code=%d)，当前容器未完成切换", hInspect.State.ExitCode))
				}
				return
			}
		} else if err != nil && isDockerHTTPNotFound(err) {
			fail("更新辅助容器已退出且未停止当前容器，自更新未生效，请检查容器权限或日志")
			return
		}

		if !time.Now().Before(deadline) {
			cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = m.docker.RemoveContainer(cleanCtx, helperID, true)
			cleanCancel()
			fail("等待更新辅助容器切换超时，已自动重置更新状态")
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
}

func isDockerHTTPNotFound(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "Docker API HTTP 404")
}

func nonEmptySliceAny(v any) bool {
	switch s := v.(type) {
	case []string:
		return len(s) > 0
	case []any:
		return len(s) > 0
	default:
		return false
	}
}

func deepCloneValue(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

func (m *Manager) setState(st UpdateState) {
	m.mu.Lock()
	m.state = st
	if st.Status == "succeeded" {
		m.cachedCheck = nil
	}
	cb := m.onProgress
	m.mu.Unlock()

	if cb != nil {
		cb(st)
	}
}

func (m *Manager) detectEnv(ctx context.Context) EnvStatus {
	inDocker := isRunningInDocker()
	if m.forceInDocker != nil {
		inDocker = *m.forceInDocker
	}

	sockPath := m.docker.SocketPath()
	if sockPath == "" {
		sockPath = defaultDockerSocket
	}

	ffmpegOK := false
	if m.ffmpegAvailable != nil {
		ffmpegOK = m.ffmpegAvailable()
	}

	env := EnvStatus{
		InDocker:         inDocker,
		DockerSocketPath: sockPath,
		FFmpegAvailable:  ffmpegOK,
	}

	if err := m.docker.Ping(ctx); err != nil {
		return env
	}
	env.DockerSocketAvailable = true

	if !inDocker {
		return env
	}

	for _, cand := range detectContainerCandidates(m.overrideContainerID) {
		inspect, err := m.docker.InspectContainer(ctx, cand)
		if err != nil || inspect == nil {
			continue
		}
		env.ContainerID = inspect.ID
		env.ContainerName = strings.TrimPrefix(inspect.Name, "/")
		if inspect.Config != nil {
			if img, ok := inspect.Config["Image"].(string); ok {
				env.CurrentImage = img
			}
		}
		env.CanSelfUpdate = env.ContainerID != ""
		break
	}
	return env
}

func isRunningInDocker() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	for _, p := range []string{"/proc/self/cgroup", "/proc/self/mountinfo"} {
		b, err := os.ReadFile(p)
		if err == nil && (strings.Contains(string(b), "docker") || strings.Contains(string(b), "containerd")) {
			return true
		}
	}
	return false
}

func detectContainerCandidates(override string) []string {
	var cgroupStr, mountinfoStr, hostname string
	if b, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		cgroupStr = string(b)
	}
	if b, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		mountinfoStr = string(b)
	}
	if hn, err := os.Hostname(); err == nil {
		hostname = hn
	}
	return parseContainerCandidatesFromProc(
		override,
		os.Getenv("KURAKEEP_CONTAINER_ID"),
		cgroupStr,
		mountinfoStr,
		hostname,
	)
}

func parseContainerCandidatesFromProc(override, envID, cgroupData, mountinfoData, hostname string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	add(override)
	add(envID)

	// 1. High-confidence container paths in mountinfo (/containers/<64hex>/) and cgroup scopes.
	for _, sub := range mountContainerIDRe.FindAllStringSubmatch(mountinfoData, -1) {
		if len(sub) > 1 {
			add(strings.ToLower(sub[1]))
		}
	}
	for _, sub := range mountContainerIDRe.FindAllStringSubmatch(cgroupData, -1) {
		if len(sub) > 1 {
			add(strings.ToLower(sub[1]))
		}
	}
	for _, sub := range cgroupContainerRe.FindAllStringSubmatch(cgroupData, -1) {
		if len(sub) > 1 {
			add(strings.ToLower(sub[1]))
		}
	}

	// 2. Generic 64-hex fallback across cgroup and mountinfo, plus container hostname.
	for _, match := range containerIDHexRe.FindAllString(strings.ToLower(cgroupData), -1) {
		add(match)
	}
	for _, match := range containerIDHexRe.FindAllString(strings.ToLower(mountinfoData), -1) {
		add(match)
	}
	add(hostname)
	return out
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
