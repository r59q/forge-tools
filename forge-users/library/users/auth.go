package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// StartAuth persists a short-lived single-use OAuth/OIDC authorization state
// and constructs the external provider's authorization URL.
func (s *Store) StartAuth(ctx context.Context, in StartAuthInput) (StartAuthResult, error) {
	rp, err := s.lookupProvider(in.ProviderID)
	if err != nil {
		return StartAuthResult{}, err
	}

	flow, err := s.CreateAuthFlow(ctx, CreateAuthFlowInput(in))
	if err != nil {
		return StartAuthResult{}, err
	}

	authURL, err := rp.provider.AuthURL(ctx, AuthRequest{
		State:               flow.State,
		CodeChallenge:       pkceS256Challenge(flow.CodeVerifier),
		CodeChallengeMethod: pkceMethodS256,
		Nonce:               flow.Nonce,
		RedirectURI:         flow.RedirectURI,
	})
	if err != nil {
		s.deleteAuthFlow(ctx, flow.State)
		return StartAuthResult{}, wrapProviderErr(err)
	}
	if authURL == "" {
		s.deleteAuthFlow(ctx, flow.State)
		return StartAuthResult{}, fmt.Errorf("%w: provider returned empty auth URL", ErrProvider)
	}

	return StartAuthResult{
		AuthURL:   authURL,
		State:     flow.State,
		ExpiresAt: flow.ExpiresAt,
	}, nil
}

// CompleteAuth atomically consumes the single-use authorization state, exchanges
// the callback code with the registered Provider outside any database
// transaction, and atomically applies the flow intent (login, bootstrap,
// invite, or link).
func (s *Store) CompleteAuth(ctx context.Context, in CompleteAuthInput) (CompleteAuthResult, error) {
	if in.State == "" {
		return CompleteAuthResult{}, ErrInvalidFlow
	}
	if in.Code == "" {
		return CompleteAuthResult{}, fmt.Errorf("%w: callback code is required", ErrInvalid)
	}

	flow, err := s.ConsumeAuthFlow(ctx, in.State)
	if err != nil {
		return CompleteAuthResult{}, err
	}

	ext, err := s.exchangeProviderCode(ctx, flow, in.Code)
	if err != nil {
		return CompleteAuthResult{}, err
	}

	switch flow.Intent {
	case FlowIntentBootstrap:
		return s.completeBootstrapFlow(ctx, flow, in.BootstrapCode, ext)
	case FlowIntentInvite:
		return s.completeInviteFlow(ctx, flow, in.InviteToken, ext)
	case FlowIntentLink:
		return s.completeLinkFlow(ctx, flow, ext)
	case FlowIntentLogin:
		return s.completeLoginFlow(ctx, flow, ext)
	default:
		return CompleteAuthResult{}, ErrInvalidFlow
	}
}

// AuthenticateIdentity signs in an existing linked user or provisions a new
// user if the external identity matches an admin-configured allowlist entry.
// Unrecognized identities without an allowlist match are rejected with
// ErrRegistrationClosed (or ErrBootstrapRequired when zero users exist).
func (s *Store) AuthenticateIdentity(ctx context.Context, ext ExternalIdentity) (AuthResult, error) {
	cleanExt, err := validateExternalIdentity(ext)
	if err != nil {
		return AuthResult{}, err
	}

	var result AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		result, txErr = s.authenticateIdentityTx(ctx, tx, cleanExt)
		return txErr
	})
	return result, err
}

func (s *Store) exchangeProviderCode(ctx context.Context, flow AuthFlow, code string) (ExternalIdentity, error) {
	rp, err := s.lookupProvider(flow.ProviderID)
	if err != nil {
		return ExternalIdentity{}, err
	}

	ext, err := rp.provider.Exchange(ctx, ExchangeRequest{
		Code:         code,
		CodeVerifier: flow.CodeVerifier,
		Nonce:        flow.Nonce,
		RedirectURI:  flow.RedirectURI,
	})
	if err != nil {
		return ExternalIdentity{}, wrapProviderErr(err)
	}
	if ext.ProviderID == "" {
		ext.ProviderID = flow.ProviderID
	}
	if ext.ProviderID != flow.ProviderID {
		return ExternalIdentity{}, fmt.Errorf("%w: provider ID mismatch", ErrProvider)
	}
	cleanExt, err := validateExternalIdentity(ext)
	if err != nil {
		return ExternalIdentity{}, fmt.Errorf("%w: %w", ErrProvider, err)
	}
	return cleanExt, nil
}

func (s *Store) completeBootstrapFlow(
	ctx context.Context,
	flow AuthFlow,
	code string,
	ext ExternalIdentity,
) (CompleteAuthResult, error) {
	hash, err := resolveFlowSecretHash(flow.secretHash, code, false, ErrInvalidBootstrapCode)
	if err != nil {
		return CompleteAuthResult{}, err
	}
	res, err := s.claimBootstrapByHash(ctx, hash, ext)
	if err != nil {
		return CompleteAuthResult{}, err
	}
	return authToCompleteResult(flow, res), nil
}

func (s *Store) completeInviteFlow(
	ctx context.Context,
	flow AuthFlow,
	token string,
	ext ExternalIdentity,
) (CompleteAuthResult, error) {
	hash, err := resolveFlowSecretHash(flow.secretHash, token, true, ErrInvalidInvite)
	if err != nil {
		return CompleteAuthResult{}, err
	}
	var res AuthResult
	err = s.writeTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		res, txErr = s.redeemInviteHashTx(ctx, tx, hash, ext)
		return txErr
	})
	if err != nil {
		return CompleteAuthResult{}, err
	}
	return authToCompleteResult(flow, res), nil
}

func (s *Store) completeLinkFlow(
	ctx context.Context,
	flow AuthFlow,
	ext ExternalIdentity,
) (CompleteAuthResult, error) {
	var (
		user     User
		identity LinkedIdentity
	)
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		u, err := getUserTx(ctx, tx, flow.TargetUserID)
		if err != nil {
			return err
		}
		if !u.Active() {
			return ErrUserDisabled
		}
		linked, err := linkIdentityTx(ctx, tx, u.ID, ext, s.nowUnixNano(), false)
		if err != nil {
			return err
		}
		user = u
		identity = linked
		return nil
	})
	if err != nil {
		return CompleteAuthResult{}, err
	}

	return CompleteAuthResult{
		Intent:         flow.Intent,
		User:           user,
		Identity:       identity,
		RedirectTarget: flow.RedirectTarget,
	}, nil
}

func (s *Store) completeLoginFlow(
	ctx context.Context,
	flow AuthFlow,
	ext ExternalIdentity,
) (CompleteAuthResult, error) {
	res, err := s.AuthenticateIdentity(ctx, ext)
	if err != nil {
		return CompleteAuthResult{}, err
	}
	return authToCompleteResult(flow, res), nil
}

func (s *Store) authenticateIdentityTx(ctx context.Context, tx *sql.Tx, ext ExternalIdentity) (AuthResult, error) {
	now := s.nowUnixNano()

	existing, found, err := findIdentityTx(ctx, tx, ext.ProviderID, ext.Subject)
	if err != nil {
		return AuthResult{}, err
	}
	if found {
		return s.loginExistingIdentityTx(ctx, tx, existing, ext, now)
	}

	userCount, err := countUsersTx(ctx, tx)
	if err != nil {
		return AuthResult{}, err
	}
	if userCount == 0 {
		return AuthResult{}, ErrBootstrapRequired
	}

	entry, allowed, err := findAllowlistTx(ctx, tx, ext.ProviderID, ext.Subject)
	if err != nil {
		return AuthResult{}, err
	}
	if !allowed || (entry.Issuer != "" && entry.Issuer != ext.Issuer) {
		return AuthResult{}, ErrRegistrationClosed
	}

	user, err := createUserTx(ctx, tx, entry.Role, ext, now)
	if err != nil {
		return AuthResult{}, err
	}
	identity, err := linkIdentityTx(ctx, tx, user.ID, ext, now, true)
	if err != nil {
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

func (s *Store) loginExistingIdentityTx(
	ctx context.Context,
	tx *sql.Tx,
	existing LinkedIdentity,
	ext ExternalIdentity,
	now int64,
) (AuthResult, error) {
	if existing.Issuer != "" && ext.Issuer != "" && existing.Issuer != ext.Issuer {
		return AuthResult{}, ErrIdentityConflict
	}
	user, err := getUserTx(ctx, tx, existing.UserID)
	if err != nil {
		return AuthResult{}, err
	}
	if !user.Active() {
		return AuthResult{}, ErrUserDisabled
	}

	updatedIdentity, err := touchIdentityLoginTx(ctx, tx, existing, ext, now)
	if err != nil {
		return AuthResult{}, err
	}
	updatedUser, err := refreshUserMetadataTx(ctx, tx, user, ext, now)
	if err != nil {
		return AuthResult{}, err
	}
	session, err := createSessionTx(ctx, tx, updatedUser.ID, now, s.sessionTTL)
	if err != nil {
		return AuthResult{}, err
	}

	return AuthResult{
		User:     updatedUser,
		Identity: updatedIdentity,
		Session:  session,
		Created:  false,
	}, nil
}

func resolveFlowSecretHash(storedHash []byte, provided string, required bool, mismatchErr error) ([]byte, error) {
	switch {
	case len(storedHash) > 0 && provided != "":
		sum := digestSecret(provided)
		if !constantTimeDigestEqual(storedHash, sum[:]) {
			return nil, mismatchErr
		}
		return storedHash, nil
	case len(storedHash) > 0:
		return storedHash, nil
	case provided != "":
		sum := digestSecret(provided)
		return sum[:], nil
	case !required:
		return nil, nil
	default:
		return nil, mismatchErr
	}
}

func authToCompleteResult(flow AuthFlow, res AuthResult) CompleteAuthResult {
	sess := res.Session
	return CompleteAuthResult{
		Intent:         flow.Intent,
		User:           res.User,
		Identity:       res.Identity,
		Session:        &sess,
		Created:        res.Created,
		RedirectTarget: flow.RedirectTarget,
	}
}

func wrapProviderErr(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrProvider, err)
}
