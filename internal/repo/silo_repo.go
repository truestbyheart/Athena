package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"athena/internal/domain"
)

// UpsertLanguageTrack inserts or updates a persistent per-language track record.
func (r *Repo) UpsertLanguageTrack(ctx context.Context, track domain.LanguageTrack) error {
	track.UserID = strings.TrimSpace(track.UserID)
	track.TargetLanguage = domain.SanitizeLanguageSlug(track.TargetLanguage)
	track.WorkspaceDir = strings.TrimSpace(track.WorkspaceDir)
	track.ConversationID = strings.TrimSpace(track.ConversationID)
	track.SiloDigest = strings.TrimSpace(track.SiloDigest)

	if err := track.Validate(); err != nil {
		return fmt.Errorf("upsert language track: %w", err)
	}

	now := time.Now().UTC()
	createdAt := track.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := track.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}

	const q = `
INSERT INTO language_tracks (
	user_id, target_language, workspace_dir, conversation_id,
	turn_count, overall_rating, silo_digest, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(user_id, target_language) DO UPDATE SET
	workspace_dir   = CASE WHEN excluded.workspace_dir != '' THEN excluded.workspace_dir ELSE language_tracks.workspace_dir END,
	conversation_id = excluded.conversation_id,
	turn_count      = excluded.turn_count,
	overall_rating  = excluded.overall_rating,
	silo_digest     = CASE WHEN excluded.silo_digest != '' THEN excluded.silo_digest ELSE language_tracks.silo_digest END,
	updated_at      = excluded.updated_at;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		track.UserID,
		track.TargetLanguage,
		track.WorkspaceDir,
		track.ConversationID,
		track.TurnCount,
		track.OverallRating,
		track.SiloDigest,
		formatTime(createdAt),
		formatTime(updatedAt),
	); err != nil {
		return fmt.Errorf("upsert language track (%s, %s): %w", track.UserID, track.TargetLanguage, err)
	}
	return nil
}

// GetLanguageTrack loads a LanguageTrack by (userID, targetLanguage).
func (r *Repo) GetLanguageTrack(ctx context.Context, userID, targetLanguage string) (domain.LanguageTrack, error) {
	userID = strings.TrimSpace(userID)
	lang := domain.SanitizeLanguageSlug(targetLanguage)
	const q = `
SELECT user_id, target_language, workspace_dir, conversation_id,
       turn_count, overall_rating, silo_digest, created_at, updated_at
FROM language_tracks
WHERE user_id = ? AND target_language = ?;
`
	var (
		t          domain.LanguageTrack
		createdRaw string
		updatedRaw string
	)
	err := r.db.QueryRowContext(ctx, q, userID, lang).Scan(
		&t.UserID,
		&t.TargetLanguage,
		&t.WorkspaceDir,
		&t.ConversationID,
		&t.TurnCount,
		&t.OverallRating,
		&t.SiloDigest,
		&createdRaw,
		&updatedRaw,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.LanguageTrack{}, fmt.Errorf("get language track (%s, %s): %w", userID, lang, ErrNotFound)
		}
		return domain.LanguageTrack{}, fmt.Errorf("get language track (%s, %s): %w", userID, lang, err)
	}
	if t.CreatedAt, err = parseTime(createdRaw); err != nil {
		return domain.LanguageTrack{}, fmt.Errorf("parse track created_at: %w", err)
	}
	if t.UpdatedAt, err = parseTime(updatedRaw); err != nil {
		return domain.LanguageTrack{}, fmt.Errorf("parse track updated_at: %w", err)
	}
	return t, nil
}

// ListLanguageTracks returns all language tracks for a user, most recently updated first.
func (r *Repo) ListLanguageTracks(ctx context.Context, userID string) (tracks []domain.LanguageTrack, retErr error) {
	const q = `
SELECT user_id, target_language, workspace_dir, conversation_id,
       turn_count, overall_rating, silo_digest, created_at, updated_at
FROM language_tracks
WHERE user_id = ?
ORDER BY updated_at DESC, target_language ASC;
`
	rows, err := r.db.QueryContext(ctx, q, strings.TrimSpace(userID))
	if err != nil {
		return nil, fmt.Errorf("list language tracks for %s: %w", userID, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close language tracks rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		var (
			t          domain.LanguageTrack
			createdRaw string
			updatedRaw string
		)
		if err := rows.Scan(
			&t.UserID,
			&t.TargetLanguage,
			&t.WorkspaceDir,
			&t.ConversationID,
			&t.TurnCount,
			&t.OverallRating,
			&t.SiloDigest,
			&createdRaw,
			&updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("scan language track: %w", err)
		}
		if t.CreatedAt, err = parseTime(createdRaw); err != nil {
			return nil, fmt.Errorf("parse track created_at: %w", err)
		}
		if t.UpdatedAt, err = parseTime(updatedRaw); err != nil {
			return nil, fmt.Errorf("parse track updated_at: %w", err)
		}
		tracks = append(tracks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate language tracks: %w", err)
	}
	return tracks, nil
}

// UpsertConceptMastery inserts or updates a longitudinal concept mastery record.
func (r *Repo) UpsertConceptMastery(ctx context.Context, rec domain.ConceptMasteryRecord) error {
	rec.UserID = strings.TrimSpace(rec.UserID)
	rec.TargetLanguage = domain.SanitizeLanguageSlug(rec.TargetLanguage)
	rec.ConceptSlug = strings.TrimSpace(rec.ConceptSlug)
	rec.Status = strings.TrimSpace(rec.Status)
	if rec.Status == "" {
		rec.Status = "learn"
	}

	if err := rec.Validate(); err != nil {
		return fmt.Errorf("upsert concept mastery: %w", err)
	}

	seenAt := rec.LastSeenAt.UTC()
	if seenAt.IsZero() {
		seenAt = time.Now().UTC()
	}

	const q = `
INSERT INTO concept_mastery (
	user_id, target_language, concept_slug, rating, status,
	attempts, friction_count, last_seen_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(user_id, target_language, concept_slug) DO UPDATE SET
	rating = CASE
		WHEN excluded.attempts > 0 THEN excluded.rating
		ELSE MAX(concept_mastery.rating, excluded.rating)
	END,
	status = CASE
		WHEN excluded.attempts > 0 THEN excluded.status
		WHEN concept_mastery.status IN ('mastered', 'skip') THEN concept_mastery.status
		ELSE excluded.status
	END,
	attempts       = concept_mastery.attempts + excluded.attempts,
	friction_count = concept_mastery.friction_count + excluded.friction_count,
	last_seen_at   = excluded.last_seen_at;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		rec.UserID,
		rec.TargetLanguage,
		rec.ConceptSlug,
		rec.Rating,
		rec.Status,
		rec.Attempts,
		rec.FrictionCount,
		formatTime(seenAt),
	); err != nil {
		return fmt.Errorf("upsert concept mastery (%s, %s, %s): %w", rec.UserID, rec.TargetLanguage, rec.ConceptSlug, err)
	}
	return nil
}

// ListConceptMastery lists all concept mastery records for a user's language silo.
func (r *Repo) ListConceptMastery(ctx context.Context, userID, targetLanguage string) (records []domain.ConceptMasteryRecord, retErr error) {
	const q = `
SELECT user_id, target_language, concept_slug, rating, status,
       attempts, friction_count, last_seen_at
FROM concept_mastery
WHERE user_id = ? AND target_language = ?
ORDER BY rating ASC, concept_slug ASC;
`
	rows, err := r.db.QueryContext(ctx, q, strings.TrimSpace(userID), domain.SanitizeLanguageSlug(targetLanguage))
	if err != nil {
		return nil, fmt.Errorf("list concept mastery: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close concept mastery rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		var (
			rec     domain.ConceptMasteryRecord
			seenRaw string
		)
		if err := rows.Scan(
			&rec.UserID,
			&rec.TargetLanguage,
			&rec.ConceptSlug,
			&rec.Rating,
			&rec.Status,
			&rec.Attempts,
			&rec.FrictionCount,
			&seenRaw,
		); err != nil {
			return nil, fmt.Errorf("scan concept mastery: %w", err)
		}
		if rec.LastSeenAt, err = parseTime(seenRaw); err != nil {
			return nil, fmt.Errorf("parse concept last_seen_at: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate concept mastery: %w", err)
	}
	return records, nil
}

// AddMemoryEntry inserts a distilled memory observation indexed by FTS5.
func (r *Repo) AddMemoryEntry(ctx context.Context, entry domain.MemoryEntry) error {
	entry.ID = strings.TrimSpace(entry.ID)
	entry.UserID = strings.TrimSpace(entry.UserID)
	entry.TargetLanguage = domain.SanitizeLanguageSlug(entry.TargetLanguage)
	entry.Kind = strings.TrimSpace(entry.Kind)
	entry.ConceptSlug = strings.TrimSpace(entry.ConceptSlug)
	entry.Title = strings.TrimSpace(entry.Title)
	entry.Summary = strings.TrimSpace(entry.Summary)

	if err := entry.Validate(); err != nil {
		return fmt.Errorf("add memory entry: %w", err)
	}

	createdAt := entry.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	const q = `
INSERT INTO memory_entries (
	id, user_id, target_language, kind, concept_slug,
	title, summary, rating_delta, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	concept_slug = excluded.concept_slug,
	title        = excluded.title,
	summary      = excluded.summary,
	rating_delta = excluded.rating_delta
WHERE memory_entries.user_id = excluded.user_id
  AND memory_entries.target_language = excluded.target_language;
`
	res, err := r.db.ExecContext(
		ctx, q,
		entry.ID,
		entry.UserID,
		entry.TargetLanguage,
		entry.Kind,
		entry.ConceptSlug,
		entry.Title,
		entry.Summary,
		entry.RatingDelta,
		formatTime(createdAt),
	)
	if err != nil {
		return fmt.Errorf("add memory entry %s: %w", entry.ID, err)
	}
	if affected, affErr := res.RowsAffected(); affErr == nil && affected == 0 {
		return fmt.Errorf("add memory entry %s: id already belongs to another silo", entry.ID)
	}
	return nil
}

// SearchMemoryEntries retrieves up to limit distilled memories for (userID, targetLanguage).
// When query produces valid FTS5 tokens, it searches memory_entries_fts first; if
// query is empty or returns zero hits, it falls back to the most recent entries.
func (r *Repo) SearchMemoryEntries(ctx context.Context, userID, targetLanguage, query string, limit int) (entries []domain.MemoryEntry, retErr error) {
	userID = strings.TrimSpace(userID)
	lang := domain.SanitizeLanguageSlug(targetLanguage)
	if limit <= 0 {
		limit = 8
	}
	if limit > 30 {
		limit = 30
	}

	ftsQuery := buildFTS5Query(query)
	if ftsQuery != "" {
		const ftsSQL = `
SELECT m.id, m.user_id, m.target_language, m.kind, m.concept_slug,
       m.title, m.summary, m.rating_delta, m.created_at
FROM memory_entries_fts
JOIN memory_entries m ON m.seq = memory_entries_fts.rowid
WHERE memory_entries_fts MATCH ?
  AND m.user_id = ?
  AND m.target_language = ?
ORDER BY bm25(memory_entries_fts), m.created_at DESC
LIMIT ?;
`
		found, err := r.queryMemoryEntries(ctx, ftsSQL, ftsQuery, userID, lang, limit)
		if err != nil {
			return nil, fmt.Errorf("search memory entries fts: %w", err)
		}
		if len(found) > 0 {
			return found, nil
		}
	}

	const recentSQL = `
SELECT id, user_id, target_language, kind, concept_slug,
       title, summary, rating_delta, created_at
FROM memory_entries
WHERE user_id = ? AND target_language = ?
ORDER BY created_at DESC, seq DESC
LIMIT ?;
`
	found, err := r.queryMemoryEntries(ctx, recentSQL, userID, lang, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent memory entries: %w", err)
	}
	return found, nil
}

func (r *Repo) queryMemoryEntries(ctx context.Context, q string, args ...any) (entries []domain.MemoryEntry, retErr error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close memory entries rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		var (
			m          domain.MemoryEntry
			createdRaw string
		)
		if err := rows.Scan(
			&m.ID,
			&m.UserID,
			&m.TargetLanguage,
			&m.Kind,
			&m.ConceptSlug,
			&m.Title,
			&m.Summary,
			&m.RatingDelta,
			&createdRaw,
		); err != nil {
			return nil, fmt.Errorf("scan memory entry: %w", err)
		}
		if m.CreatedAt, err = parseTime(createdRaw); err != nil {
			return nil, fmt.Errorf("parse memory created_at: %w", err)
		}
		entries = append(entries, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate memory entries: %w", err)
	}
	return entries, nil
}

// GetAppSetting reads a persisted runtime setting from SQLite.
func (r *Repo) GetAppSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?;`, strings.TrimSpace(key)).Scan(&val)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("get app setting %q: %w", key, err)
	}
	return val, nil
}

// SetAppSetting upserts a persisted runtime setting in SQLite.
func (r *Repo) SetAppSetting(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("setting key is required")
	}
	const q = `
INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;
`
	if _, err := r.db.ExecContext(ctx, q, key, strings.TrimSpace(value), formatTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("set app setting %q: %w", key, err)
	}
	return nil
}

const (
	appSettingAgyAuthConnected = "agy_auth_connected"
	appSettingAgyAuthMessage   = "agy_auth_message"
	appSettingAgyAuthCheckedAt = "agy_auth_checked_at"
)

// AgyAuthRecord represents the persisted Antigravity CLI login status stored in SQLite.
type AgyAuthRecord struct {
	Connected bool
	Message   string
	CheckedAt time.Time
}

// GetAgyAuthState loads the persisted Antigravity CLI login status from app_settings
// in a single query to avoid torn reads across keys.
// Returns (zero, false, nil) when no status has been recorded yet.
func (r *Repo) GetAgyAuthState(ctx context.Context) (AgyAuthRecord, bool, error) {
	const q = `
SELECT key, value
FROM app_settings
WHERE key IN (?, ?, ?);
`
	rows, err := r.db.QueryContext(ctx, q, appSettingAgyAuthConnected, appSettingAgyAuthMessage, appSettingAgyAuthCheckedAt)
	if err != nil {
		return AgyAuthRecord{}, false, fmt.Errorf("query agy auth state: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var (
		rec   AgyAuthRecord
		found bool
	)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return AgyAuthRecord{}, false, fmt.Errorf("scan agy auth state: %w", err)
		}
		switch k {
		case appSettingAgyAuthConnected:
			found = true
			rec.Connected = v == "1" || strings.EqualFold(v, "true")
		case appSettingAgyAuthMessage:
			rec.Message = v
		case appSettingAgyAuthCheckedAt:
			if v != "" {
				if ts, parseErr := parseTime(v); parseErr == nil {
					rec.CheckedAt = ts
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return AgyAuthRecord{}, false, fmt.Errorf("iterate agy auth state: %w", err)
	}
	if !found {
		return AgyAuthRecord{}, false, nil
	}
	return rec, true, nil
}

// SaveAgyAuthState atomically persists the Antigravity CLI login status in app_settings.
func (r *Repo) SaveAgyAuthState(ctx context.Context, rec AgyAuthRecord) (retErr error) {
	checkedAt := rec.CheckedAt.UTC()
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}
	nowStr := formatTime(time.Now().UTC())
	connectedStr := "0"
	if rec.Connected {
		connectedStr = "1"
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save agy auth state: %w", err)
	}
	defer rollbackTx(tx, &retErr)

	const q = `
INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;
`
	entries := [][2]string{
		{appSettingAgyAuthConnected, connectedStr},
		{appSettingAgyAuthMessage, strings.TrimSpace(rec.Message)},
		{appSettingAgyAuthCheckedAt, formatTime(checkedAt)},
	}
	for _, kv := range entries {
		if _, err := tx.ExecContext(ctx, q, kv[0], kv[1], nowStr); err != nil {
			return fmt.Errorf("save agy auth setting %q: %w", kv[0], err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save agy auth state: %w", err)
	}
	return nil
}

// SaveAgyRuntimeSettings atomically persists agy_model, agy_effort, and agy_mode
// inside a single SQLite transaction.
func (r *Repo) SaveAgyRuntimeSettings(ctx context.Context, model, effort, mode string) (retErr error) {
	nowStr := formatTime(time.Now().UTC())
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save agy runtime settings: %w", err)
	}
	defer rollbackTx(tx, &retErr)

	const q = `
INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;
`
	entries := [][2]string{
		{"agy_model", strings.TrimSpace(model)},
		{"agy_effort", strings.TrimSpace(effort)},
		{"agy_mode", strings.TrimSpace(mode)},
	}
	for _, kv := range entries {
		if _, err := tx.ExecContext(ctx, q, kv[0], kv[1], nowStr); err != nil {
			return fmt.Errorf("save agy runtime setting %q: %w", kv[0], err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save agy runtime settings: %w", err)
	}
	return nil
}
