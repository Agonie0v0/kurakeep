package engine

import (
	"regexp"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"golang.org/x/text/unicode/norm"
)

func articleIncomplete(entry storage.Entry, files []storage.Entry) bool {
	partial := func(name string) bool {
		switch filepathExtLower(name) {
		case ".part", ".partial", ".tmp", ".aria2", ".!qb", ".!ut", ".crdownload", ".download", ".xltd":
			return true
		}
		return false
	}
	if partial(entry.Name) {
		return true
	}
	for _, f := range files {
		if partial(f.Name) {
			return true
		}
	}
	return false
}

// A download may contain multiple works. Restrict automatic scrape to a single
// title or a complete set of parts. Small (< MinVideoMB) clips alongside a
// qualifying main video (e.g. BT promo/ad clips) are classified during junk/protected
// file handling instead of blocking the whole item into review.
func articlePlanRisk(cat config.CategoryConfig, cfg config.AppConfig, files, videos []storage.Entry) string {
	if cat.Pipeline != config.PipelineScrape {
		return ""
	}
	if len(videos) == 1 && jav.ParseName(videos[0].Name).Part > 1 {
		return "Article 仅找到后续分段，请核对首段是否已下载"
	}
	if len(videos) > 1 {
		kept, _, _ := selectKeptVideosAndSubs(files, videos, cfg, cat)
		if len(kept) != len(videos) {
			return "Article 包含多部视频或重复分段，请拆分或选择只归档"
		}
		for i, v := range kept {
			if v.part != i+1 {
				return "Article 视频分段不连续，请核对下载是否完整"
			}
		}
	}
	if cat.Scraper == config.ScraperTPDB && (!cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) == "") {
		return "Article 目标分类需要 TPDB，请启用并填写 API Key"
	}
	return ""
}

// Scene releases commonly use a short year, e.g. Studio.24.05.01.Title.
var articleShortDate = regexp.MustCompile(`(?:^|[^0-9])([0-9]{2})[.-]([0-9]{2})[.-]([0-9]{2})(?:[^0-9]|$)`)

func articleReleaseDate(name string) string {
	name = strings.ReplaceAll(norm.NFKC.String(name), "_", "-")
	date, _ := cleaner.ExtractDate(name)
	if date == "" {
		m := articleShortDate.FindStringSubmatch(name)
		if m == nil {
			return ""
		}
		d, err := time.Parse("06-01-02", strings.Join(m[1:], "-"))
		if err != nil {
			return ""
		}
		return d.Format(time.DateOnly)
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ""
	}
	return date
}

func articleTPDBRisk(plan *resourcePlan, entryName string, videos []storage.Entry) string {
	if len(plan.Candidates) > 1 {
		return "Article 的 TPDB 查询返回多个候选，请选择正确影片"
	}
	if len(plan.Candidates) == 0 || strings.TrimSpace(plan.Candidates[0].ID) == "" ||
		strings.TrimSpace(plan.Candidates[0].ID) != strings.TrimSpace(plan.Movie.ID) {
		return "Article 的 TPDB 候选与详情 ID 缺失或不一致，请核对"
	}
	release := articleReleaseDate(plan.Movie.ReleaseDate)
	if date := articleReleaseDate(plan.Candidates[0].ReleaseDate); date != "" && date != release {
		return "Article 的 TPDB 候选与详情日期不一致，请核对"
	}
	for _, name := range collectClassificationNames(entryName, videos) {
		if date := articleReleaseDate(name); date != "" && date != release {
			return "Article 的 TPDB 发行日期与作品目录或视频文件名中的日期不一致，请核对"
		}
	}
	return ""
}

func checkArticlePlan(plan *resourcePlan, cat config.CategoryConfig, entryName string, videos []storage.Entry, minBytes int64) {
	for _, f := range plan.ProtectedFiles {
		if cleaner.IsVideo(f.Name) && f.Size >= minBytes {
			plan.Reason = "Article 包含多部视频，请拆分或选择只归档"
			break
		}
		if jav.ParseSubtitle(f.Name).IsSub {
			plan.Reason = "Article 存在未配对字幕，请核对后整理"
		}
	}
	// Article attachments (archives, artwork, NFOs, unknown non-ad files) are preserved in
	// ProtectedFiles by classifyNonKeptFiles; only unambiguous ad/OS junk stays in plan.Junk.
	if plan.Reason == "" && cat.Pipeline == config.PipelineScrape {
		switch {
		case plan.Movie == nil:
			plan.Reason = "Article 未能核实影片资料，请重新刮削"
			if plan.ScrapeErr != "" {
				plan.Reason += "（" + plan.ScrapeErr + "）"
			}
		case cat.Scraper == config.ScraperTPDB:
			plan.Reason = articleTPDBRisk(plan, entryName, videos)
		case !metadata.SameNumber(plan.Movie.Number, plan.Number):
			plan.Reason = "Article 的刮削详情番号与文件番号不一致，请核对"
		}
	}
	if plan.Reason != "" {
		// An incomplete plan must never qualify for direct approval from the inbox.
		plan.NeedsReview = true
		plan.Moves = nil
		plan.Junk = nil
		plan.TargetDir, plan.RelDir = "", ""
		plan.MediaType = ""
		plan.Movie = nil
	}
}
