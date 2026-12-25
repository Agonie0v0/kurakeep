package updater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// ReleaseSummary represents a published GitHub release shown in the changelog.
type ReleaseSummary struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	URL         string `json:"url"`
	Prerelease  bool   `json:"prerelease,omitempty"`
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
	Current               version.Info     `json:"current"`
	LatestVersion         string           `json:"latest_version"`
	LatestCommit          string           `json:"latest_commit"`
	LatestShortCommit     string           `json:"latest_short_commit"`
	LatestMessage         string           `json:"latest_message"`
	LatestBody            string           `json:"latest_body,omitempty"`
	LatestDate            string           `json:"latest_date"`
	ReleaseURL            string           `json:"release_url"`
	Commits               []CommitSummary  `json:"commits"`
	Releases              []ReleaseSummary `json:"releases"`
	UpdateAvailable       bool             `json:"update_available"`
	IsDev                 bool             `json:"is_dev"`
	InDocker              bool             `json:"in_docker"`
	DockerSocketAvailable bool             `json:"docker_socket_available"`
	DockerSocketPath      string           `json:"docker_socket_path"`
	CanSelfUpdate         bool             `json:"can_self_update"`
	ContainerName         string           `json:"container_name"`
	CurrentImage          string           `json:"current_image"`
	FFmpegAvailable       bool             `json:"ffmpeg_available"`
	UpdateCommand         string           `json:"update_command"`
	CheckedAt             int64            `json:"checked_at"`
	Error                 string           `json:"error,omitempty"`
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
	TagName         string `json:"tag_name"`
	Name            string `json:"name"`
	Body            string `json:"body"`
	HTMLURL         string `json:"html_url"`
	PublishedAt     string `json:"published_at"`
	TargetCommitish string `json:"target_commitish"`
	Draft           bool   `json:"draft"`
	Prerelease      bool   `json:"prerelease"`
}

// CheckGitHub compares versioned builds with published versions. Only unversioned
// builds track main, which can include changes without a corresponding image.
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
		Releases:              []ReleaseSummary{},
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

	commit := strings.TrimSpace(current.Commit)
	noCommit := commit == "" || strings.EqualFold(commit, "none")
	res.IsDev = !env.InDocker && noCommit

	if local, ok := parseSemver(current.Version); ok {
		var (
			release  githubReleaseResp
			remote   semverVersion
			hasValid bool
		)
		if rel, ver, summaries, found, err := fetchGitHubReleases(reqCtx, httpClient, base, repo); err == nil {
			res.Releases = summaries
			if found {
				release = rel
				remote = ver
				hasValid = true
			}
		}
		if !hasValid {
			var err error
			release, remote, err = latestGitHubVersion(reqCtx, httpClient, base, repo)
			if err != nil {
				res.Error = fmt.Sprintf("检查 GitHub 发布版本失败: %v", err)
				return res
			}
			if len(res.Releases) == 0 && strings.TrimSpace(release.TagName) != "" {
				res.Releases = []ReleaseSummary{releaseToSummary(release, repo)}
			}
		}
		applyReleaseToCheckResult(&res, release, local, remote)
		return res
	}

	commits, err := fetchGitHubCommits(reqCtx, httpClient, base, repo)
	if err != nil {
		res.Error = fmt.Sprintf("检查 GitHub 更新失败: %v", err)
		return res
	}
	if len(commits) == 0 || commits[0].SHA == "" {
		res.Error = "未获取到 main 分支的最新提交"
		return res
	}
	res.Commits = commits
	latest := commits[0]
	res.LatestCommit = latest.SHA
	res.LatestShortCommit = latest.ShortSHA
	res.LatestMessage = latest.Message
	res.LatestDate = latest.Date
	res.LatestVersion = "main@" + latest.ShortSHA
	if latest.URL != "" {
		res.ReleaseURL = latest.URL
	}
	shortLen := min(len(commit), len(latest.SHA))
	sameCommit := strings.EqualFold(commit[:shortLen], latest.SHA[:shortLen])
	res.UpdateAvailable = !res.IsDev && (noCommit || !sameCommit)

	// Best-effort fetch of published releases so dev/unversioned builds can browse version changelogs.
	if _, _, summaries, _, relErr := fetchGitHubReleases(reqCtx, httpClient, base, repo); relErr == nil && len(summaries) > 0 {
		res.Releases = summaries
	}
	return res
}

func applyReleaseToCheckResult(res *CheckResult, release githubReleaseResp, local, remote semverVersion) {
	res.LatestVersion = strings.TrimSpace(release.TagName)
	res.LatestMessage = strings.TrimSpace(release.Name)
	if res.LatestMessage == "" {
		res.LatestMessage = res.LatestVersion
	}
	res.LatestBody = normalizeReleaseBody(release.Body)
	res.LatestDate = strings.TrimSpace(release.PublishedAt)
	if url := strings.TrimSpace(release.HTMLURL); url != "" {
		res.ReleaseURL = url
	}
	// GitHub also accepts a branch name as target_commitish.
	sha := strings.TrimSpace(release.TargetCommitish)
	if len(sha) == 40 {
		if _, err := hex.DecodeString(sha); err == nil {
			res.LatestCommit = sha
			res.LatestShortCommit = sha[:7]
		}
	}
	res.UpdateAvailable = !res.IsDev && compareSemver(local, remote) < 0
}

func normalizeReleaseBody(raw string) string {
	return strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
}

func releaseToSummary(release githubReleaseResp, repo string) ReleaseSummary {
	tag := strings.TrimSpace(release.TagName)
	name := strings.TrimSpace(release.Name)
	if name == "" {
		name = tag
	}
	relURL := strings.TrimSpace(release.HTMLURL)
	if relURL == "" && tag != "" && repo != "" {
		relURL = "https://github.com/" + repo + "/releases/tag/" + tag
	}
	isPre := release.Prerelease
	if v, ok := parseSemver(tag); ok && v.prerelease != "" {
		isPre = true
	}
	return ReleaseSummary{
		TagName:     tag,
		Name:        name,
		Body:        normalizeReleaseBody(release.Body),
		PublishedAt: strings.TrimSpace(release.PublishedAt),
		URL:         relURL,
		Prerelease:  isPre,
	}
}

func fetchGitHubReleases(
	ctx context.Context,
	client *http.Client,
	base, repo string,
) (githubReleaseResp, semverVersion, []ReleaseSummary, bool, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=15", base, repo)
	var raw []githubReleaseResp
	if err := fetchGitHubJSON(ctx, client, endpoint, &raw); err != nil {
		return githubReleaseResp{}, semverVersion{}, []ReleaseSummary{}, false, err
	}

	summaries := make([]ReleaseSummary, 0, len(raw))
	var (
		best    githubReleaseResp
		bestVer semverVersion
		hasBest bool
	)
	for _, rel := range raw {
		if rel.Draft {
			continue
		}
		tag := strings.TrimSpace(rel.TagName)
		if tag == "" {
			continue
		}
		summary := releaseToSummary(rel, repo)
		summaries = append(summaries, summary)

		if summary.Prerelease {
			continue
		}
		v, ok := parseSemver(tag)
		if !ok || v.prerelease != "" {
			continue
		}
		if !hasBest || compareSemver(v, bestVer) > 0 {
			best = rel
			bestVer = v
			hasBest = true
		}
	}
	return best, bestVer, summaries, hasBest, nil
}

var errGitHubNotFound = errors.New("HTTP 404")

func fetchGitHubJSON(ctx context.Context, client *http.Client, endpoint string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KuraKeep-Updater")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errGitHubNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, target)
}

func fetchGitHubCommits(ctx context.Context, client *http.Client, base, repo string) ([]CommitSummary, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/commits?sha=main&per_page=5", base, repo)
	var raw []githubCommitResp
	if err := fetchGitHubJSON(ctx, client, endpoint, &raw); err != nil {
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

func latestGitHubVersion(ctx context.Context, client *http.Client, base, repo string) (githubReleaseResp, semverVersion, error) {
	endpoint := fmt.Sprintf("%s/repos/%s", base, repo)
	var release githubReleaseResp
	err := fetchGitHubJSON(ctx, client, endpoint+"/releases/latest", &release)
	if err != nil && !errors.Is(err, errGitHubNotFound) {
		return githubReleaseResp{}, semverVersion{}, err
	}
	if v, ok := parseSemver(release.TagName); ok {
		return release, v, nil
	}

	// Repositories without a versioned Release can still publish stable tags.
	var tags []struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := fetchGitHubJSON(ctx, client, endpoint+"/tags?per_page=20", &tags); err != nil {
		return githubReleaseResp{}, semverVersion{}, err
	}
	var best githubReleaseResp
	var bestVersion semverVersion
	for _, tag := range tags {
		name := strings.TrimSpace(tag.Name)
		v, ok := parseSemver(name)
		if !ok || v.prerelease != "" {
			continue
		}
		if best.TagName == "" || compareSemver(v, bestVersion) > 0 {
			best = githubReleaseResp{
				TagName:         name,
				TargetCommitish: tag.Commit.SHA,
				HTMLURL:         "https://github.com/" + repo + "/tree/" + name,
			}
			bestVersion = v
		}
	}
	if best.TagName == "" {
		return githubReleaseResp{}, semverVersion{}, errors.New("未找到可比较的发布版本或稳定标签")
	}
	return best, bestVersion, nil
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
