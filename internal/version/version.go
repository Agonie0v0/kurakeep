package version

import (
	"runtime"
	"strings"
)

// Build-time metadata populated via -ldflags -X.
var (
	Version   = "v1.0.3"
	Commit    = "none"
	BuildTime = "unknown"
	Repo      = "Agonie0v0/kurakeep"
)

// Info describes the running KuraKeep build metadata.
type Info struct {
	Version     string `json:"version"`
	Commit      string `json:"commit"`
	ShortCommit string `json:"short_commit"`
	BuildTime   string `json:"build_time"`
	Repo        string `json:"repo"`
	GoVersion   string `json:"go_version"`
}

// Current returns the normalized build metadata snapshot.
func Current() Info {
	ver := strings.TrimSpace(Version)
	if ver == "" {
		ver = "v1.0.3"
	}
	commit := strings.TrimSpace(Commit)
	if commit == "" {
		commit = "none"
	}
	short := commit
	if commit != "none" && len(commit) > 7 {
		short = commit[:7]
	}
	buildTime := strings.TrimSpace(BuildTime)
	if buildTime == "" {
		buildTime = "unknown"
	}
	repo := strings.TrimSpace(Repo)
	if repo == "" {
		repo = "Agonie0v0/kurakeep"
	}

	return Info{
		Version:     ver,
		Commit:      commit,
		ShortCommit: short,
		BuildTime:   buildTime,
		Repo:        repo,
		GoVersion:   runtime.Version(),
	}
}
