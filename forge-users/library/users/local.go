package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type localCredential struct {
	userID   string
	username string
	hash     []byte
	salt     []byte
	iter     int
}

// BootstrapLocalAdmin atomically verifies bootstrap availability (and the
// optional bootstrap code when configured), creates the initial admin user
// with local username and password credentials, permanently disables
// bootstrap, and issues a session.
func (s *Store) BootstrapLocalAdmin(ctx context.Context, in LocalBootstrapInput) (AuthResult, error) {
	username, err := NormalizeUsername(in.Username)
	if err != nil {
		return AuthResult{}, err
	}
	if err := validatePassword(in.Password); err != nil {
		return AuthResult{}, err
	}
	displayName := clampMetadata(in.DisplayName)
	email := clampMetadata(in.Email)

	var codeHash []byte
	if in.BootstrapCode != "" {
		digest := digestSecret(in.BootstrapCode)
		codeHash = digest[:]
	}

	if err := s.readTx(ctx, func(tx *sql.Tx) error {
		return verifyBootstrapHashTx(ctx, tx, codeHash)
	}); err != nil {
		return AuthResult{}, err
	}

	pwHash, pwSalt, err := hashPassword(in.Password, s.passwordIter)
	if err != nil {
		return AuthResult{}, err
	}

	var result AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		if err := verifyBootstrapHashTx(ctx, tx, codeHash); err != nil {
			return err
		}
		now := s.nowUnixNano()
		user, err := insertUserTx(ctx, tx, RoleAdmin, displayName, username, email, now)
		if err != nil {
			return err
		}
		if err := insertLocalCredentialTx(ctx, tx, user.ID, username, pwHash, pwSalt, s.passwordIter, now, true); err != nil {
			return err
		}
		if err := markBootstrapClaimedTx(ctx, tx, user.ID, now); err != nil {
			return err
		}
		session, err := createSessionTx(ctx, tx, user.ID, now, s.sessionTTL)
		if err != nil {
			return err
		}
		result = AuthResult{
			User:    user,
			Session: session,
			Created: true,
		}
		return nil
	})
	return result, err
}

// AuthenticateLocal verifies local username and password credentials for an
// existing active user and issues a fresh session.
func (s *Store) AuthenticateLocal(ctx context.Context, in LocalLoginInput) (AuthResult, error) {
	username, userErr := NormalizeUsername(in.Username)

	var (
		cred      localCredential
		found     bool
		userCount int
	)
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		if userErr == nil {
			var txErr error
			cred, found, txErr = findLocalCredentialByUsernameTx(ctx, tx, username)
			if txErr != nil {
				return txErr
			}
		}
		if !found {
			var txErr error
			userCount, txErr = countUsersTx(ctx, tx)
			return txErr
		}
		return nil
	})
	if err != nil {
		return AuthResult{}, err
	}
	if !found && userCount == 0 {
		return AuthResult{}, ErrBootstrapRequired
	}
	if !found {
		dummyVerifyPassword(in.Password, s.passwordIter)
		return AuthResult{}, ErrInvalidCredentials
	}
	if !verifyPassword(in.Password, cred.salt, cred.hash, cred.iter) {
		return AuthResult{}, ErrInvalidCredentials
	}

	var result AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, cred.userID)
		if err != nil {
			return err
		}
		if !u.Active() {
			return ErrUserDisabled
		}
		now := s.nowUnixNano()
		if _, err := tx.ExecContext(
			ctx,
			"UPDATE local_credentials SET last_login_at = ? WHERE user_id = ?",
			now, u.ID,
		); err != nil {
			return fmt.Errorf("%w: update local credential login time: %w", ErrStorage, err)
		}
		session, err := createSessionTx(ctx, tx, u.ID, now, s.sessionTTL)
		if err != nil {
			return err
		}
		result = AuthResult{
			User:    u,
			Session: session,
			Created: false,
		}
		return nil
	})
	return result, err
}

// RegisterLocalWithInvite atomically redeems a single-use invite token,
// creates a new user account with the invite's role and local credentials, and
// issues a session.
func (s *Store) RegisterLocalWithInvite(ctx context.Context, in LocalRegisterInviteInput) (AuthResult, error) {
	if in.InviteToken == "" {
		return AuthResult{}, ErrInvalidInvite
	}
	username, err := NormalizeUsername(in.Username)
	if err != nil {
		return AuthResult{}, err
	}
	if err := validatePassword(in.Password); err != nil {
		return AuthResult{}, err
	}
	displayName := clampMetadata(in.DisplayName)
	email := clampMetadata(in.Email)
	tokenDigest := digestSecret(in.InviteToken)

	if err := s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := validateInviteHashTx(ctx, tx, tokenDigest[:], s.nowUnixNano()); err != nil {
			return err
		}
		exists, err := localUsernameExistsTx(ctx, tx, username)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w: username already taken", ErrConflict)
		}
		return nil
	}); err != nil {
		return AuthResult{}, err
	}

	pwHash, pwSalt, err := hashPassword(in.Password, s.passwordIter)
	if err != nil {
		return AuthResult{}, err
	}

	var result AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		now := s.nowUnixNano()
		inv, err := validateInviteHashTx(ctx, tx, tokenDigest[:], now)
		if err != nil {
			return err
		}
		exists, err := localUsernameExistsTx(ctx, tx, username)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w: username already taken", ErrConflict)
		}
		user, err := insertUserTx(ctx, tx, inv.Role, displayName, username, email, now)
		if err != nil {
			return err
		}
		if err := insertLocalCredentialTx(ctx, tx, user.ID, username, pwHash, pwSalt, s.passwordIter, now, true); err != nil {
			return err
		}
		if err := markInviteRedeemedTx(ctx, tx, inv.ID, user.ID, now); err != nil {
			return err
		}
		session, err := createSessionTx(ctx, tx, user.ID, now, s.sessionTTL)
		if err != nil {
			return err
		}
		result = AuthResult{
			User:    user,
			Session: session,
			Created: true,
		}
		return nil
	})
	return result, err
}

// HasLocalCredential reports whether userID has local password credentials.
func (s *Store) HasLocalCredential(ctx context.Context, userID string) (bool, error) {
	if !ValidUserID(userID) {
		return false, fmt.Errorf("%w: invalid user_id", ErrInvalid)
	}
	var has bool
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := getUserTx(ctx, tx, userID); err != nil {
			return err
		}
		var txErr error
		has, txErr = hasLocalCredentialTx(ctx, tx, userID)
		return txErr
	})
	return has, err
}

func insertLocalCredentialTx(
	ctx context.Context,
	tx *sql.Tx,
	userID, username string,
	hash, salt []byte,
	iter int,
	now int64,
	loggedIn bool,
) error {
	var lastLogin any
	if loggedIn {
		lastLogin = now
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO local_credentials
		 (user_id, username, password_hash, password_salt, password_iter, created_at, updated_at, last_login_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, username, hash, salt, iter, now, now, lastLogin,
	); err != nil {
		return fmt.Errorf("%w: insert local credential: %w", ErrStorage, err)
	}
	return nil
}

func findLocalCredentialByUsernameTx(ctx context.Context, tx *sql.Tx, username string) (localCredential, bool, error) {
	var cred localCredential
	err := tx.QueryRowContext(
		ctx,
		`SELECT user_id, username, password_hash, password_salt, password_iter
		 FROM local_credentials
		 WHERE username = ?`,
		username,
	).Scan(&cred.userID, &cred.username, &cred.hash, &cred.salt, &cred.iter)
	if errors.Is(err, sql.ErrNoRows) {
		return localCredential{}, false, nil
	}
	if err != nil {
		return localCredential{}, false, fmt.Errorf("%w: read local credential: %w", ErrStorage, err)
	}
	return cred, true, nil
}

func localUsernameExistsTx(ctx context.Context, tx *sql.Tx, username string) (bool, error) {
	var count int
	if err := tx.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM local_credentials WHERE username = ?",
		username,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("%w: check local username: %w", ErrStorage, err)
	}
	return count > 0, nil
}

func hasLocalCredentialTx(ctx context.Context, tx *sql.Tx, userID string) (bool, error) {
	var count int
	if err := tx.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM local_credentials WHERE user_id = ?",
		userID,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("%w: check user local credential: %w", ErrStorage, err)
	}
	return count > 0, nil
}
