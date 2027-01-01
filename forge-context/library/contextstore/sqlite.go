package contextstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	// Register the pure-Go SQLite driver.
	_ "modernc.org/sqlite"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS context_nodes (
	uri TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	repository TEXT NOT NULL,
	path TEXT NOT NULL,
	line_start INTEGER NOT NULL,
	line_end INTEGER NOT NULL,
	concept TEXT NOT NULL,
	ref TEXT NOT NULL,
	label TEXT NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS context_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	kind TEXT NOT NULL,
	from_uri TEXT NOT NULL REFERENCES context_nodes(uri) ON DELETE CASCADE,
	to_uri TEXT NOT NULL REFERENCES context_nodes(uri) ON DELETE CASCADE,
	byte_start INTEGER NOT NULL,
	byte_end INTEGER NOT NULL,
	start_line INTEGER NOT NULL,
	start_col INTEGER NOT NULL,
	end_line INTEGER NOT NULL,
	end_col INTEGER NOT NULL,
	excerpt TEXT NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_context_links_from ON context_links(from_uri, kind, id);
CREATE INDEX IF NOT EXISTS idx_context_links_to ON context_links(to_uri, kind, id);
`

const (
	sqliteWriterOptions = "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(normal)&_pragma=secure_delete(1)&_pragma=temp_store(memory)"
	sqliteReaderOptions = "_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(memory)"
)

// SQLiteStore implements Store using embedded SQLite. It supports both a dedicated
// standalone database file (OpenSQLite) and a caller-managed shared *sql.DB (NewSQLite).
type SQLiteStore struct {
	writer  *sql.DB
	readers *sql.DB
	ownsDB  bool
	writeMu sync.Mutex
}

var _ Store = (*SQLiteStore)(nil)

// OpenSQLite opens or creates a standalone SQLite database at filePath (or ":memory:")
// with owner-only file permissions and initializes the contextstore schema.
func OpenSQLite(ctx context.Context, filePath string) (*SQLiteStore, error) {
	if filePath == "" {
		return nil, fmt.Errorf("empty database path: %w", ErrInvalid)
	}
	if filePath == ":memory:" {
		return openMemorySQLite(ctx)
	}

	absPath, err := ensureDBFile(filePath)
	if err != nil {
		return nil, err
	}

	writer, err := sql.Open("sqlite", fileDSN(absPath, sqliteWriterOptions))
	if err != nil {
		return nil, fmt.Errorf("open writer: %w", ErrStorage)
	}
	writer.SetMaxOpenConns(1)

	if _, err := writer.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("enable WAL mode: %w", ErrStorage)
	}
	if err := initSchema(ctx, writer); err != nil {
		_ = writer.Close()
		return nil, err
	}

	readers, err := sql.Open("sqlite", fileDSN(absPath, sqliteReaderOptions))
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open readers: %w", ErrStorage)
	}
	readers.SetMaxOpenConns(max(4, runtime.GOMAXPROCS(0)))

	return &SQLiteStore{writer: writer, readers: readers, ownsDB: true}, nil
}

func openMemorySQLite(ctx context.Context) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open memory db: %w", ErrStorage)
	}
	// In-memory SQLite databases are per-connection; keep one connection open.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", ErrStorage)
	}
	if err := initSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLiteStore{writer: db, readers: db, ownsDB: true}, nil
}

// NewSQLite initializes contextstore tables on an existing caller-owned *sql.DB.
// Closing the returned SQLiteStore leaves db open so the caller retains ownership.
func NewSQLite(ctx context.Context, db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, fmt.Errorf("nil database handle: %w", ErrInvalid)
	}
	if err := initSchema(ctx, db); err != nil {
		return nil, err
	}
	return &SQLiteStore{writer: db, readers: db, ownsDB: false}, nil
}

// Close releases owned database handles. When constructed with NewSQLite over a
// shared *sql.DB, Close is a no-op.
func (s *SQLiteStore) Close() error {
	if !s.ownsDB {
		return nil
	}
	if s.readers == s.writer {
		return s.writer.Close()
	}
	return errors.Join(s.readers.Close(), s.writer.Close())
}

func initSchema(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, sqliteSchema); err != nil {
		return fmt.Errorf("initialize contextstore schema: %w", ErrStorage)
	}
	return nil
}

func ensureDBFile(filePath string) (string, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", fmt.Errorf("resolve database path: %w", ErrStorage)
	}
	//nolint:gosec // filePath is explicitly supplied by the caller opening the store.
	file, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("create database file: %w", ErrStorage)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close database file: %w", ErrStorage)
	}
	if err := os.Chmod(absPath, 0o600); err != nil {
		return "", fmt.Errorf("chmod database file: %w", ErrStorage)
	}
	return absPath, nil
}

func fileDSN(absPath, options string) string {
	location := url.URL{Scheme: "file", Path: absPath}
	return location.String() + "?" + options
}

// UpsertNodes validates and inserts or updates the given nodes atomically.
func (s *SQLiteStore) UpsertNodes(ctx context.Context, nodes []contextmap.Node) error {
	uris := make([]string, len(nodes))
	for i, node := range nodes {
		uri, err := node.ID.URI()
		if err != nil {
			return fmt.Errorf("node %d: %w: %w", i, err, ErrInvalid)
		}
		uris[i] = uri
	}
	if len(nodes) == 0 {
		return nil
	}

	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		for i, node := range nodes {
			if err := upsertNodeTx(ctx, tx, uris[i], node, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// Node fetches one node by ID.
func (s *SQLiteStore) Node(ctx context.Context, id contextmap.NodeID) (contextmap.Node, bool, error) {
	uri, err := id.URI()
	if err != nil {
		return contextmap.Node{}, false, fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	var node contextmap.Node
	var found bool
	err = s.withReadTx(ctx, func(tx *sql.Tx) error {
		var queryErr error
		node, found, queryErr = loadNodeByURI(ctx, tx, uri)
		return queryErr
	})
	return node, found, err
}

// DeleteNode removes a node and all incident links atomically.
func (s *SQLiteStore) DeleteNode(ctx context.Context, id contextmap.NodeID) error {
	uri, err := id.URI()
	if err != nil {
		return fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM context_links WHERE from_uri = ? OR to_uri = ?", uri, uri); err != nil {
			return fmt.Errorf("delete incident links: %w", ErrStorage)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM context_nodes WHERE uri = ?", uri); err != nil {
			return fmt.Errorf("delete node: %w", ErrStorage)
		}
		return nil
	})
}

func upsertNodeTx(ctx context.Context, tx *sql.Tx, uri string, node contextmap.Node, preserveLabel bool) error {
	query := `
INSERT INTO context_nodes (uri, kind, repository, path, line_start, line_end, concept, ref, label)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET label = excluded.label`
	if preserveLabel {
		query = `
INSERT INTO context_nodes (uri, kind, repository, path, line_start, line_end, concept, ref, label)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET label = CASE WHEN excluded.label != '' THEN excluded.label ELSE context_nodes.label END`
	}
	_, err := tx.ExecContext(
		ctx, query,
		uri, string(node.ID.Kind), node.ID.Repository, node.ID.Path,
		node.ID.Lines.Start, node.ID.Lines.End, node.ID.Concept, node.ID.Ref, node.Label,
	)
	if err != nil {
		return fmt.Errorf("upsert node: %w", ErrStorage)
	}
	return nil
}

func loadNodeByURI(ctx context.Context, tx *sql.Tx, uri string) (contextmap.Node, bool, error) {
	var node contextmap.Node
	var kind string
	err := tx.QueryRowContext(
		ctx,
		`SELECT kind, repository, path, line_start, line_end, concept, ref, label
		FROM context_nodes WHERE uri = ?`,
		uri,
	).Scan(
		&kind, &node.ID.Repository, &node.ID.Path,
		&node.ID.Lines.Start, &node.ID.Lines.End,
		&node.ID.Concept, &node.ID.Ref, &node.Label,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return contextmap.Node{}, false, nil
	}
	if err != nil {
		return contextmap.Node{}, false, fmt.Errorf("load node: %w", ErrStorage)
	}
	node.ID.Kind = contextmap.NodeKind(kind)
	return node, true, nil
}

func (s *SQLiteStore) withWriteTx(ctx context.Context, fn func(*sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return runTx(ctx, s.writer, nil, fn)
}

func (s *SQLiteStore) withReadTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.readers == s.writer {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		return runTx(ctx, s.readers, &sql.TxOptions{ReadOnly: true}, fn)
	}
	return runTx(ctx, s.readers, &sql.TxOptions{ReadOnly: true}, fn)
}

func runTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("begin transaction: %w", ErrStorage)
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
		return fmt.Errorf("commit transaction: %w", ErrStorage)
	}
	return nil
}
