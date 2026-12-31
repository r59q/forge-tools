// Package machines manages persistent worker identities for a single Forge Chat instance.
package machines

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/internal/privatedb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	// ErrName means the supplied display name is empty, too long or contains controls.
	ErrName = errors.New("invalid machine name")
	// ErrCredential means the code or machine token is invalid.
	ErrCredential = errors.New("invalid machine credential")
	// ErrUnavailable means the machine is missing or cannot retry in its current state.
	ErrUnavailable = errors.New("machine unavailable")
	// ErrStorage means the database could not complete an operation.
	ErrStorage = errors.New("machine storage unavailable")
)

// Registry coordinates durable credentials and live connections in one data directory.
type Registry struct {
	db *sql.DB
	// Serialize changes that involve both a durable credential and a live transport.
	mu     sync.Mutex
	active map[string]*Connection
	grants CheckoutGrants
}

// Open opens the machine registry. Connection observations start empty on every restart.
func Open(ctx context.Context, dir string) (*Registry, error) {
	return OpenWithCheckouts(ctx, dir, nil)
}

// OpenWithCheckouts opens the registry with management of scoped checkout grants.
func OpenWithCheckouts(ctx context.Context, dir string, grants CheckoutGrants) (*Registry, error) {
	db, err := privatedb.Open(dir, "machines.db")
	if err != nil {
		return nil, ErrStorage
	}
	// A digest with an expiry is an enrollment. A digest without one is a
	// machine credential. Revocation clears both.
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS machines (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, digest BLOB UNIQUE, expires INTEGER
	) STRICT;
	CREATE TABLE IF NOT EXISTS checkout_scopes (
		machine_id TEXT PRIMARY KEY, connections TEXT NOT NULL
	) STRICT;
	CREATE TABLE IF NOT EXISTS default_machine (
		id INTEGER PRIMARY KEY CHECK (id = 1), name TEXT NOT NULL
	) STRICT`)
	if err != nil {
		_ = db.Close()
		return nil, ErrStorage
	}
	return &Registry{db: db, active: make(map[string]*Connection), grants: grants}, nil
}

// Close signals all active connections and closes the database.
func (r *Registry) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, conn := range r.active {
		r.disconnect(conn)
	}
	return r.db.Close()
}

// Create assigns a stable machine ID and issues its first ten-minute enrollment.
func (r *Registry) Create(ctx context.Context, name string, connections ...string) (*pb.MachineEnrollment, error) {
	valid, err := validateMachineName(name)
	if err != nil {
		return nil, err
	}
	if err := r.validateScope(connections); err != nil {
		return nil, err
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	return r.create(ctx, id, valid, connections)
}

func (r *Registry) create(ctx context.Context, id, name string, connections []string) (*pb.MachineEnrollment, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, ErrStorage
	}
	defer func() { _ = tx.Rollback() }()
	e, err := enroll(ctx, tx, id, `INSERT INTO machines (digest, expires, id, name)
		VALUES (?, unixepoch() + 600, ?, ?) RETURNING expires`, name)
	if err != nil {
		return nil, err
	}
	if len(connections) > 0 {
		scope, err := json.Marshal(connections)
		if err != nil {
			return nil, ErrStorage
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO checkout_scopes VALUES (?, ?)", id, string(scope)); err != nil {
			return nil, ErrStorage
		}
	}
	if tx.Commit() != nil {
		return nil, ErrStorage
	}
	return e, nil
}

// Retry supersedes the enrollment or offline credential, preserving the ID and name.
func (r *Registry) Retry(ctx context.Context, id string) (*pb.MachineEnrollment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[id] != nil {
		return nil, ErrUnavailable
	}
	if err := r.withdrawCheckout(ctx, id); err != nil {
		return nil, err
	}
	return enroll(ctx, r.db, id, `UPDATE machines SET digest = ?, expires = unixepoch() + 600
		WHERE id = ? AND digest IS NOT NULL RETURNING expires`)
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func enroll(ctx context.Context, db queryRower, id, query string, args ...any) (*pb.MachineEnrollment, error) {
	code := rand.Text()
	proof := sha256.Sum256([]byte(code))
	var expires int64
	err := db.QueryRowContext(ctx, query, append([]any{proof[:], id}, args...)...).Scan(&expires)
	if err != nil {
		return nil, rowError(err, ErrUnavailable)
	}
	return &pb.MachineEnrollment{
		MachineId: id, EnrollmentCode: code, ExpiresAt: timestamppb.New(time.Unix(expires, 0)),
	}, nil
}

// Exchange atomically consumes a live enrollment and returns the machine's durable credential.
func (r *Registry) Exchange(ctx context.Context, code string) (*pb.ExchangeMachineEnrollmentResponse, error) {
	return r.ExchangeFor(ctx, code, "")
}

// ExchangeFor consumes an enrollment, with an optional expected machine ID.
func (r *Registry) ExchangeFor(ctx context.Context, code, expected string) (*pb.ExchangeMachineEnrollmentResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.exchange(ctx, code, expected)
}

// Revoke retires the identity permanently, invalidates its secrets and signals its connection.
// Revoking the built-in machine disables it until re-enabled.
func (r *Registry) Revoke(ctx context.Context, id string) error {
	if id == DefaultID {
		return r.DisableDefault(ctx)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.withdrawCheckout(ctx, id); err != nil {
		return err
	}
	var revoked string
	err := r.db.QueryRowContext(ctx, "UPDATE machines SET digest = NULL, expires = NULL WHERE id = ? RETURNING id", id).Scan(&revoked)
	if err != nil {
		return rowError(err, ErrUnavailable)
	}
	if conn := r.active[id]; conn != nil {
		r.disconnect(conn)
	}
	return nil
}

func rowError(err, missing error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return missing
	}
	return ErrStorage
}

// List returns only public machine details and the current transport observation.
func (r *Registry) List(ctx context.Context) ([]*pb.Machine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var machines []*pb.Machine
	builtIn, ok, err := r.defaultMachineLocked(ctx)
	if err != nil {
		return nil, err
	}
	if ok {
		machines = append(machines, builtIn)
	}
	rows, err := r.db.QueryContext(ctx, `SELECT machines.id, machines.name, CASE
		WHEN machines.digest IS NULL THEN 'revoked' WHEN machines.expires IS NULL THEN 'offline'
		WHEN machines.expires <= unixepoch() THEN 'expired' ELSE 'waiting' END,
		COALESCE(checkout_scopes.connections, '[]')
		FROM machines LEFT JOIN checkout_scopes ON machines.id = checkout_scopes.machine_id
		ORDER BY machines.rowid`)
	if err != nil {
		return nil, ErrStorage
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var machine pb.Machine
		var scope string
		if err := rows.Scan(&machine.MachineId, &machine.Name, &machine.State, &scope); err != nil {
			return nil, ErrStorage
		}
		if json.Unmarshal([]byte(scope), &machine.ConnectionIds) != nil {
			return nil, ErrStorage
		}
		if r.active[machine.MachineId] != nil {
			machine.State = "connected"
		}
		machines = append(machines, &machine)
	}
	if rows.Err() != nil {
		return nil, ErrStorage
	}
	return machines, nil
}
