package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CreateAuthFlow persists a short-lived, single-use OAuth/OIDC authorization
// flow with generated state, PKCE code_verifier, and nonce values.
func (s *Store) CreateAuthFlow(ctx context.Context, in CreateAuthFlowInput) (AuthFlow, error) {
	secretHash, ttl, err := s.validateFlowInput(in)
	if err != nil {
		return AuthFlow{}, err
	}

	state, stateHash := randomSecret()
	codeVerifier := randomToken()
	nonce := randomToken()
	now := s.nowUnixNano()
	expiresAt := timeFromUnixNano(now).Add(ttl).UnixNano()

	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		if err := validateFlowPreconditionsTx(ctx, tx, in, secretHash, now); err != nil {
			return err
		}
		var hashArg any
		if len(secretHash) > 0 {
			hashArg = secretHash
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO auth_flows (
			   state_hash, provider_id, code_verifier, nonce, intent,
			   target_user_id, secret_hash, redirect_uri, redirect_target, created_at, expires_at
			 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			stateHash[:], in.ProviderID, codeVerifier, nonce, string(in.Intent),
			in.TargetUserID, hashArg, in.RedirectURI, in.RedirectTarget, now, expiresAt,
		); err != nil {
			return fmt.Errorf("%w: insert auth flow: %w", ErrStorage, err)
		}
		return nil
	})
	if err != nil {
		return AuthFlow{}, err
	}

	return AuthFlow{
		State:          state,
		ProviderID:     in.ProviderID,
		CodeVerifier:   codeVerifier,
		Nonce:          nonce,
		Intent:         in.Intent,
		TargetUserID:   in.TargetUserID,
		RedirectURI:    in.RedirectURI,
		RedirectTarget: in.RedirectTarget,
		CreatedAt:      timeFromUnixNano(now),
		ExpiresAt:      timeFromUnixNano(expiresAt),
		secretHash:     secretHash,
	}, nil
}

// ConsumeAuthFlow atomically deletes and returns the single-use authorization
// flow matching state. Expired, unknown, or already-consumed states fail with
// ErrInvalidFlow.
func (s *Store) ConsumeAuthFlow(ctx context.Context, state string) (AuthFlow, error) {
	if state == "" {
		return AuthFlow{}, ErrInvalidFlow
	}
	stateHash := digestSecret(state)
	now := s.nowUnixNano()

	var (
		flow    AuthFlow
		found   bool
		expired bool
	)
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var (
			intent    string
			createdAt int64
			expiresAt int64
		)
		err := tx.QueryRowContext(
			ctx,
			`SELECT provider_id, code_verifier, nonce, intent, target_user_id, secret_hash,
			        redirect_uri, redirect_target, created_at, expires_at
			 FROM auth_flows
			 WHERE state_hash = ?`,
			stateHash[:],
		).Scan(
			&flow.ProviderID, &flow.CodeVerifier, &flow.Nonce, &intent,
			&flow.TargetUserID, &flow.secretHash, &flow.RedirectURI, &flow.RedirectTarget,
			&createdAt, &expiresAt,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: read auth flow: %w", ErrStorage, err)
		}

		if _, err := tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE state_hash = ?", stateHash[:]); err != nil {
			return fmt.Errorf("%w: delete auth flow: %w", ErrStorage, err)
		}
		found = true
		if expiresAt <= now {
			expired = true
			return nil
		}
		flow.State = state
		flow.Intent = FlowIntent(intent)
		flow.CreatedAt = timeFromUnixNano(createdAt)
		flow.ExpiresAt = timeFromUnixNano(expiresAt)
		return nil
	})
	if err != nil {
		return AuthFlow{}, err
	}
	if !found {
		return AuthFlow{}, ErrInvalidFlow
	}
	if expired {
		return AuthFlow{}, fmt.Errorf("%w: %w", ErrInvalidFlow, ErrExpired)
	}
	return flow, nil
}

func (s *Store) deleteAuthFlow(ctx context.Context, state string) {
	if state == "" {
		return
	}
	stateHash := digestSecret(state)
	_ = s.writeTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE state_hash = ?", stateHash[:])
		return err
	})
}

func (s *Store) validateFlowInput(in CreateAuthFlowInput) ([]byte, time.Duration, error) {
	if !ValidProviderID(in.ProviderID) {
		return nil, 0, fmt.Errorf("%w: invalid provider_id", ErrInvalid)
	}
	if !in.Intent.Valid() {
		return nil, 0, fmt.Errorf("%w: invalid flow intent", ErrInvalid)
	}
	if in.TTL < 0 {
		return nil, 0, fmt.Errorf("%w: flow ttl must not be negative", ErrInvalid)
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = s.flowTTL
	}

	secretHash, err := extractFlowSecretHash(in)
	if err != nil {
		return nil, 0, err
	}
	return secretHash, ttl, nil
}

func extractFlowSecretHash(in CreateAuthFlowInput) ([]byte, error) {
	switch in.Intent {
	case FlowIntentLogin:
		if in.TargetUserID != "" || in.BootstrapCode != "" || in.InviteToken != "" {
			return nil, fmt.Errorf("%w: login flow cannot carry target_user_id, bootstrap_code, or invite_token", ErrInvalid)
		}
		return nil, nil
	case FlowIntentLink:
		if !ValidUserID(in.TargetUserID) {
			return nil, fmt.Errorf("%w: link flow requires valid target_user_id", ErrInvalid)
		}
		if in.BootstrapCode != "" || in.InviteToken != "" {
			return nil, fmt.Errorf("%w: link flow cannot carry bootstrap_code or invite_token", ErrInvalid)
		}
		return nil, nil
	case FlowIntentBootstrap:
		if in.TargetUserID != "" || in.InviteToken != "" {
			return nil, fmt.Errorf("%w: bootstrap flow cannot carry target_user_id or invite_token", ErrInvalid)
		}
		if in.BootstrapCode == "" {
			return nil, nil
		}
		sum := digestSecret(in.BootstrapCode)
		return sum[:], nil
	case FlowIntentInvite:
		if in.TargetUserID != "" || in.BootstrapCode != "" {
			return nil, fmt.Errorf("%w: invite flow cannot carry target_user_id or bootstrap_code", ErrInvalid)
		}
		if in.InviteToken == "" {
			return nil, nil
		}
		sum := digestSecret(in.InviteToken)
		return sum[:], nil
	default:
		return nil, fmt.Errorf("%w: unsupported flow intent", ErrInvalid)
	}
}

func validateFlowPreconditionsTx(
	ctx context.Context,
	tx *sql.Tx,
	in CreateAuthFlowInput,
	secretHash []byte,
	now int64,
) error {
	switch in.Intent {
	case FlowIntentLink:
		u, err := getUserTx(ctx, tx, in.TargetUserID)
		if err != nil {
			return err
		}
		if !u.Active() {
			return ErrUserDisabled
		}
		return nil
	case FlowIntentBootstrap:
		if len(secretHash) > 0 {
			return verifyBootstrapHashTx(ctx, tx, secretHash)
		}
		userCount, err := countUsersTx(ctx, tx)
		if err != nil {
			return err
		}
		if userCount > 0 {
			return ErrBootstrapClosed
		}
		return nil
	case FlowIntentInvite:
		if len(secretHash) > 0 {
			_, err := validateInviteHashTx(ctx, tx, secretHash, now)
			return err
		}
		return nil
	default:
		return nil
	}
}
