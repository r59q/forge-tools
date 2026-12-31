package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go SQLite driver
)

const (
	// DefaultDBFilename is the default SQLite filename created inside Config.DataDir.
	DefaultDBFilename = "users.db"
	// DefaultSessionTTL is the default session lifetime when Config.SessionTTL is zero.
	DefaultSessionTTL = 24 * time.Hour
	// DefaultInviteTTL is the default invite lifetime when Config.InviteTTL is zero.
	DefaultInviteTTL = 24 * time.Hour
	// DefaultFlowTTL is the default OAuth/OIDC flow state lifetime when Config.FlowTTL is zero.
	DefaultFlowTTL = 10 * time.Minute
	// DefaultPasswordIterations is the default PBKDF2-HMAC-SHA256 iteration count for local passwords.
	DefaultPasswordIterations = 600_000

	minPasswordIterations = 10_000
	privateDirMode        = 0o700
	privateFileMode       = 0o600
	busyTimeoutMS         = 5000
)

// Config configures a SQLite-backed users Store.
type Config struct {
	// DataDir is the private directory holding the SQLite database. Required.
	// Created with mode 0700 if missing and tightened to 0700 on Open.
	DataDir string
	// DBFilename is the database filename inside DataDir. Defaults to DefaultDBFilename.
	DBFilename string
	// BootstrapCode optionally supplies a pre-configured one-time first-admin
	// bootstrap code when zero users exist. Ignored once any user exists.
	BootstrapCode string
	// SessionTTL sets the default lifetime for newly issued sessions.
	// Zero uses DefaultSessionTTL. Negative values are rejected.
	SessionTTL time.Duration
	// InviteTTL sets the default lifetime for newly created invites.
	// Zero uses DefaultInviteTTL. Negative values are rejected.
	InviteTTL time.Duration
	// FlowTTL sets the default lifetime for short-lived OAuth/OIDC flow states.
	// Zero uses DefaultFlowTTL. Negative values are rejected.
	FlowTTL time.Duration
	// PasswordIterations sets the PBKDF2-HMAC-SHA256 iteration count for local
	// passwords. Zero uses DefaultPasswordIterations. Values below 10,000 are rejected.
	PasswordIterations int
	// Providers registers external identity providers keyed by Provider.Info().ID.
	Providers []Provider
	// Now returns the current UTC time. Defaults to time.Now().UTC().
	Now func() time.Time
}

// Store persists users, local credentials, external identities, sessions,
// bootstrap state, invites, allowlist entries, and short-lived auth flows in a
// private SQLite database.
type Store struct {
	db           *sql.DB
	sessionTTL   time.Duration
	inviteTTL    time.Duration
	flowTTL      time.Duration
	passwordIter int
	nowFn        func() time.Time
	providers    map[string]registeredProvider
}

// Open initializes the private data directory and SQLite database, applies
// schema migrations, and initializes first-admin bootstrap state if zero users exist.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	normalized, providers, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}

	dbPath, err := preparePrivateDBPath(normalized.DataDir, normalized.DBFilename)
	if err != nil {
		return nil, err
	}

	db, err := openSQLiteDB(ctx, dbPath)
	if err != nil {
		return nil, err
	}

	s := &Store{
		db:           db,
		sessionTTL:   normalized.SessionTTL,
		inviteTTL:    normalized.InviteTTL,
		flowTTL:      normalized.FlowTTL,
		passwordIter: normalized.PasswordIterations,
		nowFn:        normalized.Now,
		providers:    providers,
	}

	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	if err := s.initBootstrap(ctx, normalized.BootstrapCode); err != nil {
		_ = db.Close()
		return nil, err
	}

	return s, nil
}

// Close releases the underlying SQLite database connection.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("%w: close database: %w", ErrStorage, err)
	}
	return nil
}

// Format hides internal database state and any unconsumed bootstrap secret.
func (*Store) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte("users.Store"))
}

// Providers returns metadata for all registered external identity providers,
// sorted by provider ID.
func (s *Store) Providers() []ProviderInfo {
	out := make([]ProviderInfo, 0, len(s.providers))
	for _, rp := range s.providers {
		out = append(out, rp.info)
	}
	slices.SortFunc(out, func(a, b ProviderInfo) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// PruneExpired deletes expired auth flows and expired or revoked sessions.
func (s *Store) PruneExpired(ctx context.Context) error {
	now := s.nowUnixNano()
	return s.writeTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE expires_at <= ?", now); err != nil {
			return fmt.Errorf("%w: prune auth flows: %w", ErrStorage, err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= ? OR revoked_at IS NOT NULL", now); err != nil {
			return fmt.Errorf("%w: prune sessions: %w", ErrStorage, err)
		}
		return nil
	})
}

func (s *Store) lookupProvider(id string) (registeredProvider, error) {
	rp, ok := s.providers[id]
	if !ok {
		return registeredProvider{}, fmt.Errorf("%w: %s", ErrUnknownProvider, id)
	}
	return rp, nil
}

func (s *Store) now() time.Time {
	return s.nowFn().UTC()
}

func (s *Store) nowUnixNano() int64 {
	return s.now().UnixNano()
}

func (s *Store) writeTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return wrapStorageErr(err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return wrapStorageErr(err)
	}
	return nil
}

func (s *Store) readTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return wrapStorageErr(err)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

func wrapStorageErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrStorage, err)
}

func validateConfig(cfg Config) (Config, map[string]registeredProvider, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return Config{}, nil, fmt.Errorf("%w: data dir is required", ErrInvalid)
	}
	if cfg.DBFilename == "" {
		cfg.DBFilename = DefaultDBFilename
	}
	if filepath.Base(cfg.DBFilename) != cfg.DBFilename || cfg.DBFilename == "." || cfg.DBFilename == ".." {
		return Config{}, nil, fmt.Errorf("%w: invalid db filename", ErrInvalid)
	}
	if cfg.BootstrapCode != "" && strings.TrimSpace(cfg.BootstrapCode) != cfg.BootstrapCode {
		return Config{}, nil, fmt.Errorf("%w: bootstrap code must not have leading or trailing whitespace", ErrInvalid)
	}
	if err := resolveTTLs(&cfg); err != nil {
		return Config{}, nil, err
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	providers, err := indexProviders(cfg.Providers)
	if err != nil {
		return Config{}, nil, err
	}
	return cfg, providers, nil
}

func resolveTTLs(cfg *Config) error {
	if cfg.SessionTTL < 0 || cfg.InviteTTL < 0 || cfg.FlowTTL < 0 {
		return fmt.Errorf("%w: TTL durations must not be negative", ErrInvalid)
	}
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.InviteTTL == 0 {
		cfg.InviteTTL = DefaultInviteTTL
	}
	if cfg.FlowTTL == 0 {
		cfg.FlowTTL = DefaultFlowTTL
	}
	if cfg.PasswordIterations == 0 {
		cfg.PasswordIterations = DefaultPasswordIterations
	} else if cfg.PasswordIterations < minPasswordIterations {
		return fmt.Errorf("%w: password iterations must be at least %d", ErrInvalid, minPasswordIterations)
	}
	return nil
}

func indexProviders(list []Provider) (map[string]registeredProvider, error) {
	indexed := make(map[string]registeredProvider, len(list))
	for _, p := range list {
		if p == nil {
			return nil, fmt.Errorf("%w: nil provider", ErrInvalid)
		}
		info := p.Info()
		if !ValidProviderID(info.ID) {
			return nil, fmt.Errorf("%w: invalid provider ID %q", ErrInvalid, info.ID)
		}
		if _, exists := indexed[info.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate provider ID %q", ErrInvalid, info.ID)
		}
		indexed[info.ID] = registeredProvider{info: info, provider: p}
	}
	return indexed, nil
}

func preparePrivateDBPath(dataDir, filename string) (string, error) {
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve data dir: %w", ErrStorage, err)
	}
	if info, err := os.Stat(absDir); err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("%w: data dir path is not a directory", ErrInvalid)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: stat data dir: %w", ErrStorage, err)
	} else if err := os.MkdirAll(absDir, privateDirMode); err != nil {
		return "", fmt.Errorf("%w: create data dir: %w", ErrStorage, err)
	}
	if err := os.Chmod(absDir, privateDirMode); err != nil { //nolint:gosec // G302: owner-only 0700 directory needs execute bit.
		return "", fmt.Errorf("%w: chmod data dir: %w", ErrStorage, err)
	}

	dbPath := filepath.Join(absDir, filename)
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, privateFileMode) //nolint:gosec // Operator-configured private database path.
	if err != nil {
		return "", fmt.Errorf("%w: open db file: %w", ErrStorage, err)
	}
	chmodErr := f.Chmod(privateFileMode)
	closeErr := f.Close()
	if chmodErr != nil {
		return "", fmt.Errorf("%w: chmod db file: %w", ErrStorage, chmodErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("%w: close db file: %w", ErrStorage, closeErr)
	}
	return dbPath, nil
}

func openSQLiteDB(ctx context.Context, dbPath string) (*sql.DB, error) {
	u := url.URL{
		Scheme: "file",
		Path:   dbPath,
		RawQuery: fmt.Sprintf(
			"_txlock=immediate&_pragma=foreign_keys(1)&_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)",
			busyTimeoutMS,
		),
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("%w: open sqlite: %w", ErrStorage, err)
	}
	// A single pooled connection keeps pragmas consistent and serializes writes cleanly.
	db.SetMaxOpenConns(1)

	if err := verifySQLitePragmas(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func verifySQLitePragmas(ctx context.Context, db *sql.DB) error {
	var fk int
	if err := db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		return fmt.Errorf("%w: check foreign_keys pragma: %w", ErrStorage, err)
	}
	if fk != 1 {
		return fmt.Errorf("%w: sqlite foreign_keys pragma is disabled", ErrStorage)
	}
	return nil
}

func timeFromUnixNano(ns int64) time.Time {
	return time.Unix(0, ns).UTC()
}

func nullableTime(ns sql.NullInt64) *time.Time {
	if !ns.Valid {
		return nil
	}
	t := timeFromUnixNano(ns.Int64)
	return &t
}
