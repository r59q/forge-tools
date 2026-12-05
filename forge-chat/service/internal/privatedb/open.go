// Package privatedb opens private SQLite files in the Chat data directory.
package privatedb

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // registers the pure-Go SQLite driver
)

// Open opens a single-connection database with owner-only permissions and durable commits.
func Open(dir, filename string) (*sql.DB, error) {
	path, err := filepath.Abs(filepath.Join(dir, filename))
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // Fixed filename in the operator's data directory.
	if err != nil {
		return nil, err
	}
	modeErr := f.Chmod(0o600)
	if err := f.Close(); err != nil {
		return nil, err
	}
	if modeErr != nil {
		return nil, modeErr
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=synchronous(EXTRA)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
