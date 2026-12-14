package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// ErrInvalidRating indicates a user_rating outside the allowed 0..5 range.
var ErrInvalidRating = errors.New("评分必须在 0 到 5 之间")

// ActorStat aggregates per-actor counts, storage usage, ratings, sample codes, and cover info.
type ActorStat struct {
	Name           string   `json:"name"`
	Count          int      `json:"count"`
	TotalSize      int64    `json:"total_size"`
	AvgRating      float64  `json:"avg_rating"`
	SampleCodes    []string `json:"sample_codes"`
	CoverHistoryID int64    `json:"cover_history_id"`
	CoverProvider  string   `json:"cover_provider"`
	CoverMovieID   string   `json:"cover_movie_id"`
}

// StorageBucket aggregates item count and byte size for one non-overlapping library partition.
type StorageBucket struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Count      int    `json:"count"`
	TotalBytes int64  `json:"total_bytes"`
}

// UpdateHistoryMeta partially updates user_rating (0..5) and/or normalized user_tags on a history record.
func (d *DB) UpdateHistoryMeta(ctx context.Context, id int64, rating *int, tags *[]string) (*HistoryItem, error) {
	if rating != nil && (*rating < 0 || *rating > 5) {
		return nil, ErrInvalidRating
	}
	if id <= 0 {
		return nil, sql.ErrNoRows
	}

	setClauses := make([]string, 0, 2)
	args := make([]any, 0, 3)

	if rating != nil {
		setClauses = append(setClauses, `user_rating = ?`)
		args = append(args, *rating)
	}
	if tags != nil {
		normalized := normalizeUserTags(*tags)
		tagsJSON, err := marshalStringSlice(normalized)
		if err != nil {
			return nil, fmt.Errorf("marshal user_tags: %w", err)
		}
		setClauses = append(setClauses, `user_tags = ?`)
		args = append(args, tagsJSON)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	if len(setClauses) > 0 {
		args = append(args, id)
		query := `UPDATE history SET ` + strings.Join(setClauses, `, `) + ` WHERE id = ?`
		res, err := sqlDB.ExecContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("update history meta %d: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return nil, sql.ErrNoRows
		}
	}

	items, err := scanHistoryRows(ctx, sqlDB, `SELECT`+historySelectCols+` FROM history WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, sql.ErrNoRows
	}
	return &items[0], nil
}

// UpdateHistoryEmbyItemID updates emby_item_id on an existing history record.
func (d *DB) UpdateHistoryEmbyItemID(ctx context.Context, id int64, embyItemID string) error {
	if id <= 0 {
		return sql.ErrNoRows
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET emby_item_id = ? WHERE id = ?`,
		strings.TrimSpace(embyItemID), id,
	)
	if err != nil {
		return fmt.Errorf("update history emby_item_id %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func normalizeUserTags(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func defaultStorageLedger() []StorageBucket {
	return []StorageBucket{
		{Key: "jav_4k", Label: "日区 4K"},
		{Key: "jav_hd", Label: "日区 HD"},
		{Key: "cn_4k", Label: "国产 4K"},
		{Key: "cn_hd", Label: "国产 HD"},
	}
}

type actorAccumulator struct {
	count          int
	totalSize      int64
	ratingSum      int
	ratedCount     int
	sampleCodes    []string
	codeSet        map[string]struct{}
	coverHistoryID int64
	coverProvider  string
	coverMovieID   string
	coverScore     int
}

func coverSourceScore(coverFile, javProvider, javID, javCoverURL string) int {
	switch {
	case strings.TrimSpace(coverFile) != "":
		return 3
	case strings.TrimSpace(javProvider) != "" && strings.TrimSpace(javID) != "":
		return 2
	case strings.TrimSpace(javCoverURL) != "":
		return 1
	default:
		return 0
	}
}

func resolveCategoryLabelMapLocked(ctx context.Context, sqlDB *sql.Tx) (map[string]string, []string) {
	labels := map[string]string{
		"jav":     "日区",
		"cn":      "国产",
		"western": "欧美",
		"kr":      "韩国",
		"anime":   "动漫",
		"other":   "其他",
	}
	for _, p := range config.CategoryPresets() {
		if id := strings.ToLower(strings.TrimSpace(p.ID)); id != "" && strings.TrimSpace(p.Name) != "" {
			labels[id] = strings.TrimSpace(p.Name)
		}
	}

	seedOrder := []string{"jav", "cn"}
	seenSeed := map[string]struct{}{"jav": {}, "cn": {}}

	var rawCfg string
	if err := sqlDB.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = ?`, configKVKey).Scan(&rawCfg); err == nil && strings.TrimSpace(rawCfg) != "" {
		cfg := config.DefaultConfig()
		if json.Unmarshal([]byte(rawCfg), &cfg) == nil {
			cfg.Normalize()
			for _, cat := range cfg.EffectiveCategories() {
				id := strings.ToLower(strings.TrimSpace(cat.ID))
				if id == "" {
					continue
				}
				if strings.TrimSpace(cat.Name) != "" {
					labels[id] = strings.TrimSpace(cat.Name)
				}
				if cat.Enabled {
					if _, exists := seenSeed[id]; !exists {
						seenSeed[id] = struct{}{}
						seedOrder = append(seedOrder, id)
					}
				}
			}
		}
	}
	return labels, seedOrder
}

func populateLibrarySummaryLocked(ctx context.Context, sqlDB *sql.Tx, sum *LibrarySummary) error {
	catLabels, seedCats := resolveCategoryLabelMapLocked(ctx, sqlDB)
	ledger := make([]StorageBucket, 0, len(seedCats)*2)
	cat4KIdx := make(map[string]int, len(seedCats)+4)
	ensureCategoryBuckets := func(catID string) int {
		if idx, ok := cat4KIdx[catID]; ok {
			return idx
		}
		label := catLabels[catID]
		if strings.TrimSpace(label) == "" {
			label = catID
		}
		idx := len(ledger)
		cat4KIdx[catID] = idx
		ledger = append(ledger,
			StorageBucket{Key: catID + "_4k", Label: label + " 4K"},
			StorageBucket{Key: catID + "_hd", Label: label + " HD"},
		)
		return idx
	}
	for _, cid := range seedCats {
		ensureCategoryBuckets(cid)
	}

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT
			id, media_type, jav_number, jav_actors, jav_provider, jav_suffix, quality_tier,
			file_size, user_rating, user_tags, cover_file, jav_cover_url, jav_id
		FROM history
		WHERE dry_run = 0 AND action = 'ingested'
		ORDER BY ts DESC, id DESC`,
	)
	if err != nil {
		return fmt.Errorf("query library summary: %w", err)
	}
	defer rows.Close()

	providerCounts := map[string]int{}
	tagCounts := map[string]int{}
	actorStatsMap := map[string]*actorAccumulator{}

	// Reuse scan destinations instead of allocating 13 pointers per item.
	var (
		id          int64
		mediaType   string
		javNumber   string
		actorsJSON  string
		provider    string
		suffix      string
		qualityTier string
		fileSize    int64
		userRating  int
		userTagsRaw string
		coverFile   string
		javCoverURL string
		javID       string
	)
	for rows.Next() {
		if err := rows.Scan(
			&id, &mediaType, &javNumber, &actorsJSON, &provider, &suffix, &qualityTier,
			&fileSize, &userRating, &userTagsRaw, &coverFile, &javCoverURL, &javID,
		); err != nil {
			return fmt.Errorf("scan library summary: %w", err)
		}

		sz := max(int64(0), fileSize)
		sum.TotalBytes += sz

		is4K := strings.EqualFold(strings.TrimSpace(qualityTier), "4K")
		mt := strings.ToLower(strings.TrimSpace(mediaType))
		if mt == "" {
			mt = "other"
		}
		baseIdx := ensureCategoryBuckets(mt)
		bucketIdx := baseIdx + 1
		if is4K {
			bucketIdx = baseIdx
		}
		ledger[bucketIdx].Count++
		ledger[bucketIdx].TotalBytes += sz

		cScore := coverSourceScore(coverFile, provider, javID, javCoverURL)
		code := strings.TrimSpace(javNumber)
		seenActors := map[string]struct{}{}
		for _, a := range unmarshalStringSlice(actorsJSON) {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			if _, dup := seenActors[a]; dup {
				continue
			}
			seenActors[a] = struct{}{}

			acc, ok := actorStatsMap[a]
			if !ok {
				acc = &actorAccumulator{
					sampleCodes: []string{},
					codeSet:     map[string]struct{}{},
					coverScore:  -1,
				}
				actorStatsMap[a] = acc
			}
			acc.count++
			acc.totalSize += sz
			if userRating > 0 {
				acc.ratingSum += userRating
				acc.ratedCount++
			}
			if code != "" && len(acc.sampleCodes) < 5 {
				if _, dupCode := acc.codeSet[code]; !dupCode {
					acc.codeSet[code] = struct{}{}
					acc.sampleCodes = append(acc.sampleCodes, code)
				}
			}
			if cScore > acc.coverScore {
				acc.coverScore = cScore
				acc.coverHistoryID = id
				acc.coverProvider = strings.TrimSpace(provider)
				acc.coverMovieID = strings.TrimSpace(javID)
			}
		}

		for _, t := range normalizeUserTags(unmarshalStringSlice(userTagsRaw)) {
			tagCounts[t]++
		}

		if p := strings.TrimSpace(provider); p != "" {
			providerCounts[p]++
		}
		suf := strings.ToUpper(suffix)
		hasC, hasU := strings.Contains(suf, "C"), strings.Contains(suf, "U")
		if hasC {
			sum.SuffixCounts["C"]++
		}
		if hasU {
			sum.SuffixCounts["U"]++
		}
		switch {
		case hasC && hasU:
			sum.SuffixCounts["UC"]++
		case !hasC && !hasU:
			sum.SuffixCounts["none"]++
		}

		qt := strings.TrimSpace(qualityTier)
		switch strings.ToUpper(qt) {
		case "":
			sum.QualityCounts["unknown"]++
		case "4K":
			sum.QualityCounts["4K"]++
		case "1080P":
			sum.QualityCounts["1080p"]++
		case "720P":
			sum.QualityCounts["720p"]++
		case "SD":
			sum.QualityCounts["SD"]++
		default:
			sum.QualityCounts[qt]++
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate library summary: %w", err)
	}

	// ActorStats already has the desired count-descending/name-ascending order.
	sum.ActorStats = buildActorStats(actorStatsMap)
	for _, actor := range sum.ActorStats[:min(20, len(sum.ActorStats))] {
		sum.Actors = append(sum.Actors, NameCount{Name: actor.Name, Count: actor.Count})
	}
	sum.Providers = topNameCounts(providerCounts, 0)
	sum.Tags = topNameCounts(tagCounts, 0)
	sum.StorageLedger = ledger
	return nil
}

func buildActorStats(m map[string]*actorAccumulator) []ActorStat {
	out := make([]ActorStat, 0, len(m))
	for name, acc := range m {
		avg := 0.0
		if acc.ratedCount > 0 {
			avg = math.Round((float64(acc.ratingSum)/float64(acc.ratedCount))*100) / 100
		}
		codes := acc.sampleCodes
		if codes == nil {
			codes = []string{}
		}
		out = append(out, ActorStat{
			Name:           name,
			Count:          acc.count,
			TotalSize:      acc.totalSize,
			AvgRating:      avg,
			SampleCodes:    codes,
			CoverHistoryID: acc.coverHistoryID,
			CoverProvider:  acc.coverProvider,
			CoverMovieID:   acc.coverMovieID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}
