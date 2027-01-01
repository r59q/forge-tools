// Package sqlite persists named forge-linker target catalogs in an embedded SQLite
// database using the pure-Go modernc.org/sqlite driver.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	// Register pure-Go SQLite driver.
	_ "modernc.org/sqlite"

	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

const catalogSchema = `
CREATE TABLE IF NOT EXISTS linker_catalogs (
	name TEXT PRIMARY KEY,
	marker TEXT NOT NULL,
	updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS linker_targets (
	catalog_name TEXT NOT NULL REFERENCES linker_catalogs(name) ON DELETE CASCADE,
	uri TEXT NOT NULL,
	kind TEXT NOT NULL,
	repository_key TEXT NOT NULL,
	path TEXT NOT NULL,
	line_start INTEGER NOT NULL,
	line_end INTEGER NOT NULL,
	concept TEXT NOT NULL,
	ref TEXT NOT NULL,
	title TEXT NOT NULL,
	aliases_json TEXT NOT NULL,
	web_url TEXT NOT NULL,
	connection TEXT NOT NULL,
	forge TEXT NOT NULL,
	repository TEXT NOT NULL,
	checkout TEXT NOT NULL,
	source TEXT NOT NULL,
	metadata_json TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (catalog_name, uri)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_linker_targets_scope
	ON linker_targets(catalog_name, kind, connection, repository);
CREATE INDEX IF NOT EXISTS idx_linker_targets_source
	ON linker_targets(catalog_name, source);
`

const (
	writeDSNParams = "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(normal)&_pragma=secure_delete(1)&_pragma=temp_store(memory)"
	readDSNParams = "_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(memory)"
)

// Store implements linker.CatalogStore on top of SQLite.
// It can own a standalone database file (Open) or share an existing *sql.DB (New).
type Store struct {
	writer  *sql.DB
	readers *sql.DB
	owned   bool
	mu      sync.Mutex
}

var _ linker.CatalogStore = (*Store)(nil)

// Open opens or creates a standalone catalog database at filePath (or ":memory:")
// with owner-only file permissions.
func Open(ctx context.Context, filePath string) (*Store, error) {
	if filePath == "" {
		return nil, fmt.Errorf("empty database path: %w", linker.ErrInvalid)
	}
	if filePath == ":memory:" {
		return openInMemory(ctx)
	}
	abs, err := createPrivateFile(filePath)
	if err != nil {
		return nil, err
	}
	writer, err := sql.Open("sqlite", buildDSN(abs, writeDSNParams))
	if err != nil {
		return nil, fmt.Errorf("open catalog writer: %w", linker.ErrStorage)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("enable WAL: %w", linker.ErrStorage)
	}
	if err := applySchema(ctx, writer); err != nil {
		_ = writer.Close()
		return nil, err
	}
	readers, err := sql.Open("sqlite", buildDSN(abs, readDSNParams))
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open catalog readers: %w", linker.ErrStorage)
	}
	readers.SetMaxOpenConns(max(4, runtime.GOMAXPROCS(0)))
	return &Store{writer: writer, readers: readers, owned: true}, nil
}

func openInMemory(ctx context.Context) (*Store, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open memory catalog: %w", linker.ErrStorage)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", linker.ErrStorage)
	}
	if err := applySchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{writer: db, readers: db, owned: true}, nil
}

// New initializes linker catalog tables on a caller-owned shared *sql.DB.
// Closing the Store leaves db open so it can be shared with contextstore.NewSQLite.
func New(ctx context.Context, db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("nil database handle: %w", linker.ErrInvalid)
	}
	if err := applySchema(ctx, db); err != nil {
		return nil, err
	}
	return &Store{writer: db, readers: db, owned: false}, nil
}

// Close closes owned database handles. On a shared *sql.DB it is a no-op.
func (s *Store) Close() error {
	if !s.owned {
		return nil
	}
	if s.readers == s.writer {
		return s.writer.Close()
	}
	return errors.Join(s.readers.Close(), s.writer.Close())
}

func applySchema(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, catalogSchema); err != nil {
		return fmt.Errorf("apply catalog schema: %w", linker.ErrStorage)
	}
	return nil
}

func createPrivateFile(filePath string) (string, error) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return "", fmt.Errorf("resolve catalog path: %w", linker.ErrStorage)
	}
	//nolint:gosec // Caller explicitly specifies the catalog database file path.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("create catalog file: %w", linker.ErrStorage)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close catalog file: %w", linker.ErrStorage)
	}
	if err := os.Chmod(abs, 0o600); err != nil {
		return "", fmt.Errorf("set catalog file mode: %w", linker.ErrStorage)
	}
	return abs, nil
}

func buildDSN(absPath, params string) string {
	u := url.URL{Scheme: "file", Path: absPath}
	return u.String() + "?" + params
}

// CreateCatalog inserts a new empty catalog or returns linker.ErrExists.
func (s *Store) CreateCatalog(ctx context.Context, name string) error {
	if name == "" {
		return fmt.Errorf("empty catalog name: %w", linker.ErrInvalid)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO linker_catalogs (name, marker, updated_at) VALUES (?, '', ?)`,
			name, now,
		)
		if err != nil {
			return fmt.Errorf("create catalog: %w", linker.ErrStorage)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("create catalog rows: %w", linker.ErrStorage)
		}
		if affected == 0 {
			return linker.ErrExists
		}
		return nil
	})
}

// DeleteCatalog deletes a catalog and its targets or returns linker.ErrNotFound.
func (s *Store) DeleteCatalog(ctx context.Context, name string) error {
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM linker_targets WHERE catalog_name = ?`, name); err != nil {
			return fmt.Errorf("delete catalog targets: %w", linker.ErrStorage)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM linker_catalogs WHERE name = ?`, name)
		if err != nil {
			return fmt.Errorf("delete catalog: %w", linker.ErrStorage)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("delete catalog rows: %w", linker.ErrStorage)
		}
		if affected == 0 {
			return linker.ErrNotFound
		}
		return nil
	})
}

// ListCatalogs returns metadata for every catalog ordered by name.
func (s *Store) ListCatalogs(ctx context.Context) ([]linker.CatalogInfo, error) {
	var infos []linker.CatalogInfo
	err := s.execRead(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT c.name, c.marker, c.updated_at, COUNT(t.uri)
FROM linker_catalogs c
LEFT JOIN linker_targets t ON t.catalog_name = c.name
GROUP BY c.name, c.marker, c.updated_at
ORDER BY c.name ASC`)
		if err != nil {
			return fmt.Errorf("list catalogs: %w", linker.ErrStorage)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var info linker.CatalogInfo
			var updated string
			if err := rows.Scan(&info.Name, &info.Marker, &updated, &info.Targets); err != nil {
				return fmt.Errorf("scan catalog: %w", linker.ErrStorage)
			}
			info.UpdatedAt = parseTimestamp(updated)
			infos = append(infos, info)
		}
		if rows.Err() != nil {
			return fmt.Errorf("iterate catalogs: %w", linker.ErrStorage)
		}
		return nil
	})
	return infos, err
}

// GetCatalog returns metadata for one catalog or linker.ErrNotFound.
func (s *Store) GetCatalog(ctx context.Context, name string) (linker.CatalogInfo, error) {
	var info linker.CatalogInfo
	err := s.execRead(ctx, func(tx *sql.Tx) error {
		var updated string
		err := tx.QueryRowContext(ctx, `
SELECT c.name, c.marker, c.updated_at, COUNT(t.uri)
FROM linker_catalogs c
LEFT JOIN linker_targets t ON t.catalog_name = c.name
WHERE c.name = ?
GROUP BY c.name, c.marker, c.updated_at`, name).Scan(&info.Name, &info.Marker, &updated, &info.Targets)
		if errors.Is(err, sql.ErrNoRows) {
			return linker.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("get catalog: %w", linker.ErrStorage)
		}
		info.UpdatedAt = parseTimestamp(updated)
		return nil
	})
	return info, err
}

// SetCatalogMarker updates the sync marker on an existing catalog.
func (s *Store) SetCatalogMarker(ctx context.Context, name, marker string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE linker_catalogs SET marker = ?, updated_at = ? WHERE name = ?`,
			marker, now, name,
		)
		if err != nil {
			return fmt.Errorf("set catalog marker: %w", linker.ErrStorage)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("set catalog marker rows: %w", linker.ErrStorage)
		}
		if affected == 0 {
			return linker.ErrNotFound
		}
		return nil
	})
}

func (s *Store) execWrite(ctx context.Context, fn func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return withTx(ctx, s.writer, nil, fn)
}

func (s *Store) execRead(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.readers == s.writer {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	return withTx(ctx, s.readers, &sql.TxOptions{ReadOnly: true}, fn)
}

func withTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("begin catalog tx: %w", linker.ErrStorage)
	}
	defer func() { _ = tx.Rollback() }()

	if err := fn(tx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("commit catalog tx: %w", linker.ErrStorage)
	}
	return nil
}

func parseTimestamp(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return ts
}

func joinPlaceholders(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.Repeat("?,", count-1) + "?"
}
