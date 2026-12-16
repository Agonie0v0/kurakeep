package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// APIKey represents an OpenAPI access token record without exposing its secret hash or plaintext.
type APIKey struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	TokenPrefix  string   `json:"token_prefix"`
	TokenMasked  string   `json:"token_masked"`
	Scopes       []string `json:"scopes"`
	AllowedDirs  []string `json:"allowed_dirs"`
	RateLimitRPM int      `json:"rate_limit_rpm"`
	Enabled      bool     `json:"enabled"`
	LastUsedAt   int64    `json:"last_used_at"`
	ExpiresAt    int64    `json:"expires_at"`
	RevokedAt    int64    `json:"revoked_at"`
	CreatedAt    int64    `json:"created_at"`
	UpdatedAt    int64    `json:"updated_at"`
}

// CreatedAPIKey returns the persisted APIKey together with the one-time PlaintextToken.
type CreatedAPIKey struct {
	APIKey
	PlaintextToken string `json:"token"`
}

// APIKeyPatch updates mutable fields on an existing APIKey.
type APIKeyPatch struct {
	Name         *string   `json:"name"`
	Scopes       *[]string `json:"scopes"`
	AllowedDirs  *[]string `json:"allowed_dirs"`
	RateLimitRPM *int      `json:"rate_limit_rpm"`
	Enabled      *bool     `json:"enabled"`
	ExpiresAt    *int64    `json:"expires_at"`
}

// ErrAPIKeyUnauthorized indicates a missing, unknown, disabled, revoked, or expired API token.
var ErrAPIKeyUnauthorized = errors.New("api key unauthorized")

func hashAPIKeyToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func generateAPIKeyToken() (raw, prefix, masked, hash string, err error) {
	buf := make([]byte, 24)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", "", err
	}
	raw = "kk_" + hex.EncodeToString(buf)
	prefix = raw[:11]
	masked = prefix + "••••••" + raw[len(raw)-4:]
	hash = hashAPIKeyToken(raw)
	return raw, prefix, masked, hash, nil
}

// CreateAPIKey generates a new random token, stores its SHA-256 hash and masked display,
// and returns the one-time plaintext token alongside the stored record.
func (d *DB) CreateAPIKey(
	ctx context.Context,
	name string,
	scopes []string,
	allowedDirs []string,
	rateLimitRPM int,
	expiresAt int64,
) (*CreatedAPIKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("api key name is required")
	}
	if rateLimitRPM <= 0 {
		rateLimitRPM = 60
	}
	cleanScopes := normalizeUserTags(scopes)
	cleanDirs := normalizeUserTags(allowedDirs)
	scopesJSON, _ := marshalStringSlice(cleanScopes)
	dirsJSON, _ := marshalStringSlice(cleanDirs)

	rawToken, prefix, masked, hash, err := generateAPIKeyToken()
	if err != nil {
		return nil, fmt.Errorf("generate api key token: %w", err)
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	var rec APIKey
	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO api_keys (
			name, token_hash, token_prefix, token_masked,
			scopes_json, allowed_dirs_json, rate_limit_rpm,
			enabled, last_used_at, expires_at, revoked_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, ?, 0, ?, ?)
		RETURNING id, created_at, updated_at`,
		name, hash, prefix, masked, scopesJSON, dirsJSON, rateLimitRPM, expiresAt, now, now,
	).Scan(&rec.ID, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("create api key %q: %w", name, err)
	}
	rec.Name = name
	rec.TokenPrefix = prefix
	rec.TokenMasked = masked
	rec.Scopes = cleanScopes
	rec.AllowedDirs = cleanDirs
	rec.RateLimitRPM = rateLimitRPM
	rec.Enabled = true
	rec.ExpiresAt = expiresAt

	return &CreatedAPIKey{
		APIKey:         rec,
		PlaintextToken: rawToken,
	}, nil
}

// AuthenticateAPIKey verifies a raw bearer token via SHA-256 hash, checks enabled/revoked/expiry,
// updates last_used_at, and returns the APIKey metadata.
func (d *DB) AuthenticateAPIKey(ctx context.Context, rawToken string) (*APIKey, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil, ErrAPIKeyUnauthorized
	}
	hash := hashAPIKeyToken(trimmed)
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, name, token_prefix, token_masked, scopes_json, allowed_dirs_json,
			rate_limit_rpm, enabled, last_used_at, expires_at, revoked_at, created_at, updated_at
		FROM api_keys WHERE token_hash = ?`,
		hash,
	)
	rec, err := scanAPIKeyRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAPIKeyUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("authenticate api key: %w", err)
	}
	if !rec.Enabled || rec.RevokedAt > 0 || (rec.ExpiresAt > 0 && rec.ExpiresAt <= now) {
		return nil, ErrAPIKeyUnauthorized
	}

	if _, err := sqlDB.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now, rec.ID); err == nil {
		rec.LastUsedAt = now
	}
	return &rec, nil
}

// ListAPIKeys returns all persisted API keys (hashes excluded) ordered newest-first.
func (d *DB) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, name, token_prefix, token_masked, scopes_json, allowed_dirs_json,
			rate_limit_rpm, enabled, last_used_at, expires_at, revoked_at, created_at, updated_at
		FROM api_keys ORDER BY id DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()

	out := make([]APIKey, 0)
	for rows.Next() {
		rec, err := scanAPIKeyRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetAPIKey fetches an APIKey by ID.
func (d *DB) GetAPIKey(ctx context.Context, id int64) (*APIKey, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, name, token_prefix, token_masked, scopes_json, allowed_dirs_json,
			rate_limit_rpm, enabled, last_used_at, expires_at, revoked_at, created_at, updated_at
		FROM api_keys WHERE id = ?`,
		id,
	)
	rec, err := scanAPIKeyRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get api key %d: %w", id, err)
	}
	return &rec, nil
}

// UpdateAPIKey applies non-nil patch fields onto an existing APIKey.
func (d *DB) UpdateAPIKey(ctx context.Context, id int64, patch APIKeyPatch) (*APIKey, error) {
	cur, err := d.GetAPIKey(ctx, id)
	if err != nil {
		return nil, err
	}
	if patch.Name != nil {
		if n := strings.TrimSpace(*patch.Name); n != "" {
			cur.Name = n
		}
	}
	if patch.Scopes != nil {
		cur.Scopes = normalizeUserTags(*patch.Scopes)
	}
	if patch.AllowedDirs != nil {
		cur.AllowedDirs = normalizeUserTags(*patch.AllowedDirs)
	}
	if patch.RateLimitRPM != nil && *patch.RateLimitRPM > 0 {
		cur.RateLimitRPM = *patch.RateLimitRPM
	}
	if patch.Enabled != nil {
		cur.Enabled = *patch.Enabled
	}
	if patch.ExpiresAt != nil {
		cur.ExpiresAt = *patch.ExpiresAt
	}

	scopesJSON, _ := marshalStringSlice(cur.Scopes)
	dirsJSON, _ := marshalStringSlice(cur.AllowedDirs)
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE api_keys SET
			name = ?, scopes_json = ?, allowed_dirs_json = ?,
			rate_limit_rpm = ?, enabled = ?, expires_at = ?, updated_at = ?
		WHERE id = ?`,
		cur.Name, scopesJSON, dirsJSON, cur.RateLimitRPM, boolToInt(cur.Enabled), cur.ExpiresAt, now, id,
	)
	if err != nil {
		return nil, fmt.Errorf("update api key %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, sql.ErrNoRows
	}
	cur.UpdatedAt = now
	return cur, nil
}

// RevokeAPIKey marks an APIKey disabled with revoked_at timestamp.
func (d *DB) RevokeAPIKey(ctx context.Context, id int64) error {
	now := time.Now().Unix()
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE api_keys SET enabled = 0, revoked_at = ?, updated_at = ? WHERE id = ?`,
		now, now, id,
	)
	if err != nil {
		return fmt.Errorf("revoke api key %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteAPIKey permanently deletes an APIKey row.
func (d *DB) DeleteAPIKey(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete api key %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func scanAPIKeyRow(s rowScanner) (APIKey, error) {
	var (
		k                   APIKey
		scopesJSON, dirJSON string
		enabledInt          int
	)
	err := s.Scan(
		&k.ID, &k.Name, &k.TokenPrefix, &k.TokenMasked, &scopesJSON, &dirJSON,
		&k.RateLimitRPM, &enabledInt, &k.LastUsedAt, &k.ExpiresAt, &k.RevokedAt,
		&k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return k, err
	}
	k.Enabled = enabledInt != 0
	k.Scopes = unmarshalStringSlice(scopesJSON)
	k.AllowedDirs = unmarshalStringSlice(dirJSON)
	return k, nil
}
