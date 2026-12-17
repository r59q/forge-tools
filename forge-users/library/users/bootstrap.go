package users

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
)

func (s *Store) initBootstrap(ctx context.Context, configuredCode string) error {
	var generated string

	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		userCount, err := countUsersTx(ctx, tx)
		if err != nil {
			return err
		}
		now := s.nowUnixNano()
		if userCount > 0 {
			return upsertBootstrapDisabledTx(ctx, tx, now)
		}
		if configuredCode != "" {
			digest := digestSecret(configuredCode)
			return upsertBootstrapActiveTx(ctx, tx, digest[:], now)
		}

		active, err := hasActiveBootstrapTx(ctx, tx)
		if err != nil {
			return err
		}
		if active {
			return nil
		}

		code, digest := randomSecret()
		if err := upsertBootstrapActiveTx(ctx, tx, digest[:], now); err != nil {
			return err
		}
		generated = code
		return nil
	})
	if err != nil {
		return err
	}

	if generated != "" {
		s.bootstrapMu.Lock()
		s.bootstrapCode = generated
		s.bootstrapMu.Unlock()
	}
	return nil
}

// TakeBootstrapCode returns the freshly generated one-time bootstrap code at
// most once for operator logging, then clears it from memory.
// It returns ("", false) when a pre-configured code was supplied, when bootstrap
// was initialized in an earlier process, or when at least one user already exists.
func (s *Store) TakeBootstrapCode() (string, bool) {
	s.bootstrapMu.Lock()
	defer s.bootstrapMu.Unlock()

	if s.bootstrapCode == "" {
		return "", false
	}
	code := s.bootstrapCode
	s.bootstrapCode = ""
	return code, true
}

// BootstrapRequired reports whether zero users exist and first-admin bootstrap
// is still active.
func (s *Store) BootstrapRequired(ctx context.Context) (bool, error) {
	var required bool
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		userCount, err := countUsersTx(ctx, tx)
		if err != nil {
			return err
		}
		if userCount > 0 {
			required = false
			return nil
		}
		active, err := hasActiveBootstrapTx(ctx, tx)
		if err != nil {
			return err
		}
		required = active
		return nil
	})
	return required, err
}

// ClaimBootstrap atomically verifies the one-time bootstrap code in constant
// time, creates the initial admin account, links the external identity,
// permanently invalidates bootstrap, and issues a session.
func (s *Store) ClaimBootstrap(ctx context.Context, code string, ext ExternalIdentity) (AuthResult, error) {
	if code == "" {
		return AuthResult{}, ErrInvalidBootstrapCode
	}
	cleanExt, err := validateExternalIdentity(ext)
	if err != nil {
		return AuthResult{}, err
	}
	digest := digestSecret(code)
	return s.claimBootstrapByHash(ctx, digest[:], cleanExt)
}

func (s *Store) claimBootstrapByHash(ctx context.Context, codeHash []byte, ext ExternalIdentity) (AuthResult, error) {
	var result AuthResult
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		result, txErr = s.claimBootstrapHashTx(ctx, tx, codeHash, ext)
		return txErr
	})
	if err != nil {
		return AuthResult{}, err
	}

	s.bootstrapMu.Lock()
	s.bootstrapCode = ""
	s.bootstrapMu.Unlock()
	return result, nil
}

func (s *Store) claimBootstrapHashTx(ctx context.Context, tx *sql.Tx, codeHash []byte, ext ExternalIdentity) (AuthResult, error) {
	if err := verifyBootstrapHashTx(ctx, tx, codeHash); err != nil {
		return AuthResult{}, err
	}

	now := s.nowUnixNano()
	user, err := createUserTx(ctx, tx, RoleAdmin, ext, now)
	if err != nil {
		return AuthResult{}, err
	}
	identity, err := linkIdentityTx(ctx, tx, user.ID, ext, now, true)
	if err != nil {
		return AuthResult{}, err
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE bootstrap_state
		 SET code_hash = NULL, disabled = 1, claimed_at = ?, claimed_by_user_id = ?
		 WHERE id = 1`,
		now, user.ID,
	); err != nil {
		return AuthResult{}, fmt.Errorf("%w: invalidate bootstrap: %w", ErrStorage, err)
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

func verifyBootstrapHashTx(ctx context.Context, tx *sql.Tx, codeHash []byte) error {
	userCount, err := countUsersTx(ctx, tx)
	if err != nil {
		return err
	}
	if userCount > 0 {
		return ErrBootstrapClosed
	}

	var (
		storedHash []byte
		disabled   int
	)
	err = tx.QueryRowContext(
		ctx,
		"SELECT code_hash, disabled FROM bootstrap_state WHERE id = 1",
	).Scan(&storedHash, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBootstrapClosed
	}
	if err != nil {
		return fmt.Errorf("%w: read bootstrap state: %w", ErrStorage, err)
	}
	if disabled != 0 || len(storedHash) != sha256.Size {
		return ErrBootstrapClosed
	}
	if !constantTimeDigestEqual(storedHash, codeHash) {
		return ErrInvalidBootstrapCode
	}
	return nil
}

func hasActiveBootstrapTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	var (
		storedHash []byte
		disabled   int
	)
	err := tx.QueryRowContext(
		ctx,
		"SELECT code_hash, disabled FROM bootstrap_state WHERE id = 1",
	).Scan(&storedHash, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: read bootstrap state: %w", ErrStorage, err)
	}
	return disabled == 0 && len(storedHash) == sha256.Size, nil
}

func upsertBootstrapActiveTx(ctx context.Context, tx *sql.Tx, codeHash []byte, now int64) error {
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO bootstrap_state (id, code_hash, disabled, created_at)
		 VALUES (1, ?, 0, ?)
		 ON CONFLICT (id) DO UPDATE SET code_hash = excluded.code_hash, disabled = 0, claimed_at = NULL, claimed_by_user_id = NULL`,
		codeHash, now,
	)
	if err != nil {
		return fmt.Errorf("%w: initialize bootstrap state: %w", ErrStorage, err)
	}
	return nil
}

func upsertBootstrapDisabledTx(ctx context.Context, tx *sql.Tx, now int64) error {
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO bootstrap_state (id, code_hash, disabled, created_at)
		 VALUES (1, NULL, 1, ?)
		 ON CONFLICT (id) DO UPDATE SET code_hash = NULL, disabled = 1`,
		now,
	)
	if err != nil {
		return fmt.Errorf("%w: disable bootstrap state: %w", ErrStorage, err)
	}
	return nil
}
