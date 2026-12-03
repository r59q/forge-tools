package subscribers

import (
	"context"
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // registers the pure-Go SQLite driver
)

const filename = "subscribers.db"

// Open opens the private enrollment database in an existing data directory and
// loads an optional legacy mapping. Conflicting credential sources fail startup.
func Open(ctx context.Context, dir string, legacy io.Reader) (*Registry, error) {
	r, err := ReadLegacy(legacy)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, filename))
	if err != nil {
		return nil, ErrStorage
	}
	if err := privateFile(path); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=synchronous(EXTRA)"}
	r.db, err = sql.Open("sqlite", u.String())
	if err != nil {
		return nil, ErrStorage
	}
	r.db.SetMaxOpenConns(1)
	if err := r.initialize(ctx); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

func privateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // Fixed name in the operator's data directory.
	if err != nil {
		return ErrStorage
	}
	modeErr := f.Chmod(0o600)
	if f.Close() != nil || modeErr != nil {
		return ErrStorage
	}
	return nil
}

func (r *Registry) initialize(ctx context.Context) error {
	// A pending row holds the invite digest and expiry. An enrolled row
	// holds the subscriber token digest and has no expiry.
	_, err := r.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS subscribers (
		id TEXT PRIMARY KEY, digest BLOB NOT NULL UNIQUE, expires INTEGER
	) STRICT;
	DELETE FROM subscribers WHERE expires <= unixepoch();`)
	if err != nil {
		return ErrStorage
	}
	for proof, id := range r.subjects {
		var conflict bool
		err := r.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM subscribers WHERE id = ? OR digest = ?)", id, proof[:]).Scan(&conflict)
		if err != nil {
			return ErrStorage
		}
		if conflict {
			return ErrConflict
		}
	}
	return nil
}

// Close releases the registry's database connection.
func (r *Registry) Close() error {
	if r.db != nil && r.db.Close() != nil {
		return ErrStorage
	}
	return nil
}
