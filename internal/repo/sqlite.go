package repo

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	google_sub TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	email TEXT NOT NULL UNIQUE,
	avatar_url TEXT NOT NULL DEFAULT '',
	gemini_access INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS profiles (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	focus_field TEXT NOT NULL DEFAULT '',
	industry TEXT NOT NULL DEFAULT '',
	target_language TEXT NOT NULL DEFAULT '',
	current_stack_json TEXT NOT NULL,
	language_experience_json TEXT NOT NULL DEFAULT '[]',
	skill_levels_json TEXT NOT NULL DEFAULT '{}',
	experience TEXT NOT NULL,
	experience_years INTEGER NOT NULL DEFAULT 0,
	exam_duration_mins INTEGER NOT NULL DEFAULT 60,
	target_goal TEXT NOT NULL,
	target_docs TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS gap_analyses (
	profile_id TEXT PRIMARY KEY,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	diff_count INTEGER NOT NULL DEFAULT 0,
	learn_count INTEGER NOT NULL DEFAULT 0,
	items_json TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY (profile_id) REFERENCES profiles(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS learning_paths (
	id TEXT PRIMARY KEY,
	profile_id TEXT,
	capstone_project TEXT NOT NULL,
	total_mins INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY (profile_id) REFERENCES profiles(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS learning_steps (
	path_id TEXT NOT NULL,
	id TEXT NOT NULL,
	step_order INTEGER NOT NULL,
	title TEXT NOT NULL,
	duration_mins INTEGER NOT NULL,
	step_type TEXT NOT NULL,
	prerequisites_json TEXT NOT NULL DEFAULT '[]',
	mental_model_note TEXT NOT NULL DEFAULT '',
	kata_prompt TEXT NOT NULL,
	feynman_question TEXT NOT NULL,
	status TEXT NOT NULL,
	study_sections_json TEXT NOT NULL DEFAULT '[]',
	mastery_questions_json TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (path_id, id),
	FOREIGN KEY (path_id) REFERENCES learning_paths(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_learning_steps_path_order
	ON learning_steps(path_id, step_order);

CREATE TABLE IF NOT EXISTS friction_logs (
	id TEXT PRIMARY KEY,
	path_id TEXT NOT NULL,
	step_id TEXT NOT NULL,
	blocker TEXT NOT NULL,
	hint TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	FOREIGN KEY (path_id) REFERENCES learning_paths(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_friction_logs_path_created
	ON friction_logs(path_id, created_at);

CREATE TABLE IF NOT EXISTS diagnostic_exams (
	id TEXT PRIMARY KEY,
	schema_version TEXT NOT NULL DEFAULT '2.0',
	profile_id TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	target_language TEXT NOT NULL,
	duration_mins INTEGER NOT NULL DEFAULT 60,
	total_points INTEGER NOT NULL DEFAULT 0,
	summary TEXT NOT NULL DEFAULT '',
	questions_json TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_diagnostic_exams_profile
	ON diagnostic_exams(profile_id, created_at);

CREATE INDEX IF NOT EXISTS idx_diagnostic_exams_user
	ON diagnostic_exams(user_id, created_at);

CREATE TABLE IF NOT EXISTS exam_results (
	exam_id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL DEFAULT '',
	overall_score INTEGER NOT NULL DEFAULT 0,
	readiness_summary TEXT NOT NULL,
	known_concepts_json TEXT NOT NULL DEFAULT '[]',
	missing_concepts_json TEXT NOT NULL DEFAULT '[]',
	concept_mastery_json TEXT NOT NULL DEFAULT '[]',
	question_feedback_json TEXT NOT NULL DEFAULT '[]',
	recommended_focus TEXT NOT NULL DEFAULT '',
	graded_at TEXT NOT NULL,
	FOREIGN KEY (exam_id) REFERENCES diagnostic_exams(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS kb_sources (
	id TEXT PRIMARY KEY,
	language TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	base_url TEXT NOT NULL,
	etag TEXT NOT NULL DEFAULT '',
	chunk_count INTEGER NOT NULL DEFAULT 0,
	synced_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS kb_chunks (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	source_id TEXT NOT NULL,
	language TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL,
	heading_path TEXT NOT NULL,
	concept_slug TEXT NOT NULL,
	summary_md TEXT NOT NULL,
	core_apis_json TEXT NOT NULL DEFAULT '[]',
	idioms_json TEXT NOT NULL DEFAULT '[]',
	gotchas_json TEXT NOT NULL DEFAULT '[]',
	kata_hook TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL,
	FOREIGN KEY (source_id) REFERENCES kb_sources(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_kb_chunks_language_concept
	ON kb_chunks(language, concept_slug);

CREATE INDEX IF NOT EXISTS idx_kb_chunks_source_id
	ON kb_chunks(source_id);

CREATE VIRTUAL TABLE IF NOT EXISTS kb_chunks_fts USING fts5(
	heading_path,
	concept_slug,
	summary_md,
	core_apis_json,
	idioms_json,
	gotchas_json,
	kata_hook,
	content='kb_chunks',
	content_rowid='seq',
	tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS kb_chunks_ai AFTER INSERT ON kb_chunks BEGIN
	INSERT INTO kb_chunks_fts(rowid, heading_path, concept_slug, summary_md, core_apis_json, idioms_json, gotchas_json, kata_hook)
	VALUES (new.seq, new.heading_path, new.concept_slug, new.summary_md, new.core_apis_json, new.idioms_json, new.gotchas_json, new.kata_hook);
END;

CREATE TRIGGER IF NOT EXISTS kb_chunks_ad AFTER DELETE ON kb_chunks BEGIN
	INSERT INTO kb_chunks_fts(kb_chunks_fts, rowid, heading_path, concept_slug, summary_md, core_apis_json, idioms_json, gotchas_json, kata_hook)
	VALUES ('delete', old.seq, old.heading_path, old.concept_slug, old.summary_md, old.core_apis_json, old.idioms_json, old.gotchas_json, old.kata_hook);
END;

CREATE TRIGGER IF NOT EXISTS kb_chunks_au AFTER UPDATE ON kb_chunks BEGIN
	INSERT INTO kb_chunks_fts(kb_chunks_fts, rowid, heading_path, concept_slug, summary_md, core_apis_json, idioms_json, gotchas_json, kata_hook)
	VALUES ('delete', old.seq, old.heading_path, old.concept_slug, old.summary_md, old.core_apis_json, old.idioms_json, old.gotchas_json, old.kata_hook);
	INSERT INTO kb_chunks_fts(rowid, heading_path, concept_slug, summary_md, core_apis_json, idioms_json, gotchas_json, kata_hook)
	VALUES (new.seq, new.heading_path, new.concept_slug, new.summary_md, new.core_apis_json, new.idioms_json, new.gotchas_json, new.kata_hook);
END;

CREATE TABLE IF NOT EXISTS language_tracks (
	user_id TEXT NOT NULL,
	target_language TEXT NOT NULL,
	workspace_dir TEXT NOT NULL DEFAULT '',
	conversation_id TEXT NOT NULL DEFAULT '',
	turn_count INTEGER NOT NULL DEFAULT 0,
	overall_rating INTEGER NOT NULL DEFAULT 0,
	silo_digest TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (user_id, target_language)
);

CREATE TABLE IF NOT EXISTS concept_mastery (
	user_id TEXT NOT NULL,
	target_language TEXT NOT NULL,
	concept_slug TEXT NOT NULL,
	rating INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'learn',
	attempts INTEGER NOT NULL DEFAULT 0,
	friction_count INTEGER NOT NULL DEFAULT 0,
	last_seen_at TEXT NOT NULL,
	PRIMARY KEY (user_id, target_language, concept_slug)
);

CREATE INDEX IF NOT EXISTS idx_concept_mastery_track
	ON concept_mastery(user_id, target_language, rating);

CREATE TABLE IF NOT EXISTS memory_entries (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	user_id TEXT NOT NULL,
	target_language TEXT NOT NULL,
	kind TEXT NOT NULL,
	concept_slug TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL,
	rating_delta INTEGER NOT NULL DEFAULT 0,
	embedding BLOB,
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_memory_entries_track
	ON memory_entries(user_id, target_language, created_at);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_entries_fts USING fts5(
	concept_slug,
	title,
	summary,
	kind,
	content='memory_entries',
	content_rowid='seq',
	tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS memory_entries_ai AFTER INSERT ON memory_entries BEGIN
	INSERT INTO memory_entries_fts(rowid, concept_slug, title, summary, kind)
	VALUES (new.seq, new.concept_slug, new.title, new.summary, new.kind);
END;

CREATE TRIGGER IF NOT EXISTS memory_entries_ad AFTER DELETE ON memory_entries BEGIN
	INSERT INTO memory_entries_fts(memory_entries_fts, rowid, concept_slug, title, summary, kind)
	VALUES ('delete', old.seq, old.concept_slug, old.title, old.summary, old.kind);
END;

CREATE TRIGGER IF NOT EXISTS memory_entries_au AFTER UPDATE ON memory_entries BEGIN
	INSERT INTO memory_entries_fts(memory_entries_fts, rowid, concept_slug, title, summary, kind)
	VALUES ('delete', old.seq, old.concept_slug, old.title, old.summary, old.kind);
	INSERT INTO memory_entries_fts(rowid, concept_slug, title, summary, kind)
	VALUES (new.seq, new.concept_slug, new.title, new.summary, new.kind);
END;

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS certificates (
	id TEXT PRIMARY KEY,
	credential_code TEXT NOT NULL UNIQUE,
	user_id TEXT NOT NULL DEFAULT '',
	profile_id TEXT NOT NULL DEFAULT '',
	path_id TEXT NOT NULL UNIQUE,
	final_exam_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	issued_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_certificates_user
	ON certificates(user_id, issued_at);

CREATE INDEX IF NOT EXISTS idx_certificates_code
	ON certificates(credential_code);
`

var profileColumnMigrations = []string{
	"user_id TEXT NOT NULL DEFAULT ''",
	"name TEXT NOT NULL DEFAULT ''",
	"email TEXT NOT NULL DEFAULT ''",
	"focus_field TEXT NOT NULL DEFAULT ''",
	"industry TEXT NOT NULL DEFAULT ''",
	"target_language TEXT NOT NULL DEFAULT ''",
	"language_experience_json TEXT NOT NULL DEFAULT '[]'",
	"experience_years INTEGER NOT NULL DEFAULT 0",
	"exam_duration_mins INTEGER NOT NULL DEFAULT 60",
}

var diagnosticExamColumnMigrations = []string{
	"schema_version TEXT NOT NULL DEFAULT '2.0'",
	"duration_mins INTEGER NOT NULL DEFAULT 60",
	"total_points INTEGER NOT NULL DEFAULT 0",
	"exam_kind TEXT NOT NULL DEFAULT 'diagnostic'",
	"path_id TEXT NOT NULL DEFAULT ''",
}

// Open opens a pure-Go SQLite database at dsn, configures WAL mode and foreign
// keys, runs idempotent schema migrations, and returns a ready *Repo.
func Open(ctx context.Context, dsn string) (*Repo, error) {
	db, err := OpenSQLite(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return New(db), nil
}

// OpenSQLite opens a pure-Go SQLite connection, ensures the parent directory
// exists for file-backed DSNs, enables WAL and foreign keys, and runs schema
// migrations.
func OpenSQLite(ctx context.Context, dsn string) (*sql.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("open sqlite: dsn is required")
	}

	if err := ensureParentDir(dsn); err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dsn, err)
	}

	effectiveDSN := appendSQLitePragmas(dsn)
	db, err := sql.Open("sqlite", effectiveDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dsn, err)
	}

	// SQLite enforces per-connection PRAGMAs (such as foreign_keys) and allows
	// a single writer at a time; capping open connections to 1 guarantees every
	// query observes the configured PRAGMAs and avoids SQLITE_BUSY contention.
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite %q: %w", dsn, err)
	}

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, pragma := range pragmas {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply %q: %w", pragma, err)
		}
	}

	if err := Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite %q: %w", dsn, err)
	}

	return db, nil
}

func appendSQLitePragmas(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" || strings.Contains(trimmed, "_pragma=") {
		return trimmed
	}
	sep := "?"
	if strings.Contains(trimmed, "?") {
		sep = "&"
	}
	return trimmed + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
}

// Migrate applies the idempotent Athena SQLite schema and column upgrades.
func Migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("exec schema migration: %w", err)
	}
	for _, colDef := range profileColumnMigrations {
		if err := addColumnIfMissing(ctx, db, "profiles", colDef); err != nil {
			return fmt.Errorf("migrate profiles column %q: %w", colDef, err)
		}
	}
	for _, colDef := range diagnosticExamColumnMigrations {
		if err := addColumnIfMissing(ctx, db, "diagnostic_exams", colDef); err != nil {
			return fmt.Errorf("migrate diagnostic_exams column %q: %w", colDef, err)
		}
	}
	for _, colDef := range []string{
		"study_sections_json TEXT NOT NULL DEFAULT '[]'",
		"mastery_questions_json TEXT NOT NULL DEFAULT '[]'",
	} {
		if err := addColumnIfMissing(ctx, db, "learning_steps", colDef); err != nil {
			return fmt.Errorf("migrate learning_steps column %q: %w", colDef, err)
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_profiles_user_id ON profiles(user_id);`); err != nil {
		return fmt.Errorf("create idx_profiles_user_id: %w", err)
	}
	return nil
}

// addColumnIfMissing runs an ALTER TABLE ADD COLUMN statement and treats
// SQLite's "duplicate column name" error as a no-op so migrations stay idempotent.
func addColumnIfMissing(ctx context.Context, db *sql.DB, table, columnDef string) error {
	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s;", table, columnDef)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return nil
		}
		return err
	}
	return nil
}

func ensureParentDir(dsn string) error {
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		return nil
	}

	path := strings.TrimPrefix(dsn, "file:")
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	if path == "" || path == ":memory:" {
		return nil
	}

	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create db directory %q: %w", dir, err)
	}
	return nil
}
