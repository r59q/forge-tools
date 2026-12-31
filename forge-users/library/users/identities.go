package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ListIdentities returns all external identities linked to userID, ordered by link time.
func (s *Store) ListIdentities(ctx context.Context, userID string) ([]LinkedIdentity, error) {
	if !ValidUserID(userID) {
		return nil, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}

	var out []LinkedIdentity
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := getUserTx(ctx, tx, userID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(
			ctx,
			`SELECT id, user_id, provider_id, subject, issuer, display_name, login, email, linked_at, last_login_at
			 FROM external_identities
			 WHERE user_id = ?
			 ORDER BY linked_at ASC, id ASC`,
			userID,
		)
		if err != nil {
			return fmt.Errorf("%w: list identities: %w", ErrStorage, err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			id, err := scanIdentity(rows)
			if err != nil {
				return err
			}
			out = append(out, id)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("%w: iterate identities: %w", ErrStorage, err)
		}
		return nil
	})
	return out, err
}

// GetUserByIdentity resolves the local user and linked identity mapped to
// (providerID, subject).
func (s *Store) GetUserByIdentity(ctx context.Context, providerID, subject string) (User, LinkedIdentity, error) {
	if !ValidProviderID(providerID) || !validOpaqueText(subject, maxSubjectLen) {
		return User{}, LinkedIdentity{}, fmt.Errorf("%w: invalid external identity lookup key", ErrInvalid)
	}

	var (
		user     User
		identity LinkedIdentity
	)
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		found, ok, err := findIdentityTx(ctx, tx, providerID, subject)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		u, err := getUserTx(ctx, tx, found.UserID)
		if err != nil {
			return err
		}
		user = u
		identity = found
		return nil
	})
	return user, identity, err
}

// LinkIdentity attaches an additional external identity to an existing active
// user account without losing user history. It rejects identities already
// linked to another (or the same) user.
func (s *Store) LinkIdentity(ctx context.Context, userID string, ext ExternalIdentity) (LinkedIdentity, error) {
	if !ValidUserID(userID) {
		return LinkedIdentity{}, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	cleanExt, err := validateExternalIdentity(ext)
	if err != nil {
		return LinkedIdentity{}, err
	}

	var linked LinkedIdentity
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !u.Active() {
			return ErrUserDisabled
		}
		var txErr error
		linked, txErr = linkIdentityTx(ctx, tx, userID, cleanExt, s.nowUnixNano(), false)
		return txErr
	})
	return linked, err
}

// UnlinkIdentity removes an external identity from userID while preventing
// removal of the user's last remaining login method.
func (s *Store) UnlinkIdentity(ctx context.Context, userID, providerID, subject string) error {
	if !ValidUserID(userID) || !ValidProviderID(providerID) || !validOpaqueText(subject, maxSubjectLen) {
		return fmt.Errorf("%w: invalid unlink arguments", ErrInvalid)
	}

	return s.writeTx(ctx, func(tx *sql.Tx) error {
		if _, err := getUserTx(ctx, tx, userID); err != nil {
			return err
		}

		existing, ok, err := findIdentityTx(ctx, tx, providerID, subject)
		if err != nil {
			return err
		}
		if !ok || existing.UserID != userID {
			return ErrNotFound
		}

		var count int
		if err := tx.QueryRowContext(
			ctx,
			"SELECT COUNT(*) FROM external_identities WHERE user_id = ?",
			userID,
		).Scan(&count); err != nil {
			return fmt.Errorf("%w: count user identities: %w", ErrStorage, err)
		}
		hasLocal, err := hasLocalCredentialTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if hasLocal {
			count++
		}
		if count <= 1 {
			return ErrLastIdentity
		}

		if _, err := tx.ExecContext(ctx, "DELETE FROM external_identities WHERE id = ?", existing.ID); err != nil {
			return fmt.Errorf("%w: delete identity: %w", ErrStorage, err)
		}
		return nil
	})
}

func linkIdentityTx(
	ctx context.Context,
	tx *sql.Tx,
	userID string,
	ext ExternalIdentity,
	now int64,
	loggedIn bool,
) (LinkedIdentity, error) {
	if _, exists, err := findIdentityTx(ctx, tx, ext.ProviderID, ext.Subject); err != nil {
		return LinkedIdentity{}, err
	} else if exists {
		return LinkedIdentity{}, ErrIdentityConflict
	}

	id := randomID("idn_")
	var lastLogin any
	var lastLoginPtr *timeVal
	if loggedIn {
		lastLogin = now
		lastLoginPtr = &timeVal{ns: now}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO external_identities
		 (id, user_id, provider_id, subject, issuer, display_name, login, email, linked_at, last_login_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID, ext.ProviderID, ext.Subject, ext.Issuer, ext.DisplayName, ext.Login, ext.Email, now, lastLogin,
	); err != nil {
		return LinkedIdentity{}, fmt.Errorf("%w: insert external identity: %w", ErrStorage, err)
	}

	linked := LinkedIdentity{
		ID:          id,
		UserID:      userID,
		ProviderID:  ext.ProviderID,
		Subject:     ext.Subject,
		Issuer:      ext.Issuer,
		DisplayName: ext.DisplayName,
		Login:       ext.Login,
		Email:       ext.Email,
		LinkedAt:    timeFromUnixNano(now),
	}
	if lastLoginPtr != nil {
		t := timeFromUnixNano(lastLoginPtr.ns)
		linked.LastLoginAt = &t
	}
	return linked, nil
}

type timeVal struct{ ns int64 }

func findIdentityTx(ctx context.Context, tx *sql.Tx, providerID, subject string) (LinkedIdentity, bool, error) {
	row := tx.QueryRowContext(
		ctx,
		`SELECT id, user_id, provider_id, subject, issuer, display_name, login, email, linked_at, last_login_at
		 FROM external_identities
		 WHERE provider_id = ? AND subject = ?`,
		providerID, subject,
	)
	identity, err := scanIdentity(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LinkedIdentity{}, false, nil
	}
	if err != nil {
		return LinkedIdentity{}, false, err
	}
	return identity, true, nil
}

func touchIdentityLoginTx(
	ctx context.Context,
	tx *sql.Tx,
	existing LinkedIdentity,
	ext ExternalIdentity,
	now int64,
) (LinkedIdentity, error) {
	issuer := existing.Issuer
	if issuer == "" {
		issuer = ext.Issuer
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE external_identities
		 SET issuer = ?, display_name = ?, login = ?, email = ?, last_login_at = ?
		 WHERE id = ?`,
		issuer, ext.DisplayName, ext.Login, ext.Email, now, existing.ID,
	); err != nil {
		return LinkedIdentity{}, fmt.Errorf("%w: update identity login metadata: %w", ErrStorage, err)
	}

	ts := timeFromUnixNano(now)
	existing.Issuer = issuer
	existing.DisplayName = ext.DisplayName
	existing.Login = ext.Login
	existing.Email = ext.Email
	existing.LastLoginAt = &ts
	return existing, nil
}

func refreshUserMetadataTx(ctx context.Context, tx *sql.Tx, u User, ext ExternalIdentity, now int64) (User, error) {
	displayName := u.DisplayName
	if ext.DisplayName != "" {
		displayName = ext.DisplayName
	}
	login := u.Login
	if ext.Login != "" {
		login = ext.Login
	}
	email := u.Email
	if ext.Email != "" {
		email = ext.Email
	}
	if displayName == u.DisplayName && login == u.Login && email == u.Email {
		return u, nil
	}

	if _, err := tx.ExecContext(
		ctx,
		"UPDATE users SET display_name = ?, login = ?, email = ?, updated_at = ? WHERE id = ?",
		displayName, login, email, now, u.ID,
	); err != nil {
		return User{}, fmt.Errorf("%w: refresh user metadata: %w", ErrStorage, err)
	}
	u.DisplayName = displayName
	u.Login = login
	u.Email = email
	u.UpdatedAt = timeFromUnixNano(now)
	return u, nil
}

func scanIdentity(row rowScanner) (LinkedIdentity, error) {
	var (
		id          LinkedIdentity
		linkedAt    int64
		lastLoginAt sql.NullInt64
	)
	if err := row.Scan(
		&id.ID, &id.UserID, &id.ProviderID, &id.Subject, &id.Issuer,
		&id.DisplayName, &id.Login, &id.Email, &linkedAt, &lastLoginAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LinkedIdentity{}, err
		}
		return LinkedIdentity{}, fmt.Errorf("%w: scan identity: %w", ErrStorage, err)
	}
	id.LinkedAt = timeFromUnixNano(linkedAt)
	id.LastLoginAt = nullableTime(lastLoginAt)
	return id, nil
}
