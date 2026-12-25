package db

import (
	"fmt"
	"os"

	_ "github.com/glebarez/sqlite"
	"github.com/jmoiron/sqlx"
)

const schema = `
CREATE TABLE IF NOT EXISTS jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE,
	script_path TEXT,
	cron TEXT,
	next_run_time INTEGER,
	status TEXT DEFAULT 'idle',
	last_run_time INTEGER,
	last_exit_code INTEGER,
	pid INTEGER,
	revision INTEGER NOT NULL DEFAULT 1,
	active_run_id INTEGER
);
CREATE INDEX IF NOT EXISTS idx_jobs_next_run ON jobs (next_run_time);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs (status);
CREATE TABLE IF NOT EXISTS runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id INTEGER NOT NULL,
	job_name TEXT NOT NULL,
	revision INTEGER NOT NULL,
	trigger_type TEXT NOT NULL,
	scheduled_at INTEGER,
	started_at INTEGER NOT NULL,
	finished_at INTEGER,
	exit_code INTEGER,
	status TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	pid INTEGER
);
CREATE INDEX IF NOT EXISTS idx_runs_job ON runs (job_name, id DESC);
`

func Open(path string) (*sqlx.DB, error) {
	db, err := sqlx.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// One writer owns this database. Serializing its transactions also keeps
	// :memory: databases consistent and avoids read-to-write lock upgrades.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 3000"); err != nil {
		db.Close()
		return nil, fmt.Errorf("set busy timeout: %w", err)
	}

	if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("set WAL mode: %w", err)
	}
	if _, err := db.Exec("PRAGMA synchronous = NORMAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("set synchronous: %w", err)
	}

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	for _, column := range []struct{ name, definition string }{
		{"pid", "INTEGER"},
		{"revision", "INTEGER NOT NULL DEFAULT 1"},
		{"active_run_id", "INTEGER"},
	} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = ?", column.name).Scan(&count); err != nil {
			db.Close()
			return nil, fmt.Errorf("inspect migration %s: %w", column.name, err)
		}
		if count == 0 {
			if _, err := db.Exec("ALTER TABLE jobs ADD COLUMN " + column.name + " " + column.definition); err != nil {
				db.Close()
				return nil, fmt.Errorf("migrate %s: %w", column.name, err)
			}
		}
	}

	// Tighten DB file permissions to owner-only. The DB holds task names,
	// script paths, and run history; loosening to world-readable would leak
	// user script locations. Ignore failures: chmod on an existing file
	// the daemon didn't create may legitimately be read-only.
	if path != ":memory:" {
		_ = os.Chmod(path, 0o600)
		_ = os.Chmod(path+"-wal", 0o600)
		_ = os.Chmod(path+"-shm", 0o600)
	}

	return db, nil
}

func OpenMemory() (*sqlx.DB, error) {
	return Open(":memory:")
}
