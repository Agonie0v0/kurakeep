package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/version"
)

const (
	defaultGitHubAPIBase = "https://api.github.com"
	githubCheckTimeout   = 12 * time.Second
	updateCheckCacheTTL  = 5 * time.Minute
)

// CommitSummary represents a recent GitHub commit shown in update notes.
type CommitSummary struct {
	SHA      string `json:"sha"`
	ShortSHA string `json:"short_sha"`
	Message  string `json:"message"`
	Date     string `json:"date"`
	URL      string `json:"url"`
}

// EnvStatus describes runtime container and tooling capabilities on the host.
type EnvStatus struct {
	InDocker              bool
	DockerSocketAvailable bool
	DockerSocketPath      string
	CanSelfUpdate         bool
	ContainerID           string
	ContainerName         string
	CurrentImage          string
	FFmpegAvailable       bool
}

// CheckResult holds version comparison, release notes, and self-update availability.
type CheckResult struct {
	Current               version.Info    `json:"current"`
	LatestVersion         string          `json:"latest_version"`
	LatestCommit          string          `json:"latest_commit"`
	LatestShortCommit     string          `json:"latest_short_commit"`
	LatestMessage         string          `json:"latest_message"`
	LatestDate            string          `json:"latest_date"`
	ReleaseURL            string          `json:"release_url"`
	Commits               []CommitSummary `json:"commits"`
	UpdateAvailable       bool            `json:"update_available"`
	IsDev                 bool            `json:"is_dev"`
	InDocker              bool            `json:"in_docker"`
	DockerSocketAvailable bool            `json:"docker_socket_available"`
	DockerSocketPath      string          `json:"docker_socket_path"`
	CanSelfUpdate         bool            `json:"can_self_update"`
	ContainerName         string          `json:"container_name"`
	CurrentImage          string          `json:"current_image"`
	FFmpegAvailable       bool            `json:"ffmpeg_available"`
	UpdateCommand         string          `json:"update_command"`
	CheckedAt             int64           `json:"checked_at"`
	Error                 string          `json:"error,omitempty"`
}

type githubCommitResp struct {
	SHA     string `json:"sha"`
	HTMLURL string `json:"html_url"`
	Commit  struct {
		Message string `json:"message"`
		Author  struct {
			Date string `json:"date"`
		} `json:"author"`
		Committer struct {
			Date string `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

type githubReleaseResp struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
	HTMLURL string `json:"html_url"`
}

// CheckGitHub queries GitHub commits and latest release for repo and compares against current build info.
func CheckGitHub(
	ctx context.Context,
	httpClient *http.Client,
	apiBaseURL string,
	repo string,
	current version.Info,
	env EnvStatus,
) CheckResult {
	base := strings.TrimRight(strings.TrimSpace(apiBaseURL), "/")
	if base == "" {
		base = defaultGitHubAPIBase
	}
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = current.Repo
	}
	if repo == "" {
		repo = "Agonie0v0/kurakeep"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: githubCheckTimeout}
	}

	res := CheckResult{
		Current:               current,
		ReleaseURL:            "https://github.com/" + repo,
		Commits:               []CommitSummary{},
		InDocker:              env.InDocker,
		DockerSocketAvailable: env.DockerSocketAvailable,
		DockerSocketPath:      env.DockerSocketPath,
		CanSelfUpdate:         env.CanSelfUpdate,
		ContainerName:         env.ContainerName,
		CurrentImage:          env.CurrentImage,
		FFmpegAvailable:       env.FFmpegAvailable,
		UpdateCommand:         "docker compose pull kurakeep && docker compose up -d kurakeep",
		CheckedAt:             time.Now().Unix(),
	}

	reqCtx, cancel := context.WithTimeout(ctx, githubCheckTimeout)
	defer cancel()

	commits, err := fetchGitHubCommits(reqCtx, httpClient, base, repo)
	if err != nil {
		res.Error = fmt.Sprintf("检查 GitHub 更新失败: %v", err)
		return res
	}
	res.Commits = commits
	if len(commits) > 0 {
		res.LatestCommit = commits[0].SHA
		res.LatestShortCommit = commits[0].ShortSHA
		res.LatestMessage = commits[0].Message
		res.LatestDate = commits[0].Date
		res.LatestVersion = "main@" + commits[0].ShortSHA
		if commits[0].URL != "" {
			res.ReleaseURL = commits[0].URL
		}
	}

	var remoteTag string
	if rel, ok := fetchLatestGitHubRelease(reqCtx, httpClient, base, repo); ok && rel.TagName != "" {
		remoteTag = strings.TrimSpace(rel.TagName)
		res.LatestVersion = remoteTag
		if rel.HTMLURL != "" {
			res.ReleaseURL = rel.HTMLURL
		}
	}

	commit := strings.TrimSpace(current.Commit)
	noCommit := commit == "" || strings.EqualFold(commit, "none")

	res.IsDev = !env.InDocker && noCommit
	if res.IsDev {
		res.UpdateAvailable = false
		return res
	}

	if noCommit {
		if !env.InDocker {
			return res
		}
		curSem, curOK := parseSemver(current.Version)
		if !curOK {
			if res.LatestCommit != "" || remoteTag != "" {
				res.UpdateAvailable = true
			}
			return res
		}
		remoteSem, remoteOK := parseSemver(remoteTag)
		if !remoteOK {
			if tagName, tagSem, ok := fetchLatestGitHubSemverTag(reqCtx, httpClient, base, repo); ok {
				remoteTag = tagName
				remoteSem = tagSem
				remoteOK = true
				if res.LatestVersion == "" || strings.HasPrefix(res.LatestVersion, "main@") {
					res.LatestVersion = tagName
				}
			}
		}
		if remoteOK {
			res.UpdateAvailable = compareSemver(curSem, remoteSem) < 0
			return res
		}
		// Local Docker build on an explicit semantic version without remote release/tag to outrank it.
		res.UpdateAvailable = false
		return res
	}

	if res.LatestCommit == "" {
		if curSem, curOK := parseSemver(current.Version); curOK {
			if remoteSem, remoteOK := parseSemver(remoteTag); remoteOK {
				res.UpdateAvailable = compareSemver(curSem, remoteSem) < 0
			}
		}
		return res
	}

	sameCommit := strings.HasPrefix(strings.ToLower(res.LatestCommit), strings.ToLower(commit)) ||
		strings.HasPrefix(strings.ToLower(commit), strings.ToLower(res.LatestCommit))
	res.UpdateAvailable = !sameCommit
	return res
}

func fetchGitHubCommits(ctx context.Context, client *http.Client, base, repo string) ([]CommitSummary, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/commits?sha=main&per_page=5", base, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KuraKeep-Updater")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var raw []githubCommitResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	out := make([]CommitSummary, 0, len(raw))
	for _, c := range raw {
		sha := strings.TrimSpace(c.SHA)
		short := sha
		if len(short) > 7 {
			short = short[:7]
		}
		msg := strings.TrimSpace(c.Commit.Message)
		if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
			msg = strings.TrimSpace(msg[:nl])
		}
		date := strings.TrimSpace(c.Commit.Author.Date)
		if date == "" {
			date = strings.TrimSpace(c.Commit.Committer.Date)
		}
		out = append(out, CommitSummary{
			SHA:      sha,
			ShortSHA: short,
			Message:  msg,
			Date:     date,
			URL:      strings.TrimSpace(c.HTMLURL),
		})
	}
	return out, nil
}

func fetchLatestGitHubRelease(ctx context.Context, client *http.Client, base, repo string) (githubReleaseResp, bool) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubReleaseResp{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KuraKeep-Updater")

	resp, err := client.Do(req)
	if err != nil {
		return githubReleaseResp{}, false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return githubReleaseResp{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return githubReleaseResp{}, false
	}
	var rel githubReleaseResp
	if err := json.Unmarshal(body, &rel); err != nil {
		return githubReleaseResp{}, false
	}
	return rel, true
}

type githubTagResp struct {
	Name string `json:"name"`
}

func fetchLatestGitHubSemverTag(ctx context.Context, client *http.Client, base, repo string) (string, semverVersion, bool) {
	endpoint := fmt.Sprintf("%s/repos/%s/tags?per_page=20", base, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", semverVersion{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KuraKeep-Updater")

	resp, err := client.Do(req)
	if err != nil {
		return "", semverVersion{}, false
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", semverVersion{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", semverVersion{}, false
	}
	var tags []githubTagResp
	if err := json.Unmarshal(body, &tags); err != nil {
		return "", semverVersion{}, false
	}

	var bestName string
	var bestVer semverVersion
	var found bool
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		ver, ok := parseSemver(name)
		if !ok {
			continue
		}
		if !found || compareSemver(ver, bestVer) > 0 {
			bestName = name
			bestVer = ver
			found = true
		}
	}
	return bestName, bestVer, found
}

type semverVersion struct {
	major      int
	minor      int
	patch      int
	prerelease string
}

func parseSemver(raw string) (semverVersion, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return semverVersion{}, false
	}
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	if s == "" {
		return semverVersion{}, false
	}
	// Strip +build metadata per SemVer 2.0.0.
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
	}
	var pre string
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		pre = s[dash+1:]
		if pre == "" {
			return semverVersion{}, false
		}
		s = s[:dash]
	}

	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semverVersion{}, false
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" {
			return semverVersion{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return semverVersion{}, false
			}
		}
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return semverVersion{}, false
		}
		nums[i] = v
	}
	return semverVersion{
		major:      nums[0],
		minor:      nums[1],
		patch:      nums[2],
		prerelease: pre,
	}, true
}

func compareSemver(a, b semverVersion) int {
	if a.major != b.major {
		if a.major < b.major {
			return -1
		}
		return 1
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	if a.prerelease == b.prerelease {
		return 0
	}
	// Normal release outranks pre-release of the same major.minor.patch.
	if a.prerelease == "" {
		return 1
	}
	if b.prerelease == "" {
		return -1
	}
	return comparePrerelease(a.prerelease, b.prerelease)
}

func comparePrerelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	limit := min(len(pa), len(pb))
	for i := 0; i < limit; i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		switch {
		case errA == nil && errB == nil:
			if na < nb {
				return -1
			}
			return 1
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		default:
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}
