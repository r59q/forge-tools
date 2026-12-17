// Package subscribers enrolls accounts, issues single-use invites and verifies Forge Chat subscriber proofs.
package subscribers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/store"
)

// ErrConflict means the ID belongs to an account or has an outstanding invite.
var ErrConflict = errors.New("subscriber ID already reserved")

// ErrInvite means the invite is unknown, expired or already consumed.
var ErrInvite = errors.New("invalid subscriber invite")

// ErrInvalidID means the requested ID is not a valid stable subject.
var ErrInvalidID = errors.New("invalid subscriber ID")

// ErrStorage means the registry could not complete the operation.
var ErrStorage = errors.New("subscriber storage unavailable")

// Registry verifies legacy credentials and manages enrollments in one data directory.
type Registry struct {
	db       *sql.DB
	subjects map[[sha256.Size]byte]string
	reserved map[string]bool
}

func credential() (string, [sha256.Size]byte) {
	var raw [32]byte
	_, _ = rand.Read(raw[:]) // crypto/rand.Read always fills the buffer.
	secret := base64.RawURLEncoding.EncodeToString(raw[:])
	return secret, sha256.Sum256([]byte(secret))
}

func generatedID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:]) // crypto/rand.Read always fills the buffer.
	return "sub-" + hex.EncodeToString(raw[:])
}

// Enroll creates an immediately active subscriber with a fresh 256-bit token.
// When id is empty, a unique valid subscriber ID is generated automatically.
func (r *Registry) Enroll(ctx context.Context, id string) (string, string, error) {
	if id != "" && !store.ValidID(id) {
		return "", "", ErrInvalidID
	}
	if id != "" && r.reserved[id] {
		return "", "", ErrConflict
	}
	token, digest := credential()
	if r.db == nil || r.subjects[digest] != "" {
		return "", "", ErrStorage
	}
	if id != "" {
		if err := r.enrollID(ctx, id, digest); err != nil {
			return "", "", err
		}
		return id, token, nil
	}
	const attempts = 8
	for range attempts {
		candidate := generatedID()
		err := r.enrollID(ctx, candidate, digest)
		if err == nil {
			return candidate, token, nil
		}
		if !errors.Is(err, ErrConflict) {
			return "", "", err
		}
	}
	return "", "", ErrStorage
}

func (r *Registry) enrollID(ctx context.Context, id string, digest [sha256.Size]byte) error {
	if r.reserved[id] {
		return ErrConflict
	}
	var enrolled string
	err := r.db.QueryRowContext(ctx, `INSERT INTO subscribers (id, digest, expires) VALUES (?, ?, NULL)
		ON CONFLICT (id) DO UPDATE SET digest = excluded.digest, expires = NULL
		WHERE subscribers.expires <= unixepoch() RETURNING id`, id, digest[:]).Scan(&enrolled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

// Issue reserves id and returns a fresh invite and its expiration after the write commits.
func (r *Registry) Issue(ctx context.Context, id string) (string, time.Time, error) {
	if !store.ValidID(id) {
		return "", time.Time{}, ErrInvalidID
	}
	if r.reserved[id] {
		return "", time.Time{}, ErrConflict
	}
	invite, digest := credential()
	if r.db == nil || r.subjects[digest] != "" {
		return "", time.Time{}, ErrStorage
	}
	const lifetime = 10 * time.Minute
	var expires int64
	err := r.db.QueryRowContext(ctx, `INSERT INTO subscribers (id, digest, expires) VALUES (?, ?, unixepoch() + ?)
		ON CONFLICT (id) DO UPDATE SET digest = excluded.digest, expires = excluded.expires
		WHERE subscribers.expires <= unixepoch() RETURNING expires`, id, digest[:], int64(lifetime/time.Second)).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrConflict
	}
	if err != nil {
		return "", time.Time{}, ErrStorage
	}
	return invite, time.Unix(expires, 0).UTC(), nil
}

// Redeem exchanges an unexpired invite for a separate, immediately usable subscriber token.
func (r *Registry) Redeem(ctx context.Context, invite string) (string, error) {
	token, digest := credential()
	if r.db == nil || r.subjects[digest] != "" {
		return "", ErrStorage
	}
	proof := sha256.Sum256([]byte(invite))
	result, err := r.db.ExecContext(ctx, `UPDATE subscribers SET digest = ?, expires = NULL
		WHERE digest = ? AND expires > unixepoch()`, digest[:], proof[:])
	if err != nil {
		return "", ErrStorage
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", ErrStorage
	}
	if count == 0 {
		return "", ErrInvite
	}
	return token, nil
}

// Verify returns the stable subject for a legacy or enrolled token.
func (r *Registry) Verify(ctx context.Context, token string) (string, bool) {
	if token == "" {
		return "", false
	}
	proof := sha256.Sum256([]byte(token))
	if id := r.subjects[proof]; id != "" {
		return id, true
	}
	if r.db == nil {
		return "", false
	}
	var id string
	err := r.db.QueryRowContext(ctx, "SELECT id FROM subscribers WHERE digest = ? AND expires IS NULL", proof[:]).Scan(&id)
	if err != nil {
		return "", false
	}
	return id, true
}
