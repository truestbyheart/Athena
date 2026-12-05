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
CREATE TABLE IF NOT EXISTS profiles (
	id TEXT PRIMARY KEY,
	current_stack_json TEXT NOT NULL,
	skill_levels_json TEXT NOT NULL DEFAULT '{}',
	experience TEXT NOT NULL,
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
`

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

	db, err := sql.Open("sqlite", dsn)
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

// Migrate applies the idempotent Athena SQLite schema.
func Migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("exec schema migration: %w", err)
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
