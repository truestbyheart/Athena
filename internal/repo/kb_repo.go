package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"athena/internal/domain"
)

const maxFTS5QueryTokens = 24

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// UpsertKBSource inserts or updates a KBSource metadata record.
func (r *Repo) UpsertKBSource(ctx context.Context, src domain.KBSource) error {
	return upsertKBSourceExec(ctx, r.db, src)
}

func upsertKBSourceExec(ctx context.Context, exec sqlExecer, src domain.KBSource) error {
	src.ID = strings.TrimSpace(src.ID)
	src.Language = domain.NormalizeLanguage(src.Language)
	src.Version = strings.TrimSpace(src.Version)
	src.BaseURL = strings.TrimSpace(src.BaseURL)
	src.ETag = strings.TrimSpace(src.ETag)

	if err := src.Validate(); err != nil {
		return fmt.Errorf("upsert kb source: %w", err)
	}

	syncedAt := src.SyncedAt.UTC()
	if syncedAt.IsZero() {
		syncedAt = time.Now().UTC()
	}

	const q = `
INSERT INTO kb_sources (
	id, language, version, kind, base_url, etag, chunk_count, synced_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	language    = excluded.language,
	version     = excluded.version,
	kind        = excluded.kind,
	base_url    = excluded.base_url,
	etag        = excluded.etag,
	chunk_count = CASE
		WHEN excluded.chunk_count > 0 THEN excluded.chunk_count
		ELSE kb_sources.chunk_count
	END,
	synced_at   = excluded.synced_at;
`
	if _, err := exec.ExecContext(
		ctx, q,
		src.ID,
		src.Language,
		src.Version,
		string(src.Kind),
		src.BaseURL,
		src.ETag,
		src.ChunkCount,
		formatTime(syncedAt),
	); err != nil {
		return fmt.Errorf("upsert kb source %s: %w", src.ID, err)
	}
	return nil
}

// GetKBSource loads a KBSource by ID.
func (r *Repo) GetKBSource(ctx context.Context, id string) (domain.KBSource, error) {
	const q = `
SELECT id, language, version, kind, base_url, etag, chunk_count, synced_at
FROM kb_sources
WHERE id = ?;
`
	src, err := scanKBSource(r.db.QueryRowContext(ctx, q, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.KBSource{}, fmt.Errorf("get kb source %s: %w", id, ErrNotFound)
		}
		return domain.KBSource{}, fmt.Errorf("get kb source %s: %w", id, err)
	}
	return src, nil
}

// ListKBSources returns all KBSource records ordered by language and ID.
func (r *Repo) ListKBSources(ctx context.Context) (sources []domain.KBSource, retErr error) {
	const q = `
SELECT id, language, version, kind, base_url, etag, chunk_count, synced_at
FROM kb_sources
ORDER BY language ASC, id ASC;
`
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list kb sources: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close kb sources rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		src, err := scanKBSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kb source: %w", err)
		}
		sources = append(sources, src)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kb sources: %w", err)
	}
	return sources, nil
}

// UpsertKBChunks atomically inserts or updates chunks for sourceID and updates
// kb_sources.chunk_count to the exact persisted count for that source.
func (r *Repo) UpsertKBChunks(ctx context.Context, sourceID string, chunks []domain.KBChunk) (retErr error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return fmt.Errorf("upsert kb chunks: source_id is required")
	}

	now := time.Now().UTC()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx upsert kb chunks for %s: %w", sourceID, err)
	}
	defer rollbackTx(tx, &retErr)

	if _, err := upsertKBChunksTx(ctx, tx, sourceID, chunks, now); err != nil {
		return err
	}

	const updateCountQ = `
UPDATE kb_sources
SET chunk_count = (SELECT COUNT(*) FROM kb_chunks WHERE source_id = ?),
    synced_at = ?
WHERE id = ?;
`
	res, err := tx.ExecContext(ctx, updateCountQ, sourceID, formatTime(now), sourceID)
	if err != nil {
		return fmt.Errorf("update kb source %s chunk_count: %w", sourceID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected updating kb source %s chunk_count: %w", sourceID, err)
	}
	if affected == 0 {
		return fmt.Errorf("upsert kb chunks for %s: %w", sourceID, ErrNotFound)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit upsert kb chunks for %s: %w", sourceID, err)
	}
	return nil
}

// SyncKBSource atomically upserts src, upserts all chunks, prunes stale chunks
// belonging to src.ID, and recomputes kb_sources.chunk_count in a single
// transaction. Empty chunks are refused so an empty upstream fetch never wipes
// an existing KB source.
func (r *Repo) SyncKBSource(ctx context.Context, src domain.KBSource, chunks []domain.KBChunk) (deleted int64, retErr error) {
	src.ID = strings.TrimSpace(src.ID)
	if len(chunks) == 0 {
		return 0, fmt.Errorf("sync kb source %q: chunks must not be empty", src.ID)
	}

	now := time.Now().UTC()
	if src.SyncedAt.IsZero() {
		src.SyncedAt = now
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx sync kb source %s: %w", src.ID, err)
	}
	defer rollbackTx(tx, &retErr)

	if err := upsertKBSourceExec(ctx, tx, src); err != nil {
		return 0, fmt.Errorf("sync kb source %s: %w", src.ID, err)
	}

	keepIDs, err := upsertKBChunksTx(ctx, tx, src.ID, chunks, now)
	if err != nil {
		return 0, fmt.Errorf("sync kb source %s: %w", src.ID, err)
	}

	deleted, err = deleteStaleKBChunksTx(ctx, tx, src.ID, keepIDs)
	if err != nil {
		return 0, fmt.Errorf("sync kb source %s: %w", src.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit sync kb source %s: %w", src.ID, err)
	}
	return deleted, nil
}

func upsertKBChunksTx(ctx context.Context, tx *sql.Tx, sourceID string, chunks []domain.KBChunk, now time.Time) ([]string, error) {
	const upsertQ = `
INSERT INTO kb_chunks (
	id, source_id, language, version, url, heading_path, concept_slug,
	summary_md, core_apis_json, idioms_json, gotchas_json, kata_hook,
	content_hash, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	language       = excluded.language,
	version        = excluded.version,
	url            = excluded.url,
	heading_path   = excluded.heading_path,
	concept_slug   = excluded.concept_slug,
	summary_md     = excluded.summary_md,
	core_apis_json = excluded.core_apis_json,
	idioms_json    = excluded.idioms_json,
	gotchas_json   = excluded.gotchas_json,
	kata_hook      = excluded.kata_hook,
	content_hash   = excluded.content_hash,
	updated_at     = excluded.updated_at
WHERE kb_chunks.source_id = excluded.source_id;
`
	keepIDs := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		chunk.ID = strings.TrimSpace(chunk.ID)
		chunk.SourceID = sourceID
		chunk.Language = domain.NormalizeLanguage(chunk.Language)
		chunk.Version = strings.TrimSpace(chunk.Version)
		chunk.URL = strings.TrimSpace(chunk.URL)
		chunk.HeadingPath = strings.TrimSpace(chunk.HeadingPath)
		chunk.ConceptSlug = strings.TrimSpace(chunk.ConceptSlug)
		chunk.SummaryMD = strings.TrimSpace(chunk.SummaryMD)
		chunk.KataHook = strings.TrimSpace(chunk.KataHook)
		chunk.ContentHash = strings.TrimSpace(chunk.ContentHash)

		if err := chunk.Validate(); err != nil {
			return nil, fmt.Errorf("upsert kb chunks for %s[%d]: %w", sourceID, i, err)
		}

		updatedAt := chunk.UpdatedAt.UTC()
		if updatedAt.IsZero() {
			updatedAt = now
		}

		coreAPIsJSON, err := marshalStringSlice(chunk.CoreAPIs)
		if err != nil {
			return nil, fmt.Errorf("marshal core_apis for kb chunk %s: %w", chunk.ID, err)
		}
		idiomsJSON, err := marshalStringSlice(chunk.Idioms)
		if err != nil {
			return nil, fmt.Errorf("marshal idioms for kb chunk %s: %w", chunk.ID, err)
		}
		gotchasJSON, err := marshalStringSlice(chunk.Gotchas)
		if err != nil {
			return nil, fmt.Errorf("marshal gotchas for kb chunk %s: %w", chunk.ID, err)
		}

		res, err := tx.ExecContext(
			ctx, upsertQ,
			chunk.ID,
			chunk.SourceID,
			chunk.Language,
			chunk.Version,
			chunk.URL,
			chunk.HeadingPath,
			chunk.ConceptSlug,
			chunk.SummaryMD,
			coreAPIsJSON,
			idiomsJSON,
			gotchasJSON,
			chunk.KataHook,
			chunk.ContentHash,
			formatTime(updatedAt),
		)
		if err != nil {
			return nil, fmt.Errorf("upsert kb chunk %s for source %s: %w", chunk.ID, sourceID, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("rows affected upserting kb chunk %s for source %s: %w", chunk.ID, sourceID, err)
		}
		if affected == 0 {
			return nil, fmt.Errorf("upsert kb chunk %s for source %s: chunk id already belongs to another source", chunk.ID, sourceID)
		}
		keepIDs = append(keepIDs, chunk.ID)
	}
	return keepIDs, nil
}

// DeleteStaleKBChunks deletes all chunks belonging to sourceID whose IDs are
// not in keepIDs, updates kb_sources.chunk_count, and returns the number of
// deleted chunks.
func (r *Repo) DeleteStaleKBChunks(ctx context.Context, sourceID string, keepIDs []string) (deleted int64, retErr error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return 0, fmt.Errorf("delete stale kb chunks: source_id is required")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx delete stale kb chunks for %s: %w", sourceID, err)
	}
	defer rollbackTx(tx, &retErr)

	deleted, err = deleteStaleKBChunksTx(ctx, tx, sourceID, keepIDs)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit delete stale kb chunks for %s: %w", sourceID, err)
	}
	return deleted, nil
}

func deleteStaleKBChunksTx(ctx context.Context, tx *sql.Tx, sourceID string, keepIDs []string) (deleted int64, retErr error) {
	cleanedKeep := make([]string, 0, len(keepIDs))
	seen := make(map[string]struct{}, len(keepIDs))
	for _, id := range keepIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		cleanedKeep = append(cleanedKeep, trimmed)
	}

	var (
		res sql.Result
		err error
	)
	if len(cleanedKeep) == 0 {
		res, err = tx.ExecContext(ctx, `DELETE FROM kb_chunks WHERE source_id = ?;`, sourceID)
		if err != nil {
			return 0, fmt.Errorf("delete stale kb chunks for %s: %w", sourceID, err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS _kb_keep (id TEXT PRIMARY KEY);`); err != nil {
			return 0, fmt.Errorf("create temp _kb_keep for %s: %w", sourceID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM _kb_keep;`); err != nil {
			return 0, fmt.Errorf("clear temp _kb_keep for %s: %w", sourceID, err)
		}

		stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO _kb_keep (id) VALUES (?);`)
		if err != nil {
			return 0, fmt.Errorf("prepare insert _kb_keep for %s: %w", sourceID, err)
		}
		for _, id := range cleanedKeep {
			if _, err := stmt.ExecContext(ctx, id); err != nil {
				_ = stmt.Close()
				return 0, fmt.Errorf("insert _kb_keep %s for %s: %w", id, sourceID, err)
			}
		}
		if err := stmt.Close(); err != nil {
			return 0, fmt.Errorf("close _kb_keep statement for %s: %w", sourceID, err)
		}

		res, err = tx.ExecContext(
			ctx,
			`DELETE FROM kb_chunks WHERE source_id = ? AND id NOT IN (SELECT id FROM _kb_keep);`,
			sourceID,
		)
		if err != nil {
			return 0, fmt.Errorf("delete stale kb chunks for %s: %w", sourceID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM _kb_keep;`); err != nil {
			return 0, fmt.Errorf("cleanup temp _kb_keep for %s: %w", sourceID, err)
		}
	}

	deleted, err = res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected deleting stale kb chunks for %s: %w", sourceID, err)
	}

	const updateCountQ = `
UPDATE kb_sources
SET chunk_count = (SELECT COUNT(*) FROM kb_chunks WHERE source_id = ?)
WHERE id = ?;
`
	if _, err := tx.ExecContext(ctx, updateCountQ, sourceID, sourceID); err != nil {
		return 0, fmt.Errorf("recalculate chunk_count for kb source %s: %w", sourceID, err)
	}
	return deleted, nil
}

// SearchKB retrieves KB chunks matching q. When q.Query contains searchable
// tokens, it uses FTS5 BM25 ranking over kb_chunks_fts; otherwise it falls
// back to an ordered query on kb_chunks.
func (r *Repo) SearchKB(ctx context.Context, q domain.KBSearchQuery) (results []domain.KBSearchResult, retErr error) {
	q = q.Normalize()

	concepts := normalizeConceptFilter(q.Concepts)
	ftsExpr := buildFTS5Query(q.Query)

	if ftsExpr == "" {
		return r.listKBChunksFiltered(ctx, q.Language, concepts, q.Limit)
	}

	var (
		where []string
		args  []any
	)
	where = append(where, "kb_chunks_fts MATCH ?")
	args = append(args, ftsExpr)

	if q.Language != "" {
		where = append(where, "c.language = ?")
		args = append(args, q.Language)
	}
	if len(concepts) > 0 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(concepts)), ",")
		where = append(where, fmt.Sprintf("LOWER(c.concept_slug) IN (%s)", placeholders))
		for _, slug := range concepts {
			args = append(args, slug)
		}
	}

	args = append(args, q.Limit)

	sqlQ := fmt.Sprintf(`
SELECT
	c.id, c.source_id, c.language, c.version, c.url, c.heading_path,
	c.concept_slug, c.summary_md, c.core_apis_json, c.idioms_json,
	c.gotchas_json, c.kata_hook, c.content_hash, c.updated_at,
	bm25(kb_chunks_fts, 3.0, 3.0, 1.0, 2.5, 1.5, 1.5, 1.0) AS rank
FROM kb_chunks_fts
INNER JOIN kb_chunks c ON c.seq = kb_chunks_fts.rowid
WHERE %s
ORDER BY rank ASC, c.updated_at DESC, c.id ASC
LIMIT ?;
`, strings.Join(where, " AND "))

	rows, err := r.db.QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil, fmt.Errorf("search kb (fts5): %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close kb search rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		chunk, rank, err := scanKBChunkWithRank(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kb search result: %w", err)
		}
		results = append(results, domain.KBSearchResult{
			Chunk: chunk,
			Score: -rank,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kb search results: %w", err)
	}
	return results, nil
}

func (r *Repo) listKBChunksFiltered(ctx context.Context, language string, concepts []string, limit int) (results []domain.KBSearchResult, retErr error) {
	var (
		where []string
		args  []any
	)
	if language != "" {
		where = append(where, "c.language = ?")
		args = append(args, language)
	}
	if len(concepts) > 0 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(concepts)), ",")
		where = append(where, fmt.Sprintf("LOWER(c.concept_slug) IN (%s)", placeholders))
		for _, slug := range concepts {
			args = append(args, slug)
		}
	}

	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)

	sqlQ := fmt.Sprintf(`
SELECT
	c.id, c.source_id, c.language, c.version, c.url, c.heading_path,
	c.concept_slug, c.summary_md, c.core_apis_json, c.idioms_json,
	c.gotchas_json, c.kata_hook, c.content_hash, c.updated_at
FROM kb_chunks c
%s
ORDER BY c.updated_at DESC, c.id ASC
LIMIT ?;
`, whereClause)

	rows, err := r.db.QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil, fmt.Errorf("list kb chunks: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close kb chunks rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		chunk, err := scanKBChunk(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kb chunk: %w", err)
		}
		results = append(results, domain.KBSearchResult{Chunk: chunk})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kb chunks: %w", err)
	}
	return results, nil
}

// buildFTS5Query extracts unicode letter/digit tokens from raw and formats
// them as double-quoted OR-joined FTS5 terms. Punctuation, quotes, slashes,
// operators (-, :, *, ", /), and FTS5 keywords (AND, OR, NOT, NEAR) can never
// trigger an FTS5 syntax error. Returns "" if no searchable tokens remain.
func buildFTS5Query(raw string) string {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(tokens) == 0 {
		return ""
	}

	seen := make(map[string]struct{}, len(tokens))
	quoted := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		key := strings.ToLower(tok)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		quoted = append(quoted, `"`+tok+`"`)
		if len(quoted) >= maxFTS5QueryTokens {
			break
		}
	}
	return strings.Join(quoted, " OR ")
}

func normalizeConceptFilter(concepts []string) []string {
	if len(concepts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(concepts))
	out := make([]string, 0, len(concepts))
	for _, c := range concepts {
		slug := strings.ToLower(strings.TrimSpace(c))
		if slug == "" {
			continue
		}
		if _, dup := seen[slug]; dup {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	return out
}

func marshalStringSlice(items []string) (string, error) {
	if items == nil {
		items = []string{}
	}
	data, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func scanKBSource(s rowScanner) (domain.KBSource, error) {
	var (
		src         domain.KBSource
		kindRaw     string
		syncedAtRaw string
	)
	if err := s.Scan(
		&src.ID,
		&src.Language,
		&src.Version,
		&kindRaw,
		&src.BaseURL,
		&src.ETag,
		&src.ChunkCount,
		&syncedAtRaw,
	); err != nil {
		return domain.KBSource{}, err
	}
	src.Kind = domain.KBSourceKind(kindRaw)
	syncedAt, err := parseTime(syncedAtRaw)
	if err != nil {
		return domain.KBSource{}, fmt.Errorf("parse kb source %s synced_at: %w", src.ID, err)
	}
	src.SyncedAt = syncedAt
	return src, nil
}

func scanKBChunk(s rowScanner) (domain.KBChunk, error) {
	var (
		chunk        domain.KBChunk
		coreAPIsJSON string
		idiomsJSON   string
		gotchasJSON  string
		updatedAtRaw string
	)
	if err := s.Scan(
		&chunk.ID,
		&chunk.SourceID,
		&chunk.Language,
		&chunk.Version,
		&chunk.URL,
		&chunk.HeadingPath,
		&chunk.ConceptSlug,
		&chunk.SummaryMD,
		&coreAPIsJSON,
		&idiomsJSON,
		&gotchasJSON,
		&chunk.KataHook,
		&chunk.ContentHash,
		&updatedAtRaw,
	); err != nil {
		return domain.KBChunk{}, err
	}
	if err := hydrateKBChunkFields(&chunk, coreAPIsJSON, idiomsJSON, gotchasJSON, updatedAtRaw); err != nil {
		return domain.KBChunk{}, err
	}
	return chunk, nil
}

func scanKBChunkWithRank(s rowScanner) (domain.KBChunk, float64, error) {
	var (
		chunk        domain.KBChunk
		coreAPIsJSON string
		idiomsJSON   string
		gotchasJSON  string
		updatedAtRaw string
		rank         float64
	)
	if err := s.Scan(
		&chunk.ID,
		&chunk.SourceID,
		&chunk.Language,
		&chunk.Version,
		&chunk.URL,
		&chunk.HeadingPath,
		&chunk.ConceptSlug,
		&chunk.SummaryMD,
		&coreAPIsJSON,
		&idiomsJSON,
		&gotchasJSON,
		&chunk.KataHook,
		&chunk.ContentHash,
		&updatedAtRaw,
		&rank,
	); err != nil {
		return domain.KBChunk{}, 0, err
	}
	if err := hydrateKBChunkFields(&chunk, coreAPIsJSON, idiomsJSON, gotchasJSON, updatedAtRaw); err != nil {
		return domain.KBChunk{}, 0, err
	}
	return chunk, rank, nil
}

func hydrateKBChunkFields(chunk *domain.KBChunk, coreAPIsJSON, idiomsJSON, gotchasJSON, updatedAtRaw string) error {
	if err := json.Unmarshal([]byte(coreAPIsJSON), &chunk.CoreAPIs); err != nil {
		return fmt.Errorf("unmarshal core_apis for kb chunk %s: %w", chunk.ID, err)
	}
	if err := json.Unmarshal([]byte(idiomsJSON), &chunk.Idioms); err != nil {
		return fmt.Errorf("unmarshal idioms for kb chunk %s: %w", chunk.ID, err)
	}
	if err := json.Unmarshal([]byte(gotchasJSON), &chunk.Gotchas); err != nil {
		return fmt.Errorf("unmarshal gotchas for kb chunk %s: %w", chunk.ID, err)
	}
	updatedAt, err := parseTime(updatedAtRaw)
	if err != nil {
		return fmt.Errorf("parse updated_at for kb chunk %s: %w", chunk.ID, err)
	}
	chunk.UpdatedAt = updatedAt
	return nil
}
