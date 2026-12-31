package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CreateInvite creates a single-use, expiring, role-scoped registration invite
// and stores only its SHA-256 token hash.
func (s *Store) CreateInvite(ctx context.Context, in CreateInviteInput) (CreatedInvite, error) {
	if !in.Role.Valid() {
		return CreatedInvite{}, fmt.Errorf("%w: invalid invite role", ErrInvalid)
	}
	if in.TTL < 0 {
		return CreatedInvite{}, fmt.Errorf("%w: invite ttl must not be negative", ErrInvalid)
	}
	if in.CreatedBy != "" && !ValidUserID(in.CreatedBy) {
		return CreatedInvite{}, fmt.Errorf("%w: invalid created_by user_id", ErrInvalid)
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = s.inviteTTL
	}
	note := clampMetadata(in.Note)

	id := randomID("inv_")
	token, digest := randomSecret()
	now := s.nowUnixNano()
	expiresAt := timeFromUnixNano(now).Add(ttl).UnixNano()

	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO invites (id, token_hash, role, note, created_by, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, digest[:], string(in.Role), note, in.CreatedBy, now, expiresAt,
		); err != nil {
			return fmt.Errorf("%w: insert invite: %w", ErrStorage, err)
		}
		return nil
	})
	if err != nil {
		return CreatedInvite{}, err
	}

	return CreatedInvite{
		Invite: Invite{
			ID:        id,
			Role:      in.Role,
			Note:      note,
			CreatedBy: in.CreatedBy,
			CreatedAt: timeFromUnixNano(now),
			ExpiresAt: timeFromUnixNano(expiresAt),
		},
		Token: token,
	}, nil
}

// ListInvites returns invite metadata ordered by creation time descending.
// Secret token hashes are never exposed.
func (s *Store) ListInvites(ctx context.Context) ([]Invite, error) {
	var out []Invite
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(
			ctx,
			`SELECT id, role, note, created_by, created_at, expires_at, used_at, used_by_user_id, revoked_at
			 FROM invites
			 ORDER BY created_at DESC, id ASC`,
		)
		if err != nil {
			return fmt.Errorf("%w: list invites: %w", ErrStorage, err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			inv, err := scanInvite(rows)
			if err != nil {
				return err
			}
			out = append(out, inv)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("%w: iterate invites: %w", ErrStorage, err)
		}
		return nil
	})
	return out, err
}

// RevokeInvite revokes an unused invite by its non-secret ID.
func (s *Store) RevokeInvite(ctx context.Context, inviteID string) error {
	if !validOpaqueText(inviteID, maxUserIDLen) {
		return fmt.Errorf("%w: invalid invite_id", ErrInvalid)
	}

	return s.writeTx(ctx, func(tx *sql.Tx) error {
		var (
			usedAt    sql.NullInt64
			revokedAt sql.NullInt64
		)
		err := tx.QueryRowContext(
			ctx,
			"SELECT used_at, revoked_at FROM invites WHERE id = ?",
			inviteID,
		).Scan(&usedAt, &revokedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("%w: lookup invite: %w", ErrStorage, err)
		}
		if usedAt.Valid {
			return fmt.Errorf("%w: invite already redeemed", ErrConflict)
		}
		if revokedAt.Valid {
			return nil
		}
		if _, err := tx.ExecContext(
			ctx,
			"UPDATE invites SET revoked_at = ? WHERE id = ?",
			s.nowUnixNano(), inviteID,
		); err != nil {
			return fmt.Errorf("%w: revoke invite: %w", ErrStorage, err)
		}
		return nil
	})
}

// RedeemInvite atomically consumes a single-use unexpired invite token, creates
// a new user account with the invite's role, links the external identity, and
// issues a session.
func (s *Store) RedeemInvite(ctx context.Context, token string, ext ExternalIdentity) (AuthResult, error) {
	if token == "" {
		return AuthResult{}, ErrInvalidInvite
	}
	cleanExt, err := validateExternalIdentity(ext)
	if err != nil {
		return AuthResult{}, err
	}
	digest := digestSecret(token)

	var result AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		result, txErr = s.redeemInviteHashTx(ctx, tx, digest[:], cleanExt)
		return txErr
	})
	return result, err
}

func (s *Store) redeemInviteHashTx(
	ctx context.Context,
	tx *sql.Tx,
	tokenHash []byte,
	ext ExternalIdentity,
) (AuthResult, error) {
	now := s.nowUnixNano()
	inv, err := validateInviteHashTx(ctx, tx, tokenHash, now)
	if err != nil {
		return AuthResult{}, err
	}
	if _, exists, err := findIdentityTx(ctx, tx, ext.ProviderID, ext.Subject); err != nil {
		return AuthResult{}, err
	} else if exists {
		return AuthResult{}, ErrIdentityConflict
	}

	user, err := createUserTx(ctx, tx, inv.Role, ext, now)
	if err != nil {
		return AuthResult{}, err
	}
	identity, err := linkIdentityTx(ctx, tx, user.ID, ext, now, true)
	if err != nil {
		return AuthResult{}, err
	}

	if err := markInviteRedeemedTx(ctx, tx, inv.ID, user.ID, now); err != nil {
		return AuthResult{}, err
	}

	session, err := createSessionTx(ctx, tx, user.ID, now, s.sessionTTL)
	if err != nil {
		return AuthResult{}, err
	}

	return AuthResult{
		User:     user,
		Identity: identity,
		Session:  session,
		Created:  true,
	}, nil
}

func markInviteRedeemedTx(ctx context.Context, tx *sql.Tx, inviteID, userID string, now int64) error {
	res, err := tx.ExecContext(
		ctx,
		`UPDATE invites
		 SET used_at = ?, used_by_user_id = ?
		 WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
		now, userID, inviteID, now,
	)
	if err != nil {
		return fmt.Errorf("%w: mark invite redeemed: %w", ErrStorage, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%w: invite rows affected: %w", ErrStorage, err)
	}
	if affected != 1 {
		return ErrInvalidInvite
	}
	return nil
}

func validateInviteHashTx(ctx context.Context, tx *sql.Tx, tokenHash []byte, now int64) (Invite, error) {
	row := tx.QueryRowContext(
		ctx,
		`SELECT id, role, note, created_by, created_at, expires_at, used_at, used_by_user_id, revoked_at
		 FROM invites
		 WHERE token_hash = ?`,
		tokenHash,
	)
	inv, err := scanInvite(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrInvalidInvite
	}
	if err != nil {
		return Invite{}, err
	}
	if inv.RevokedAt != nil {
		return Invite{}, fmt.Errorf("%w: %w", ErrInvalidInvite, ErrRevoked)
	}
	if inv.UsedAt != nil {
		return Invite{}, ErrInvalidInvite
	}
	if inv.ExpiresAt.UnixNano() <= now {
		return Invite{}, fmt.Errorf("%w: %w", ErrInvalidInvite, ErrExpired)
	}
	return inv, nil
}

func scanInvite(row rowScanner) (Invite, error) {
	var (
		inv       Invite
		role      string
		createdAt int64
		expiresAt int64
		usedAt    sql.NullInt64
		usedBy    sql.NullString
		revokedAt sql.NullInt64
	)
	if err := row.Scan(
		&inv.ID, &role, &inv.Note, &inv.CreatedBy, &createdAt, &expiresAt, &usedAt, &usedBy, &revokedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Invite{}, err
		}
		return Invite{}, fmt.Errorf("%w: scan invite: %w", ErrStorage, err)
	}
	inv.Role = Role(role)
	inv.CreatedAt = timeFromUnixNano(createdAt)
	inv.ExpiresAt = timeFromUnixNano(expiresAt)
	inv.UsedAt = nullableTime(usedAt)
	if usedBy.Valid {
		inv.UsedByUserID = usedBy.String
	}
	inv.RevokedAt = nullableTime(revokedAt)
	return inv, nil
}
