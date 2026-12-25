package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Actor represents a canonical performer record in the actors table.
type Actor struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	NormalizedName string   `json:"normalized_name"`
	Aliases        []string `json:"aliases"`
	AvatarURL      string   `json:"avatar_url"`
	AvatarCache    string   `json:"avatar_cache"`
	Bio            string   `json:"bio"`
	EmbyPersonID   string   `json:"emby_person_id"`
	EmbySyncStatus string   `json:"emby_sync_status"`
	EmbySyncedAt   int64    `json:"emby_synced_at"`
	MediaCount     int      `json:"media_count,omitempty"`
	CreatedAt      int64    `json:"created_at"`
	UpdatedAt      int64    `json:"updated_at"`
}

// MediaActorLink represents an actor association for a media item.
type MediaActorLink struct {
	ActorID     int64  `json:"actor_id"`
	Name        string `json:"name"`
	RoleName    string `json:"role_name"`
	SortOrder   int    `json:"sort_order"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	AvatarCache string `json:"avatar_cache,omitempty"`
}

// ActorConflict describes two or more actor records with overlapping normalized names or aliases.
type ActorConflict struct {
	Key    string  `json:"key"`
	Reason string  `json:"reason"`
	Actors []Actor `json:"actors"`
}

// NormalizeActorName returns a trimmed, NFKC-normalized, lowercased actor key with collapsed spaces.
func NormalizeActorName(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	fields := strings.Fields(s)
	return strings.ToLower(strings.Join(fields, " "))
}

// canonicalActorConflictKey removes spaces and punctuation for looser conflict detection (e.g. "Yua Mikami" vs "YuaMikami").
func canonicalActorConflictKey(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func cleanActorAliases(primaryName string, in []string) []string {
	primaryNorm := NormalizeActorName(primaryName)
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		normName := NormalizeActorName(trimmed)
		if normName == "" || normName == primaryNorm {
			continue
		}
		if _, dup := seen[normName]; dup {
			continue
		}
		seen[normName] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func syncActorAliasesExec(ctx context.Context, exec mediaWriter, actorID int64, primaryName string, aliases []string) error {
	if actorID <= 0 {
		return nil
	}
	if _, err := exec.ExecContext(ctx, `DELETE FROM actor_aliases WHERE actor_id = ?`, actorID); err != nil {
		return fmt.Errorf("clear actor aliases %d: %w", actorID, err)
	}
	for _, alias := range cleanActorAliases(primaryName, aliases) {
		normAlias := NormalizeActorName(alias)
		if normAlias == "" {
			continue
		}
		if _, err := exec.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO actor_aliases (normalized_alias, actor_id) VALUES (?, ?)`,
			normAlias, actorID,
		); err != nil {
			return fmt.Errorf("insert actor alias %q for %d: %w", alias, actorID, err)
		}
	}
	return nil
}

func (d *DB) backfillActorAliases(ctx context.Context) error {
	rows, err := d.sqlDB.QueryContext(ctx, `SELECT id, name, aliases_json FROM actors WHERE aliases_json NOT IN ('', '[]')`)
	if err != nil {
		return err
	}
	type rowData struct {
		id      int64
		name    string
		aliases []string
	}
	var items []rowData
	for rows.Next() {
		var id int64
		var name, raw string
		if serr := rows.Scan(&id, &name, &raw); serr != nil {
			rows.Close()
			return serr
		}
		items = append(items, rowData{id: id, name: name, aliases: unmarshalStringSlice(raw)})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, it := range items {
		if err := syncActorAliasesExec(ctx, d.sqlDB, it.id, it.name, it.aliases); err != nil {
			return err
		}
	}
	return nil
}

func resolveOrCreateActorTx(ctx context.Context, tx *sql.Tx, rawName string, now int64) (int64, string, error) {
	actorName := strings.TrimSpace(rawName)
	norm := NormalizeActorName(actorName)
	if norm == "" {
		return 0, "", nil
	}

	var id int64
	var canonical string
	err := tx.QueryRowContext(ctx, `SELECT id, name FROM actors WHERE normalized_name = ?`, norm).Scan(&id, &canonical)
	if err == nil {
		return id, canonical, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, "", fmt.Errorf("lookup actor %q: %w", actorName, err)
	}

	err = tx.QueryRowContext(
		ctx,
		`SELECT a.id, a.name
		 FROM actor_aliases aa
		 JOIN actors a ON a.id = aa.actor_id
		 WHERE aa.normalized_alias = ?
		 ORDER BY a.id ASC
		 LIMIT 1`,
		norm,
	).Scan(&id, &canonical)
	if err == nil {
		return id, canonical, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, "", fmt.Errorf("lookup actor alias %q: %w", actorName, err)
	}

	// Fallback for actors whose aliases_json was populated outside UpsertActor/MergeActors.
	rows, qerr := tx.QueryContext(ctx, `SELECT id, name, aliases_json FROM actors WHERE aliases_json NOT IN ('', '[]') ORDER BY id ASC`)
	if qerr != nil {
		return 0, "", fmt.Errorf("scan actor aliases %q: %w", actorName, qerr)
	}
	var matchedID int64
	var matchedName string
	for rows.Next() {
		var candID int64
		var candName, rawAliases string
		if serr := rows.Scan(&candID, &candName, &rawAliases); serr != nil {
			rows.Close()
			return 0, "", serr
		}
		for _, alias := range unmarshalStringSlice(rawAliases) {
			if NormalizeActorName(alias) == norm {
				matchedID = candID
				matchedName = candName
				break
			}
		}
		if matchedID > 0 {
			break
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return 0, "", rerr
	}
	rows.Close()
	if matchedID > 0 {
		_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO actor_aliases (normalized_alias, actor_id) VALUES (?, ?)`, norm, matchedID)
		return matchedID, matchedName, nil
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO actors (name, normalized_name, aliases_json, created_at, updated_at)
		 VALUES (?, ?, '[]', ?, ?)
		 ON CONFLICT(normalized_name) DO NOTHING`,
		actorName, norm, now, now,
	); err != nil {
		return 0, "", fmt.Errorf("ensure actor %q: %w", actorName, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT id, name FROM actors WHERE normalized_name = ?`, norm).Scan(&id, &canonical); err != nil {
		return 0, "", fmt.Errorf("reload actor %q: %w", actorName, err)
	}
	return id, canonical, nil
}

// UpsertActor creates or updates an Actor keyed by NormalizedName.
func (d *DB) UpsertActor(ctx context.Context, a *Actor) error {
	if a == nil {
		return errors.New("actor is nil")
	}
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return errors.New("actor name is required")
	}
	a.NormalizedName = NormalizeActorName(a.Name)
	a.Aliases = cleanActorAliases(a.Name, a.Aliases)
	aliasesJSON, err := marshalStringSlice(a.Aliases)
	if err != nil {
		return err
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO actors (
			name, normalized_name, aliases_json, avatar_url, avatar_cache, bio,
			emby_person_id, emby_sync_status, emby_synced_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(normalized_name) DO UPDATE SET
			name = excluded.name,
			aliases_json = CASE WHEN excluded.aliases_json != '[]' THEN excluded.aliases_json ELSE actors.aliases_json END,
			avatar_url = CASE WHEN excluded.avatar_url != '' THEN excluded.avatar_url ELSE actors.avatar_url END,
			avatar_cache = CASE WHEN excluded.avatar_cache != '' THEN excluded.avatar_cache ELSE actors.avatar_cache END,
			bio = CASE WHEN excluded.bio != '' THEN excluded.bio ELSE actors.bio END,
			emby_person_id = CASE WHEN excluded.emby_person_id != '' THEN excluded.emby_person_id ELSE actors.emby_person_id END,
			emby_sync_status = CASE WHEN excluded.emby_sync_status != '' THEN excluded.emby_sync_status ELSE actors.emby_sync_status END,
			emby_synced_at = CASE WHEN excluded.emby_synced_at > 0 THEN excluded.emby_synced_at ELSE actors.emby_synced_at END,
			updated_at = excluded.updated_at
		RETURNING id, aliases_json, created_at, updated_at`,
		a.Name, a.NormalizedName, aliasesJSON, strings.TrimSpace(a.AvatarURL), strings.TrimSpace(a.AvatarCache),
		strings.TrimSpace(a.Bio), strings.TrimSpace(a.EmbyPersonID), strings.TrimSpace(a.EmbySyncStatus),
		a.EmbySyncedAt, now, now,
	).Scan(&a.ID, &aliasesJSON, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert actor %q: %w", a.Name, err)
	}
	a.Aliases = unmarshalStringSlice(aliasesJSON)
	if err := syncActorAliasesExec(ctx, tx, a.ID, a.Name, a.Aliases); err != nil {
		return err
	}
	return tx.Commit()
}

// GetActor fetches a single Actor by ID including its linked media count.
func (d *DB) GetActor(ctx context.Context, id int64) (*Actor, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT a.id, a.name, a.normalized_name, a.aliases_json, a.avatar_url, a.avatar_cache, a.bio,
			a.emby_person_id, a.emby_sync_status, a.emby_synced_at,
			(SELECT COUNT(*) FROM media_actors ma WHERE ma.actor_id = a.id) AS media_count,
			a.created_at, a.updated_at
		FROM actors a WHERE a.id = ?`,
		id,
	)
	a, err := scanActorRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get actor %d: %w", id, err)
	}
	return &a, nil
}

// GetActorByName looks up an Actor by normalized name.
func (d *DB) GetActorByName(ctx context.Context, name string) (*Actor, error) {
	normName := NormalizeActorName(name)
	if normName == "" {
		return nil, sql.ErrNoRows
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT a.id, a.name, a.normalized_name, a.aliases_json, a.avatar_url, a.avatar_cache, a.bio,
			a.emby_person_id, a.emby_sync_status, a.emby_synced_at,
			(SELECT COUNT(*) FROM media_actors ma WHERE ma.actor_id = a.id) AS media_count,
			a.created_at, a.updated_at
		FROM actors a WHERE a.normalized_name = ?`,
		normName,
	)
	a, err := scanActorRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get actor by name %q: %w", name, err)
	}
	return &a, nil
}

// ListActors lists actors filtered by substring query or emby_sync_status.
func (d *DB) ListActors(ctx context.Context, query, syncStatus string, limit, offset int) ([]Actor, error) {
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 5)
	if q := strings.TrimSpace(query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clauses = append(clauses, `(a.name LIKE ? ESCAPE '\' OR a.aliases_json LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}
	if st := strings.TrimSpace(syncStatus); st != "" && !strings.EqualFold(st, "all") {
		clauses = append(clauses, `a.emby_sync_status = ?`)
		args = append(args, st)
	}
	q := `SELECT a.id, a.name, a.normalized_name, a.aliases_json, a.avatar_url, a.avatar_cache, a.bio,
		a.emby_person_id, a.emby_sync_status, a.emby_synced_at,
		(SELECT COUNT(*) FROM media_actors ma WHERE ma.actor_id = a.id) AS media_count,
		a.created_at, a.updated_at
	FROM actors a`
	if len(clauses) > 0 {
		q += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	q += ` ORDER BY media_count DESC, a.id ASC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			q += ` OFFSET ?`
			args = append(args, offset)
		}
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list actors: %w", err)
	}
	defer rows.Close()

	out := make([]Actor, 0)
	for rows.Next() {
		a, err := scanActorRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan actor: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateActorEmbySync updates Emby person ID, sync status, and sync timestamp.
func (d *DB) UpdateActorEmbySync(ctx context.Context, id int64, personID, syncStatus string) error {
	now := time.Now().Unix()
	var syncedAt int64
	if strings.EqualFold(strings.TrimSpace(syncStatus), "synced") {
		syncedAt = now
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE actors SET emby_person_id = ?, emby_sync_status = ?, emby_synced_at = CASE WHEN ? > 0 THEN ? ELSE emby_synced_at END, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(personID), strings.TrimSpace(syncStatus), syncedAt, syncedAt, now, id,
	)
	if err != nil {
		return fmt.Errorf("update actor emby sync %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteActor deletes an actor by ID (cascading media_actors links).
func (d *DB) DeleteActor(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `DELETE FROM actors WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete actor %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SetMediaActors atomically replaces the actor links for mediaItemID and syncs media_items.actors_json.
func (d *DB) SetMediaActors(ctx context.Context, mediaItemID int64, links []MediaActorLink) error {
	if mediaItemID <= 0 {
		return errors.New("media_item_id must be positive")
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_actors WHERE media_item_id = ?`, mediaItemID); err != nil {
		return fmt.Errorf("clear media_actors %d: %w", mediaItemID, err)
	}

	names := make([]string, 0, len(links))
	seenActorID := make(map[int64]struct{}, len(links))
	for i, ln := range links {
		actorID := ln.ActorID
		actorName := strings.TrimSpace(ln.Name)
		if actorID <= 0 && actorName != "" {
			var rerr error
			actorID, actorName, rerr = resolveOrCreateActorTx(ctx, tx, actorName, now)
			if rerr != nil {
				return rerr
			}
		} else if actorID > 0 && actorName == "" {
			_ = tx.QueryRowContext(ctx, `SELECT name FROM actors WHERE id = ?`, actorID).Scan(&actorName)
		}
		if actorID <= 0 {
			continue
		}
		if _, dup := seenActorID[actorID]; dup {
			continue
		}
		seenActorID[actorID] = struct{}{}
		order := ln.SortOrder
		if order == 0 {
			order = i
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO media_actors (media_item_id, actor_id, role_name, sort_order) VALUES (?, ?, ?, ?)`,
			mediaItemID, actorID, strings.TrimSpace(ln.RoleName), order,
		); err != nil {
			return fmt.Errorf("insert media_actor (%d, %d): %w", mediaItemID, actorID, err)
		}
		if actorName != "" {
			names = append(names, actorName)
		}
	}

	actorsJSON, _ := marshalStringSlice(names)
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE media_items SET actors_json = ?, updated_at = ? WHERE id = ?`,
		actorsJSON, now, mediaItemID,
	); err != nil {
		return fmt.Errorf("sync media_items.actors_json %d: %w", mediaItemID, err)
	}
	return tx.Commit()
}

// ListMediaActors returns the ordered actor links for mediaItemID.
func (d *DB) ListMediaActors(ctx context.Context, mediaItemID int64) ([]MediaActorLink, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT ma.actor_id, a.name, ma.role_name, ma.sort_order, a.avatar_url, a.avatar_cache
		FROM media_actors ma
		JOIN actors a ON a.id = ma.actor_id
		WHERE ma.media_item_id = ?
		ORDER BY ma.sort_order ASC, a.id ASC`,
		mediaItemID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media actors %d: %w", mediaItemID, err)
	}
	defer rows.Close()

	out := make([]MediaActorLink, 0)
	for rows.Next() {
		var ln MediaActorLink
		if err := rows.Scan(&ln.ActorID, &ln.Name, &ln.RoleName, &ln.SortOrder, &ln.AvatarURL, &ln.AvatarCache); err != nil {
			return nil, fmt.Errorf("scan media actor: %w", err)
		}
		out = append(out, ln)
	}
	return out, rows.Err()
}

// FindActorConflicts detects groups of actors sharing the same canonical normalized name or overlapping aliases.
func (d *DB) FindActorConflicts(ctx context.Context) ([]ActorConflict, error) {
	actors, err := d.ListActors(ctx, "", "", 0, 0)
	if err != nil {
		return nil, err
	}

	byKey := make(map[string][]Actor)
	reasons := make(map[string]string)
	var keyOrder []string

	addHit := func(key, reason string, a Actor) {
		if key == "" {
			return
		}
		list := byKey[key]
		for _, existing := range list {
			if existing.ID == a.ID {
				return
			}
		}
		if len(list) == 0 {
			keyOrder = append(keyOrder, key)
			reasons[key] = reason
		} else if reasons[key] != reason {
			reasons[key] = "name_alias_overlap"
		}
		byKey[key] = append(list, a)
	}

	for _, a := range actors {
		addHit(canonicalActorConflictKey(a.Name), "same_normalized_name", a)
		for _, alias := range a.Aliases {
			addHit(canonicalActorConflictKey(alias), "overlapping_alias", a)
		}
	}

	conflicts := make([]ActorConflict, 0)
	seenActorSet := make(map[string]struct{})
	for _, k := range keyOrder {
		grp := byKey[k]
		if len(grp) < 2 {
			continue
		}
		// Deduplicate identical actor ID sets across multiple overlapping keys.
		ids := make([]string, len(grp))
		for i, a := range grp {
			ids[i] = fmt.Sprintf("%d", a.ID)
		}
		slices.Sort(ids)
		sig := strings.Join(ids, ",")
		if _, dup := seenActorSet[sig]; dup {
			continue
		}
		seenActorSet[sig] = struct{}{}
		conflicts = append(conflicts, ActorConflict{
			Key:    k,
			Reason: reasons[k],
			Actors: grp,
		})
	}
	return conflicts, nil
}

// MergeActors transactionally merges all sourceIDs into targetID:
// reassigns media_actors links (without PK collisions), updates media_items.actors_json,
// appends source names and aliases into target's aliases, and deletes source actors.
func (d *DB) MergeActors(ctx context.Context, targetID int64, sourceIDs []int64) error {
	if targetID <= 0 {
		return errors.New("target actor id must be positive")
	}
	cleanSources := make([]int64, 0, len(sourceIDs))
	seenSrc := map[int64]struct{}{targetID: {}}
	for _, id := range sourceIDs {
		if id <= 0 {
			continue
		}
		if _, skip := seenSrc[id]; skip {
			continue
		}
		seenSrc[id] = struct{}{}
		cleanSources = append(cleanSources, id)
	}
	if len(cleanSources) == 0 {
		return nil
	}

	now := time.Now().Unix()
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin merge actors tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		targetName        string
		targetAliasesJSON string
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT name, aliases_json FROM actors WHERE id = ?`,
		targetID,
	).Scan(&targetName, &targetAliasesJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return fmt.Errorf("load target actor %d: %w", targetID, err)
	}

	mergedAliases := unmarshalStringSlice(targetAliasesJSON)
	affectedMedia := make(map[int64]struct{})

	for _, srcID := range cleanSources {
		var (
			srcName        string
			srcAliasesJSON string
		)
		err := tx.QueryRowContext(ctx, `SELECT name, aliases_json FROM actors WHERE id = ?`, srcID).Scan(&srcName, &srcAliasesJSON)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("source actor %d: %w", srcID, sql.ErrNoRows)
		}
		if err != nil {
			return fmt.Errorf("load source actor %d: %w", srcID, err)
		}

		mergedAliases = append(mergedAliases, srcName)
		mergedAliases = append(mergedAliases, unmarshalStringSlice(srcAliasesJSON)...)

		rows, err := tx.QueryContext(ctx, `SELECT media_item_id, role_name, sort_order FROM media_actors WHERE actor_id = ?`, srcID)
		if err != nil {
			return fmt.Errorf("list media_actors for source %d: %w", srcID, err)
		}
		type maRow struct {
			mediaID int64
			role    string
			order   int
		}
		var links []maRow
		for rows.Next() {
			var r maRow
			if scanErr := rows.Scan(&r.mediaID, &r.role, &r.order); scanErr != nil {
				rows.Close()
				return scanErr
			}
			links = append(links, r)
			affectedMedia[r.mediaID] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, ln := range links {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT OR IGNORE INTO media_actors (media_item_id, actor_id, role_name, sort_order) VALUES (?, ?, ?, ?)`,
				ln.mediaID, targetID, ln.role, ln.order,
			); err != nil {
				return fmt.Errorf("move media_actor (%d -> %d): %w", ln.mediaID, targetID, err)
			}
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM media_actors WHERE actor_id = ?`, srcID); err != nil {
			return fmt.Errorf("delete old media_actors for %d: %w", srcID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM actors WHERE id = ?`, srcID); err != nil {
			return fmt.Errorf("delete merged actor %d: %w", srcID, err)
		}
	}

	finalAliases := cleanActorAliases(targetName, mergedAliases)
	finalAliasesJSON, err := marshalStringSlice(finalAliases)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE actors SET aliases_json = ?, updated_at = ? WHERE id = ?`,
		finalAliasesJSON, now, targetID,
	); err != nil {
		return fmt.Errorf("update target actor %d aliases: %w", targetID, err)
	}
	if err := syncActorAliasesExec(ctx, tx, targetID, targetName, finalAliases); err != nil {
		return err
	}

	// Rebuild actors_json on every affected media_item from media_actors so JSON stays accurate.
	for mediaID := range affectedMedia {
		if err := rebuildMediaItemActorsJSONTx(ctx, tx, mediaID, now); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit merge actors tx: %w", err)
	}
	return nil
}

func rebuildMediaItemActorsJSONTx(ctx context.Context, tx *sql.Tx, mediaID, now int64) error {
	nameRows, err := tx.QueryContext(
		ctx,
		`SELECT a.name FROM media_actors ma JOIN actors a ON a.id = ma.actor_id WHERE ma.media_item_id = ? ORDER BY ma.sort_order ASC, a.id ASC`,
		mediaID,
	)
	if err != nil {
		return err
	}
	var names []string
	for nameRows.Next() {
		var n string
		if scanErr := nameRows.Scan(&n); scanErr != nil {
			nameRows.Close()
			return scanErr
		}
		names = append(names, n)
	}
	if err := nameRows.Err(); err != nil {
		nameRows.Close()
		return err
	}
	nameRows.Close()

	aj, _ := marshalStringSlice(names)
	if _, err := tx.ExecContext(ctx, `UPDATE media_items SET actors_json = ?, updated_at = ? WHERE id = ?`, aj, now, mediaID); err != nil {
		return fmt.Errorf("sync media_items.actors_json %d: %w", mediaID, err)
	}
	return nil
}

// ListMediaItemIDsForActor returns all distinct media_item_id values linked to actorID.
func (d *DB) ListMediaItemIDsForActor(ctx context.Context, actorID int64) ([]int64, error) {
	if actorID <= 0 {
		return nil, nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT DISTINCT media_item_id FROM media_actors WHERE actor_id = ? ORDER BY media_item_id ASC`,
		actorID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media items for actor %d: %w", actorID, err)
	}
	defer rows.Close()

	var mediaIDs []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		if id > 0 {
			mediaIDs = append(mediaIDs, id)
		}
	}
	return mediaIDs, rows.Err()
}

// UpdateMediaItemActorsJSON updates media_items.actors_json for mediaItemID.
func (d *DB) UpdateMediaItemActorsJSON(ctx context.Context, mediaItemID int64, actors []string) error {
	if mediaItemID <= 0 {
		return errors.New("media_item_id must be positive")
	}
	aj, err := marshalStringSlice(actors)
	if err != nil {
		return err
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	now := time.Now().Unix()
	if _, err := sqlDB.ExecContext(
		ctx,
		`UPDATE media_items SET actors_json = ?, updated_at = ? WHERE id = ?`,
		aj, now, mediaItemID,
	); err != nil {
		return fmt.Errorf("update media_items.actors_json %d: %w", mediaItemID, err)
	}
	return nil
}

// SyncMediaActorsJSONForActor rebuilds media_items.actors_json for all media items linked to actorID
// and returns the affected media item IDs.
func (d *DB) SyncMediaActorsJSONForActor(ctx context.Context, actorID int64) ([]int64, error) {
	if actorID <= 0 {
		return nil, nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT media_item_id FROM media_actors WHERE actor_id = ? ORDER BY media_item_id ASC`, actorID)
	if err != nil {
		return nil, fmt.Errorf("list media items for actor %d: %w", actorID, err)
	}
	var mediaIDs []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		if id > 0 {
			mediaIDs = append(mediaIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	now := time.Now().Unix()
	for _, mediaID := range mediaIDs {
		if err := rebuildMediaItemActorsJSONTx(ctx, tx, mediaID, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return mediaIDs, nil
}

func scanActorRow(s rowScanner) (Actor, error) {
	var (
		a           Actor
		aliasesJSON string
	)
	err := s.Scan(
		&a.ID, &a.Name, &a.NormalizedName, &aliasesJSON,
		&a.AvatarURL, &a.AvatarCache, &a.Bio,
		&a.EmbyPersonID, &a.EmbySyncStatus, &a.EmbySyncedAt,
		&a.MediaCount, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return a, err
	}
	a.Aliases = unmarshalStringSlice(aliasesJSON)
	return a, nil
}
