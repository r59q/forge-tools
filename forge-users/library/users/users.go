package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ListUsers returns all user accounts ordered by creation time.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	var out []User
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(
			ctx,
			`SELECT id, role, status, display_name, login, email, created_at, updated_at
			 FROM users
			 ORDER BY created_at ASC, id ASC`,
		)
		if err != nil {
			return fmt.Errorf("%w: list users: %w", ErrStorage, err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return err
			}
			out = append(out, u)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("%w: iterate users: %w", ErrStorage, err)
		}
		return nil
	})
	return out, err
}

// GetUser returns the user account identified by userID.
func (s *Store) GetUser(ctx context.Context, userID string) (User, error) {
	if !ValidUserID(userID) {
		return User{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	var user User
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		user, txErr = getUserTx(ctx, tx, userID)
		return txErr
	})
	return user, err
}

// UpdateUserRole updates a user's role, refusing to demote the last active admin.
func (s *Store) UpdateUserRole(ctx context.Context, userID string, role Role) (User, error) {
	if !ValidUserID(userID) {
		return User{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	if !role.Valid() {
		return User{}, fmt.Errorf("%w: invalid role", ErrInvalid)
	}

	var updated User
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Role == role {
			updated = u
			return nil
		}
		if u.Role == RoleAdmin && role != RoleAdmin && u.Active() {
			if err := ensureMultipleActiveAdminsTx(ctx, tx); err != nil {
				return err
			}
		}

		now := s.nowUnixNano()
		if _, err := tx.ExecContext(
			ctx,
			"UPDATE users SET role = ?, updated_at = ? WHERE id = ?",
			string(role), now, userID,
		); err != nil {
			return fmt.Errorf("%w: update user role: %w", ErrStorage, err)
		}
		u.Role = role
		u.UpdatedAt = timeFromUnixNano(now)
		updated = u
		return nil
	})
	return updated, err
}

// DisableUser disables a user account, revokes all active sessions, and clears
// any pending link flows for the user. Refuses to disable the last active admin.
func (s *Store) DisableUser(ctx context.Context, userID string) (User, error) {
	if !ValidUserID(userID) {
		return User{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}

	var updated User
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Active() && u.Role == RoleAdmin {
			if err := ensureMultipleActiveAdminsTx(ctx, tx); err != nil {
				return err
			}
		}

		now := s.nowUnixNano()
		if u.Active() {
			if _, err := tx.ExecContext(
				ctx,
				"UPDATE users SET status = ?, updated_at = ? WHERE id = ?",
				string(StatusDisabled), now, userID,
			); err != nil {
				return fmt.Errorf("%w: disable user: %w", ErrStorage, err)
			}
			u.Status = StatusDisabled
			u.UpdatedAt = timeFromUnixNano(now)
		}
		if _, err := revokeUserSessionsTx(ctx, tx, userID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE target_user_id = ?", userID); err != nil {
			return fmt.Errorf("%w: delete target auth flows: %w", ErrStorage, err)
		}
		updated = u
		return nil
	})
	return updated, err
}

// EnableUser re-enables a disabled user account. Previously revoked sessions
// remain revoked.
func (s *Store) EnableUser(ctx context.Context, userID string) (User, error) {
	if !ValidUserID(userID) {
		return User{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}

	var updated User
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Active() {
			updated = u
			return nil
		}

		now := s.nowUnixNano()
		if _, err := tx.ExecContext(
			ctx,
			"UPDATE users SET status = ?, updated_at = ? WHERE id = ?",
			string(StatusActive), now, userID,
		); err != nil {
			return fmt.Errorf("%w: enable user: %w", ErrStorage, err)
		}
		u.Status = StatusActive
		u.UpdatedAt = timeFromUnixNano(now)
		updated = u
		return nil
	})
	return updated, err
}

func createUserTx(ctx context.Context, tx *sql.Tx, role Role, ext ExternalIdentity, now int64) (User, error) {
	return insertUserTx(ctx, tx, role, ext.DisplayName, ext.Login, ext.Email, now)
}

func insertUserTx(
	ctx context.Context,
	tx *sql.Tx,
	role Role,
	displayName, login, email string,
	now int64,
) (User, error) {
	id := randomID("usr_")
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO users (id, role, status, display_name, login, email, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, string(role), string(StatusActive), displayName, login, email, now, now,
	); err != nil {
		return User{}, fmt.Errorf("%w: insert user: %w", ErrStorage, err)
	}
	// Permanently disable first-admin bootstrap as soon as any user exists.
	if _, err := tx.ExecContext(
		ctx,
		"UPDATE bootstrap_state SET code_hash = NULL, disabled = 1 WHERE id = 1 AND disabled = 0",
	); err != nil {
		return User{}, fmt.Errorf("%w: disable bootstrap after user creation: %w", ErrStorage, err)
	}

	ts := timeFromUnixNano(now)
	return User{
		ID:          id,
		Role:        role,
		Status:      StatusActive,
		DisplayName: displayName,
		Login:       login,
		Email:       email,
		CreatedAt:   ts,
		UpdatedAt:   ts,
	}, nil
}

func getUserTx(ctx context.Context, tx *sql.Tx, userID string) (User, error) {
	row := tx.QueryRowContext(
		ctx,
		`SELECT id, role, status, display_name, login, email, created_at, updated_at
		 FROM users WHERE id = ?`,
		userID,
	)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func countUsersTx(ctx context.Context, tx *sql.Tx) (int, error) {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return 0, fmt.Errorf("%w: count users: %w", ErrStorage, err)
	}
	return count, nil
}

func ensureMultipleActiveAdminsTx(ctx context.Context, tx *sql.Tx) error {
	var count int
	if err := tx.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM users WHERE role = ? AND status = ?",
		string(RoleAdmin), string(StatusActive),
	).Scan(&count); err != nil {
		return fmt.Errorf("%w: count active admins: %w", ErrStorage, err)
	}
	if count <= 1 {
		return ErrLastAdmin
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (User, error) {
	var (
		u         User
		role      string
		status    string
		createdAt int64
		updatedAt int64
	)
	if err := row.Scan(
		&u.ID, &role, &status, &u.DisplayName, &u.Login, &u.Email, &createdAt, &updatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, err
		}
		return User{}, fmt.Errorf("%w: scan user: %w", ErrStorage, err)
	}
	u.Role = Role(role)
	u.Status = Status(status)
	u.CreatedAt = timeFromUnixNano(createdAt)
	u.UpdatedAt = timeFromUnixNano(updatedAt)
	return u, nil
}
