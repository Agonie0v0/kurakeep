package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/learn"
)

// SandboxReplayItem represents a single CN history item's replay comparison.
type SandboxReplayItem struct {
	ID           int64  `json:"id"`
	HistoryID    int64  `json:"history_id,omitempty"`
	OriginalName string `json:"original_name"`
	OldTitle     string `json:"old_title"`
	NewTitle     string `json:"new_title"`
	Changed      bool   `json:"changed"`
}

// SandboxReplayResult summarizes replaying CN cleaning rules on existing ingested items.
type SandboxReplayResult struct {
	Total   int                 `json:"total"`
	Changed int                 `json:"changed"`
	Items   []SandboxReplayItem `json:"items"`
}

func (e *Engine) loadTitleAliases(ctx context.Context) []cleaner.TitleAlias {
	if e.db == nil {
		return nil
	}
	rows, err := e.db.ListTitleAliases(ctx)
	if err != nil || len(rows) == 0 {
		return nil
	}
	aliases := make([]cleaner.TitleAlias, 0, len(rows))
	for _, r := range rows {
		if strings.TrimSpace(r.Pattern) == "" || strings.TrimSpace(r.Canonical) == "" {
			continue
		}
		aliases = append(aliases, cleaner.TitleAlias{
			Pattern:   r.Pattern,
			Canonical: r.Canonical,
		})
	}
	return aliases
}

// cleanCNTitleWithAliases applies traditional-to-simplified normalization, word tables, and title aliases.
// When trackHits is true, it detects which aliases changed the cleaned stem and invokes incrementHit best-effort.
func cleanCNTitleWithAliases(
	raw string,
	maxLen int,
	words config.WordsConfig,
	aliases []cleaner.TitleAlias,
	trackHits bool,
	incrementHit func(pattern string),
) string {
	opts := cleaner.CleanOptions{
		NormalizeSimplified: words.NormalizeSimplified,
		Aliases:             aliases,
	}
	cleaned := cleaner.CleanTitleWithOptions(raw, maxLen, words, opts)
	if !trackHits || incrementHit == nil || len(aliases) == 0 {
		return cleaned
	}

	withoutAliases := cleaner.CleanTitleWithOptions(raw, maxLen, words, cleaner.CleanOptions{
		NormalizeSimplified: words.NormalizeSimplified,
	})
	if cleaned == withoutAliases {
		return cleaned
	}

	seen := make(map[string]struct{})
	for _, alias := range aliases {
		if _, dup := seen[alias.Pattern]; dup {
			continue
		}
		single := cleaner.CleanTitleWithOptions(raw, maxLen, words, cleaner.CleanOptions{
			NormalizeSimplified: words.NormalizeSimplified,
			Aliases:             []cleaner.TitleAlias{alias},
		})
		if single != withoutAliases {
			seen[alias.Pattern] = struct{}{}
			incrementHit(alias.Pattern)
		}
	}
	return cleaned
}

// cleanCNVideoNameWithAliases cleans a CN/clean-pipeline video filename down to pure keywords,
// stripping URL ads, platform watermarks, resolutions, frame rates, and export model tags.
func cleanCNVideoNameWithAliases(
	raw string,
	maxLen int,
	words config.WordsConfig,
	aliases []cleaner.TitleAlias,
	trackHits bool,
	incrementHit func(pattern string),
) string {
	opts := cleaner.CleanOptions{
		NormalizeSimplified: words.NormalizeSimplified,
		Aliases:             aliases,
	}
	cleaned := cleaner.CleanVideoNameWithOptions(raw, maxLen, words, opts)
	if !trackHits || incrementHit == nil || len(aliases) == 0 {
		return cleaned
	}

	withoutAliases := cleaner.CleanVideoNameWithOptions(raw, maxLen, words, cleaner.CleanOptions{
		NormalizeSimplified: words.NormalizeSimplified,
	})
	if cleaned == withoutAliases {
		return cleaned
	}

	seen := make(map[string]struct{})
	for _, alias := range aliases {
		if _, dup := seen[alias.Pattern]; dup {
			continue
		}
		single := cleaner.CleanVideoNameWithOptions(raw, maxLen, words, cleaner.CleanOptions{
			NormalizeSimplified: words.NormalizeSimplified,
			Aliases:             []cleaner.TitleAlias{alias},
		})
		if single != withoutAliases {
			seen[alias.Pattern] = struct{}{}
			incrementHit(alias.Pattern)
		}
	}
	return cleaned
}

func computePlanFingerprint(rawName string, plan *resourcePlan) string {
	if plan == nil {
		return ""
	}
	if plan.MediaType == mediaTypeJAV || plan.Movie != nil {
		num := strings.ToUpper(strings.TrimSpace(plan.Number))
		if num == "" {
			return ""
		}
		mt := strings.ToLower(strings.TrimSpace(plan.MediaType))
		if mt == "" {
			mt = mediaTypeJAV
		}
		return mt + ":" + num
	}
	cleanTitle := strings.TrimSpace(plan.CleanTitle)
	var videoMoves []fileMovePlan
	for _, mv := range plan.Moves {
		if cleaner.IsVideo(mv.Source.Name) || cleaner.IsVideo(mv.TargetName) {
			videoMoves = append(videoMoves, mv)
		}
	}
	if len(videoMoves) == 1 && cleaner.IsVideo(rawName) {
		targetName := strings.TrimSpace(videoMoves[0].TargetName)
		ext := filepathExtLower(targetName)
		stem := strings.TrimSpace(strings.TrimSuffix(targetName, ext))
		if stem != "" && normalizeCompactFold(stem) != normalizeCompactFold(cleanTitle) {
			combined := strings.TrimSpace(cleanTitle + " " + stem)
			return cleaner.ComputeCNFingerprint(rawName, combined)
		}
	}
	return cleaner.ComputeCNFingerprint(rawName, cleanTitle)
}

func appendUniqueFold(list []string, val string) ([]string, bool) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return list, false
	}
	out := make([]string, 0, len(list)+1)
	exists := false
	for _, item := range list {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		if strings.EqualFold(t, trimmed) {
			exists = true
		}
		out = append(out, t)
	}
	if exists {
		return out, false
	}
	return append(out, trimmed), true
}

// BlockReviewSource derives or accepts a source tag for a review item, adds it to Words.BlockedSources,
// persists config, and dismisses the review item from review_queue.
func (e *Engine) BlockReviewSource(ctx context.Context, reviewID int64, explicitSource string) (string, []string, error) {
	if e.db == nil {
		return "", nil, errors.New("database is nil")
	}
	item, err := e.db.GetReviewItem(ctx, reviewID)
	if err != nil {
		return "", nil, err
	}

	src := strings.TrimSpace(explicitSource)
	if src == "" {
		src = strings.TrimSpace(cleaner.ExtractSourceTag(item.SourceName))
	}
	if src == "" {
		src = strings.TrimSpace(cleaner.ExtractSourceTag(item.SourceDir))
	}
	if src == "" {
		return "", nil, errors.New("未能从原始名称中提取来源标签，请手动输入需要屏蔽的来源词")
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return "", nil, err
	}
	updated, added := appendUniqueFold(cfg.Words.BlockedSources, src)
	cfg.Words.BlockedSources = updated
	if err := e.db.SaveConfig(ctx, cfg); err != nil {
		return "", nil, err
	}
	if err := e.db.UpdateReviewItemStatus(ctx, reviewID, "dismissed"); err != nil {
		return "", nil, err
	}
	e.markOrganizePlansForSource(ctx, item.SourceKey, planStatusDismissed, -1)

	if added {
		e.logf("INFO", "review", 0, "已新增屏蔽来源 %q 并清理待确认项 #%d", src, reviewID)
	} else {
		e.logf("INFO", "review", 0, "来源 %q 已在屏蔽列表中，已移除待确认项 #%d", src, reviewID)
	}
	e.NotifyConfigChanged()
	return src, append([]string(nil), cfg.Words.BlockedSources...), nil
}

func cleanPipelineMediaTypes(cfg config.AppConfig) []string {
	configured := make(map[string]string)
	seen := make(map[string]struct{})
	var out []string
	for _, cat := range cfg.EffectiveCategories() {
		id := strings.ToLower(strings.TrimSpace(cat.ID))
		if id == "" {
			continue
		}
		pipeline := strings.ToLower(strings.TrimSpace(cat.Pipeline))
		configured[id] = pipeline
		if pipeline != config.PipelineClean {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, preset := range config.CategoryPresets() {
		id := strings.ToLower(strings.TrimSpace(preset.ID))
		if id == "" {
			continue
		}
		if _, exists := configured[id]; exists {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(preset.Pipeline), config.PipelineClean) {
			if _, dup := seen[id]; !dup {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		return []string{mediaTypeCN}
	}
	return out
}

// ReplayCNWords replays CN cleaning words and aliases against recently ingested clean-pipeline history items without touching storage.
func (e *Engine) ReplayCNWords(ctx context.Context, limit int, draftWords *config.WordsConfig) (*SandboxReplayResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	words := cfg.Words
	if draftWords != nil {
		words = *draftWords
	}
	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	aliases := e.loadTitleAliases(ctx)

	rows, err := e.db.ListIngestedByMediaTypes(ctx, cleanPipelineMediaTypes(cfg), limit)
	if err != nil {
		return nil, err
	}

	res := &SandboxReplayResult{
		Total: len(rows),
		Items: make([]SandboxReplayItem, 0, len(rows)),
	}
	for _, row := range rows {
		oldTitle := strings.TrimSpace(row.JavTitle)
		if oldTitle == "" {
			oldTitle = pathBaseDisplay(row.TargetDir)
		}
		rawSrc := strings.TrimSpace(row.OriginalName)
		if rawSrc == "" {
			rawSrc = oldTitle
		}
		newTitle := sanitizeCNTitle(cleanCNTitleWithAliases(rawSrc, maxLen, words, aliases, false, nil), maxLen)
		if newTitle == "" {
			newTitle = "未命名视频"
		}
		changed := newTitle != oldTitle
		if changed {
			res.Changed++
		}
		res.Items = append(res.Items, SandboxReplayItem{
			ID:           row.ID,
			HistoryID:    row.ID,
			OriginalName: row.OriginalName,
			OldTitle:     oldTitle,
			NewTitle:     newTitle,
			Changed:      changed,
		})
	}
	return res, nil
}

func pathBaseDisplay(p string) string {
	trimmed := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndex(trimmed, "/")
	if idx < 0 {
		return trimmed
	}
	return trimmed[idx+1:]
}

// AcceptLearnCandidate promotes a learned token into Words.AdWords or Words.BracketHints and marks it accepted.
func (e *Engine) AcceptLearnCandidate(ctx context.Context, id int64) error {
	if e.db == nil {
		return errors.New("database is nil")
	}
	cand, err := e.db.GetLearnCandidate(ctx, id)
	if err != nil {
		return err
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return err
	}

	token := strings.TrimSpace(cand.Token)
	if token != "" {
		switch cand.TargetList {
		case learn.TargetBracketHints:
			cfg.Words.BracketHints, _ = appendUniqueFold(cfg.Words.BracketHints, token)
		default:
			cfg.Words.AdWords, _ = appendUniqueFold(cfg.Words.AdWords, token)
		}
		if err := e.db.SaveConfig(ctx, cfg); err != nil {
			return err
		}
	}
	if err := e.db.UpdateLearnCandidateStatus(ctx, id, "accepted"); err != nil {
		return err
	}
	e.logf("INFO", "learn", 0, "已采纳修正学习词条 %q -> %s", cand.Token, cand.TargetList)
	e.NotifyConfigChanged()
	return nil
}

// RejectLearnCandidate marks a learned candidate as rejected.
func (e *Engine) RejectLearnCandidate(ctx context.Context, id int64) error {
	if e.db == nil {
		return errors.New("database is nil")
	}
	if _, err := e.db.GetLearnCandidate(ctx, id); err != nil {
		return err
	}
	return e.db.UpdateLearnCandidateStatus(ctx, id, "rejected")
}

func (e *Engine) recordCNLearnCorrection(ctx context.Context, reviewID int64, rawName, autoTitle, fixedTitle string) {
	if e.db == nil {
		return
	}
	rawName = strings.TrimSpace(rawName)
	autoTitle = strings.TrimSpace(autoTitle)
	fixedTitle = strings.TrimSpace(fixedTitle)
	if fixedTitle == "" || strings.EqualFold(autoTitle, fixedTitle) {
		return
	}
	if reviewID > 0 {
		if recent, err := e.db.ListLearnEvents(ctx, 30); err == nil {
			for _, ev := range recent {
				if ev.ReviewID == reviewID && strings.EqualFold(strings.TrimSpace(ev.FixedTitle), fixedTitle) {
					return
				}
			}
		}
	}
	ev := &db.LearnEvent{
		ReviewID:   reviewID,
		Kind:       "cn_title",
		RawName:    rawName,
		AutoTitle:  autoTitle,
		FixedTitle: fixedTitle,
	}
	if err := e.db.InsertLearnEvent(ctx, ev); err != nil {
		e.logf("WARN", "learn", 0, "记录修正事件失败 (%s): %v", rawName, err)
	}
	cands := learn.ExtractCandidates(rawName, autoTitle, fixedTitle)
	for _, c := range cands {
		if err := e.db.UpsertLearnCandidate(ctx, c.Token, c.TargetList, rawName); err != nil {
			e.logf("WARN", "learn", 0, "写入候选规则词失败 (%s): %v", c.Token, err)
		}
	}
}
