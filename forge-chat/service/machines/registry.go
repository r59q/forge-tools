// Package machines manages persistent worker identities for a single Forge Chat instance.
package machines

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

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
}

// Open opens the machine registry. Connection observations start empty on every restart.
func Open(ctx context.Context, dir string) (*Registry, error) {
	db, err := privatedb.Open(dir, "machines.db")
	if err != nil {
		return nil, ErrStorage
	}
	// A digest with an expiry is an enrollment. A digest without one is a
	// machine credential. Revocation clears both.
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS machines (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, digest BLOB UNIQUE, expires INTEGER
	) STRICT`)
	if err != nil {
		_ = db.Close()
		return nil, ErrStorage
	}
	return &Registry{db: db, active: make(map[string]*Connection)}, nil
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
func (r *Registry) Create(ctx context.Context, name string) (*pb.MachineEnrollment, error) {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return nil, ErrName
	}
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 {
		return nil, ErrName
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	return r.enroll(ctx, id, `INSERT INTO machines (digest, expires, id, name)
		VALUES (?, unixepoch() + 600, ?, ?) RETURNING expires`, name)
}

// Retry supersedes the enrollment or offline credential, preserving the ID and name.
func (r *Registry) Retry(ctx context.Context, id string) (*pb.MachineEnrollment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[id] != nil {
		return nil, ErrUnavailable
	}
	return r.enroll(ctx, id, `UPDATE machines SET digest = ?, expires = unixepoch() + 600
		WHERE id = ? AND digest IS NOT NULL RETURNING expires`)
}

func (r *Registry) enroll(ctx context.Context, id, query string, args ...any) (*pb.MachineEnrollment, error) {
	code := rand.Text()
	proof := sha256.Sum256([]byte(code))
	var expires int64
	err := r.db.QueryRowContext(ctx, query, append([]any{proof[:], id}, args...)...).Scan(&expires)
	if err != nil {
		return nil, rowError(err, ErrUnavailable)
	}
	return &pb.MachineEnrollment{
		MachineId: id, EnrollmentCode: code, ExpiresAt: timestamppb.New(time.Unix(expires, 0)),
	}, nil
}

// Exchange atomically consumes a live enrollment and returns the machine's durable credential.
func (r *Registry) Exchange(ctx context.Context, code string) (*pb.ExchangeMachineEnrollmentResponse, error) {
	token := rand.Text()
	proof, credential := sha256.Sum256([]byte(code)), sha256.Sum256([]byte(token))
	var id string
	err := r.db.QueryRowContext(ctx, `UPDATE machines SET digest = ?, expires = NULL
		WHERE digest = ? AND expires > unixepoch() RETURNING id`, credential[:], proof[:]).Scan(&id)
	if err != nil {
		return nil, rowError(err, ErrCredential)
	}
	return &pb.ExchangeMachineEnrollmentResponse{MachineId: id, MachineToken: token}, nil
}

// Revoke retires the identity permanently, invalidates its secrets and signals its connection.
func (r *Registry) Revoke(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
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
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, CASE
		WHEN digest IS NULL THEN 'revoked' WHEN expires IS NULL THEN 'offline'
		WHEN expires <= unixepoch() THEN 'expired' ELSE 'waiting' END
		FROM machines ORDER BY rowid`)
	if err != nil {
		return nil, ErrStorage
	}
	defer func() { _ = rows.Close() }()
	var machines []*pb.Machine
	for rows.Next() {
		var machine pb.Machine
		if err := rows.Scan(&machine.MachineId, &machine.Name, &machine.State); err != nil {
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
