package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CreateSession issues a high-entropy opaque session token for an active user
// and stores only its SHA-256 hash. Zero ttl uses Config.SessionTTL.
func (s *Store) CreateSession(ctx context.Context, userID string, ttl time.Duration) (IssuedSession, error) {
	if !ValidUserID(userID) {
		return IssuedSession{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	if ttl < 0 {
		return IssuedSession{}, fmt.Errorf("%w: session ttl must not be negative", ErrInvalid)
	}
	if ttl == 0 {
		ttl = s.sessionTTL
	}

	var issued IssuedSession
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !u.Active() {
			return ErrUserDisabled
		}
		var txErr error
		issued, txErr = createSessionTx(ctx, tx, userID, s.nowUnixNano(), ttl)
		return txErr
	})
	return issued, err
}

// VerifySession validates a plaintext session token against stored SHA-256
// hashes and returns the live active user and role. It fails for unknown,
// expired, or revoked sessions and for disabled or deleted users.
func (s *Store) VerifySession(ctx context.Context, token string) (VerifiedSession, error) {
	if token == "" {
		return VerifiedSession{}, ErrInvalidSession
	}
	digest := digestSecret(token)
	now := s.nowUnixNano()

	var verified VerifiedSession
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		var (
			sess       Session
			u          User
			role       string
			status     string
			sessCreate int64
			sessExpire int64
			sessRevoke sql.NullInt64
			userCreate int64
			userUpdate int64
		)
		err := tx.QueryRowContext(
			ctx,
			`SELECT s.id, s.user_id, s.created_at, s.expires_at, s.revoked_at,
			        u.id, u.role, u.status, u.display_name, u.login, u.email, u.created_at, u.updated_at
			 FROM sessions s
			 JOIN users u ON u.id = s.user_id
			 WHERE s.token_hash = ?`,
			digest[:],
		).Scan(
			&sess.ID, &sess.UserID, &sessCreate, &sessExpire, &sessRevoke,
			&u.ID, &role, &status, &u.DisplayName, &u.Login, &u.Email, &userCreate, &userUpdate,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidSession
		}
		if err != nil {
			return fmt.Errorf("%w: verify session: %w", ErrStorage, err)
		}

		if sessRevoke.Valid {
			return fmt.Errorf("%w: %w", ErrInvalidSession, ErrRevoked)
		}
		if sessExpire <= now {
			return fmt.Errorf("%w: %w", ErrInvalidSession, ErrExpired)
		}
		u.Role = Role(role)
		u.Status = Status(status)
		if !u.Active() {
			return fmt.Errorf("%w: %w", ErrInvalidSession, ErrUserDisabled)
		}

		sess.CreatedAt = timeFromUnixNano(sessCreate)
		sess.ExpiresAt = timeFromUnixNano(sessExpire)
		u.CreatedAt = timeFromUnixNano(userCreate)
		u.UpdatedAt = timeFromUnixNano(userUpdate)
		verified = VerifiedSession{Session: sess, User: u}
		return nil
	})
	return verified, err
}

// RevokeSession logs out and revokes the single session identified by token.
func (s *Store) RevokeSession(ctx context.Context, token string) error {
	if token == "" {
		return ErrNotFound
	}
	digest := digestSecret(token)
	return s.revokeSessionByPredicate(ctx, "token_hash = ?", digest[:])
}

// RevokeSessionByID revokes a single session by its non-secret session ID.
func (s *Store) RevokeSessionByID(ctx context.Context, sessionID string) error {
	if !validOpaqueText(sessionID, maxUserIDLen) {
		return fmt.Errorf("%w: invalid session_id", ErrInvalid)
	}
	return s.revokeSessionByPredicate(ctx, "id = ?", sessionID)
}

func (s *Store) revokeSessionByPredicate(ctx context.Context, column string, arg any) error {
	return s.writeTx(ctx, func(tx *sql.Tx) error {
		var (
			id        string
			revokedAt sql.NullInt64
		)
		err := tx.QueryRowContext(
			ctx,
			"SELECT id, revoked_at FROM sessions WHERE "+column,
			arg,
		).Scan(&id, &revokedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("%w: lookup session: %w", ErrStorage, err)
		}
		if revokedAt.Valid {
			return nil
		}
		if _, err := tx.ExecContext(
			ctx,
			"UPDATE sessions SET revoked_at = ? WHERE id = ?",
			s.nowUnixNano(), id,
		); err != nil {
			return fmt.Errorf("%w: revoke session: %w", ErrStorage, err)
		}
		return nil
	})
}

// RevokeUserSessions revokes all active sessions belonging to userID and
// returns the number of newly revoked sessions.
func (s *Store) RevokeUserSessions(ctx context.Context, userID string) (int64, error) {
	if !ValidUserID(userID) {
		return 0, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}

	var count int64
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		if _, err := getUserTx(ctx, tx, userID); err != nil {
			return err
		}
		var txErr error
		count, txErr = revokeUserSessionsTx(ctx, tx, userID, s.nowUnixNano())
		return txErr
	})
	return count, err
}

// ListUserSessions returns active (non-revoked, non-expired) session metadata for userID.
func (s *Store) ListUserSessions(ctx context.Context, userID string) ([]Session, error) {
	if !ValidUserID(userID) {
		return nil, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	now := s.nowUnixNano()

	var out []Session
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := getUserTx(ctx, tx, userID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(
			ctx,
			`SELECT id, user_id, created_at, expires_at, revoked_at
			 FROM sessions
			 WHERE user_id = ? AND revoked_at IS NULL AND expires_at > ?
			 ORDER BY created_at DESC, id ASC`,
			userID, now,
		)
		if err != nil {
			return fmt.Errorf("%w: list user sessions: %w", ErrStorage, err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var (
				sess      Session
				createdAt int64
				expiresAt int64
				revokedAt sql.NullInt64
			)
			if err := rows.Scan(&sess.ID, &sess.UserID, &createdAt, &expiresAt, &revokedAt); err != nil {
				return fmt.Errorf("%w: scan session: %w", ErrStorage, err)
			}
			sess.CreatedAt = timeFromUnixNano(createdAt)
			sess.ExpiresAt = timeFromUnixNano(expiresAt)
			sess.RevokedAt = nullableTime(revokedAt)
			out = append(out, sess)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("%w: iterate sessions: %w", ErrStorage, err)
		}
		return nil
	})
	return out, err
}

func createSessionTx(ctx context.Context, tx *sql.Tx, userID string, now int64, ttl time.Duration) (IssuedSession, error) {
	id := randomID("ses_")
	token, digest := randomSecret()
	expiresAt := timeFromUnixNano(now).Add(ttl).UnixNano()

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO sessions (id, user_id, token_hash, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)`,
		id, userID, digest[:], now, expiresAt,
	); err != nil {
		return IssuedSession{}, fmt.Errorf("%w: insert session: %w", ErrStorage, err)
	}

	return IssuedSession{
		Session: Session{
			ID:        id,
			UserID:    userID,
			CreatedAt: timeFromUnixNano(now),
			ExpiresAt: timeFromUnixNano(expiresAt),
		},
		Token: token,
	}, nil
}

func revokeUserSessionsTx(ctx context.Context, tx *sql.Tx, userID string, now int64) (int64, error) {
	res, err := tx.ExecContext(
		ctx,
		"UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL",
		now, userID,
	)
	if err != nil {
		return 0, fmt.Errorf("%w: revoke user sessions: %w", ErrStorage, err)
	}
	count, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%w: revoked sessions count: %w", ErrStorage, err)
	}
	return count, nil
}
