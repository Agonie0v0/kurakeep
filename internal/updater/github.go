package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

	if rel, ok := fetchLatestGitHubRelease(reqCtx, httpClient, base, repo); ok && rel.TagName != "" {
		res.LatestVersion = rel.TagName
		if rel.HTMLURL != "" {
			res.ReleaseURL = rel.HTMLURL
		}
	}

	res.IsDev = !env.InDocker && (current.Commit == "" || current.Commit == "none") && current.Version == "dev"
	if res.IsDev {
		res.UpdateAvailable = false
		return res
	}

	if res.LatestCommit == "" {
		return res
	}

	if current.Commit == "" || current.Commit == "none" {
		if env.InDocker {
			res.UpdateAvailable = true
		}
		return res
	}

	// Same release tag counts as up-to-date even before falling back to commit SHA comparison.
	if res.LatestVersion != "" && current.Version != "dev" && current.Version == res.LatestVersion {
		res.UpdateAvailable = false
		return res
	}

	sameCommit := strings.HasPrefix(strings.ToLower(res.LatestCommit), strings.ToLower(current.Commit)) ||
		strings.HasPrefix(strings.ToLower(current.Commit), strings.ToLower(res.LatestCommit))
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
