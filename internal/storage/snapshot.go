package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DatabasePath returns the canonical SQLite file used by this store.
func (s *Store) DatabasePath() string {
	return s.path
}

// Snapshot returns a consistent SQLite snapshot, including committed WAL
// transactions, without closing or replacing the live database.
func (s *Store) Snapshot(ctx context.Context) ([]byte, error) {
	if s == nil || s.db == nil || s.path == "" {
		return nil, errors.New("database store is not initialized")
	}
	tempDir, err := os.MkdirTemp("", "iranstock-live-snapshot-*")
	if err != nil {
		return nil, fmt.Errorf("create private snapshot workspace: %w", err)
	}
	defer os.RemoveAll(tempDir)
	return snapshotSQLiteDB(ctx, s.db, tempDir)
}

// SnapshotSQLiteFile creates a consistent snapshot of another SQLite file,
// such as the dormant Python user-bot database carried across migrations.
func SnapshotSQLiteFile(ctx context.Context, path, tempDir string) ([]byte, error) {
	return snapshotSQLiteFile(ctx, path, tempDir)
}

func snapshotSQLiteFile(ctx context.Context, path, tempDir string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect database %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("database must be a regular file, not a symlink")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open SQLite snapshot source: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return snapshotSQLiteDB(ctx, db, tempDir)
}

func snapshotSQLiteDB(ctx context.Context, db *sql.DB, tempDir string) ([]byte, error) {
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, fmt.Errorf("create snapshot temporary directory: %w", err)
	}
	output, err := os.CreateTemp(tempDir, ".iranstock-snapshot-*.sqlite3")
	if err != nil {
		return nil, fmt.Errorf("create snapshot destination: %w", err)
	}
	outputPath := output.Name()
	if err := output.Close(); err != nil {
		_ = os.Remove(outputPath)
		return nil, fmt.Errorf("close snapshot placeholder: %w", err)
	}
	if err := os.Remove(outputPath); err != nil {
		return nil, fmt.Errorf("prepare empty snapshot destination: %w", err)
	}
	defer os.Remove(outputPath)

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire SQLite snapshot connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=10000"); err != nil {
		return nil, fmt.Errorf("configure SQLite snapshot busy timeout: %w", err)
	}

	var integrity string
	if err := conn.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return nil, fmt.Errorf("check SQLite source integrity: %w", err)
	}
	if integrity != "ok" {
		return nil, fmt.Errorf("SQLite source integrity check failed: %s", integrity)
	}
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", outputPath); err != nil {
		return nil, fmt.Errorf("create consistent SQLite snapshot: %w", err)
	}

	snapshot, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("read SQLite snapshot: %w", err)
	}
	if len(snapshot) < 100 || string(snapshot[:16]) != "SQLite format 3\x00" {
		return nil, errors.New("SQLite snapshot has an invalid file header")
	}
	return snapshot, nil
}
