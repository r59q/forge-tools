package subscribers

import (
	"context"
	"io"

	"github.com/r59q/forge-tools/forge-chat/service/internal/privatedb"
)

const filename = "subscribers.db"

// Open opens the private enrollment database in an existing data directory and
// loads an optional legacy mapping. Conflicting credential sources fail startup.
func Open(ctx context.Context, dir string, legacy io.Reader) (*Registry, error) {
	r, err := ReadLegacy(legacy)
	if err != nil {
		return nil, err
	}
	r.db, err = privatedb.Open(dir, filename)
	if err != nil {
		return nil, ErrStorage
	}
	if err := r.initialize(ctx); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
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
