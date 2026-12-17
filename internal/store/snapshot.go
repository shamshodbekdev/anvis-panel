package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// SnapshotFile writes a consistent copy of the database at src to dest (which must not
// exist) while the panel keeps running: SQLite's VACUUM INTO reads one snapshot of the
// write-ahead log. No migration runs: the copy has the schema of src. It returns the
// copy's newest applied migration ("" for a database without any).
func SnapshotFile(ctx context.Context, src, dest string) (string, error) {
	if _, err := os.Stat(src); err != nil {
		return "", err
	}
	if _, err := os.Stat(dest); err == nil {
		return "", fmt.Errorf("%s exists", dest)
	}
	db, err := sql.Open("sqlite", "file:"+src+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return "", err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dest); err != nil {
		os.Remove(dest)
		return "", fmt.Errorf("snapshot: %w", err)
	}
	return SchemaVersion(ctx, dest)
}

// SchemaVersion is the newest migration applied to the database file at path.
func SchemaVersion(ctx context.Context, path string) (string, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return "", err
	}
	defer db.Close()
	var v sql.NullString
	err = db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("schema version: %w", err)
	}
	return v.String, nil
}
