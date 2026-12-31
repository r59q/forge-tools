// Package users manages user accounts, roles, external identity mappings,
// browser sessions, first-admin bootstrap, invites, allowlists, and OAuth/OIDC
// authorization flow state in a private SQLite database.
package users

import (
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const redactedSecret = "[REDACTED]"

var (
	// ErrInvalid means a caller-supplied argument or configuration value is malformed.
	ErrInvalid = errors.New("users: invalid argument")
	// ErrNotFound means the requested user, identity, session, invite, or allowlist entry does not exist.
	ErrNotFound = errors.New("users: not found")
	// ErrConflict means an operation conflicts with existing state.
	ErrConflict = errors.New("users: conflict")
	// ErrIdentityConflict means an external identity is already linked or its issuer conflicts with a stored link.
	ErrIdentityConflict = errors.New("users: external identity conflict")
	// ErrLastIdentity means unlinking the requested identity would leave a user with no login method.
	ErrLastIdentity = errors.New("users: cannot unlink last identity")
	// ErrLastAdmin means demoting or disabling the user would leave zero active admin accounts.
	ErrLastAdmin = errors.New("users: cannot demote or disable last active admin")
	// ErrUserDisabled means the target user account is disabled.
	ErrUserDisabled = errors.New("users: user disabled")
	// ErrInvalidCredentials means a local username or password did not match an active credential.
	ErrInvalidCredentials = errors.New("users: invalid credentials")
	// ErrInvalidSession means a session token is missing, unknown, expired, revoked, or belongs to a disabled user.
	ErrInvalidSession = errors.New("users: invalid session")
	// ErrExpired means a session, invite, or auth flow has passed its expiration time.
	ErrExpired = errors.New("users: expired")
	// ErrRevoked means a session or invite has been revoked.
	ErrRevoked = errors.New("users: revoked")
	// ErrBootstrapClosed means initial admin bootstrap is no longer available because at least one user exists.
	ErrBootstrapClosed = errors.New("users: bootstrap already completed")
	// ErrBootstrapRequired means no users exist yet and first-admin bootstrap must complete before normal login.
	ErrBootstrapRequired = errors.New("users: bootstrap required")
	// ErrInvalidBootstrapCode means the supplied bootstrap code does not match the active bootstrap code.
	ErrInvalidBootstrapCode = errors.New("users: invalid bootstrap code")
	// ErrRegistrationClosed means an unrecognized external identity has neither a valid invite nor an allowlist match.
	ErrRegistrationClosed = errors.New("users: registration closed")
	// ErrInvalidInvite means an invite token is unknown, expired, revoked, or already redeemed.
	ErrInvalidInvite = errors.New("users: invalid invite")
	// ErrInvalidFlow means an OAuth/OIDC authorization state is unknown, expired, or already consumed.
	ErrInvalidFlow = errors.New("users: invalid auth flow")
	// ErrUnknownProvider means no external identity provider is registered with the given ID.
	ErrUnknownProvider = errors.New("users: unknown provider")
	// ErrProvider means an external identity provider returned an error or invalid identity.
	ErrProvider = errors.New("users: provider failure")
	// ErrStorage means the SQLite store failed to complete a persistence operation.
	ErrStorage = errors.New("users: storage failure")
)

// Role defines the authorization role assigned to a user account.
type Role string

const (
	// RoleAdmin grants full administrative control over users, invites, allowlist, and sessions.
	RoleAdmin Role = "admin"
	// RoleMember grants standard non-administrative user access.
	RoleMember Role = "member"
)

// Valid reports whether r is a supported user role.
func (r Role) Valid() bool {
	return r == RoleAdmin || r == RoleMember
}

// Status describes whether a user account is allowed to authenticate.
type Status string

const (
	// StatusActive marks an enabled user account.
	StatusActive Status = "active"
	// StatusDisabled marks a suspended user account whose sessions are invalid.
	StatusDisabled Status = "disabled"
)

// Valid reports whether s is a supported user status.
func (s Status) Valid() bool {
	return s == StatusActive || s == StatusDisabled
}

// FlowIntent identifies the purpose of an OAuth/OIDC authorization flow.
type FlowIntent string

const (
	// FlowIntentLogin signs in an existing user or an allowlisted external identity.
	FlowIntentLogin FlowIntent = "login"
	// FlowIntentBootstrap claims the initial admin account using the one-time bootstrap code.
	FlowIntentBootstrap FlowIntent = "bootstrap"
	// FlowIntentInvite creates a new user account by redeeming a single-use invite token.
	FlowIntentInvite FlowIntent = "invite"
	// FlowIntentLink links an additional external identity to an existing active user.
	FlowIntentLink FlowIntent = "link"
)

// Valid reports whether f is a supported authorization flow intent.
func (f FlowIntent) Valid() bool {
	switch f {
	case FlowIntentLogin, FlowIntentBootstrap, FlowIntentInvite, FlowIntentLink:
		return true
	default:
		return false
	}
}

// User represents a local user account with an immutable opaque ID.
type User struct {
	ID          string
	Role        Role
	Status      Status
	DisplayName string
	Login       string
	Email       string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Active reports whether the user account is currently enabled.
func (u User) Active() bool {
	return u.Status == StatusActive
}

// ExternalIdentity is the verified identity returned by an external provider.
// ProviderID and Subject form the immutable mapping key; DisplayName, Login, and
// Email are non-authoritative profile snapshots.
type ExternalIdentity struct {
	ProviderID  string
	Subject     string
	Issuer      string
	DisplayName string
	Login       string
	Email       string
}

// LinkedIdentity records an external identity mapped to a local user account.
type LinkedIdentity struct {
	ID          string
	UserID      string
	ProviderID  string
	Subject     string
	Issuer      string
	DisplayName string
	Login       string
	Email       string
	LinkedAt    time.Time
	LastLoginAt *time.Time
}

// Session describes stored metadata for an issued browser or API session.
// Plaintext session tokens are never stored.
type Session struct {
	ID        string
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// IssuedSession pairs a newly created session record with its one-time plaintext token.
type IssuedSession struct {
	Session Session
	Token   string
}

// Format redacts the plaintext session token when formatted with fmt.
func (s IssuedSession) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "IssuedSession{ID:%s UserID:%s Token:%s}", s.Session.ID, s.Session.UserID, redactedSecret)
}

// LogValue redacts the plaintext session token when logged with log/slog.
func (s IssuedSession) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("session_id", s.Session.ID),
		slog.String("user_id", s.Session.UserID),
		slog.Time("expires_at", s.Session.ExpiresAt),
		slog.String("token", redactedSecret),
	)
}

// VerifiedSession returns the active session metadata and current live user account.
type VerifiedSession struct {
	Session Session
	User    User
}

// Invite describes a single-use, expiring, role-scoped registration invite.
type Invite struct {
	ID           string
	Role         Role
	Note         string
	CreatedBy    string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	UsedAt       *time.Time
	UsedByUserID string
	RevokedAt    *time.Time
}

// CreateInviteInput configures creation of a new single-use invite.
type CreateInviteInput struct {
	Role      Role
	TTL       time.Duration
	Note      string
	CreatedBy string
}

// CreatedInvite pairs a newly created invite record with its one-time plaintext token.
type CreatedInvite struct {
	Invite Invite
	Token  string
}

// Format redacts the plaintext invite token when formatted with fmt.
func (i CreatedInvite) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "CreatedInvite{ID:%s Role:%s Token:%s}", i.Invite.ID, i.Invite.Role, redactedSecret)
}

// LogValue redacts the plaintext invite token when logged with log/slog.
func (i CreatedInvite) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invite_id", i.Invite.ID),
		slog.String("role", string(i.Invite.Role)),
		slog.Time("expires_at", i.Invite.ExpiresAt),
		slog.String("token", redactedSecret),
	)
}

// AllowlistEntry pre-approves an immutable external identity for automatic account creation.
type AllowlistEntry struct {
	ID         string
	ProviderID string
	Subject    string
	Issuer     string
	Role       Role
	Note       string
	CreatedBy  string
	CreatedAt  time.Time
}

// AddAllowlistInput configures a new admin-managed allowlist entry.
type AddAllowlistInput struct {
	ProviderID string
	Subject    string
	Issuer     string
	Role       Role
	Note       string
	CreatedBy  string
}

// AuthFlow holds short-lived OAuth/OIDC authorization state for a single callback.
type AuthFlow struct {
	State          string
	ProviderID     string
	CodeVerifier   string
	Nonce          string
	Intent         FlowIntent
	TargetUserID   string
	RedirectURI    string
	RedirectTarget string
	CreatedAt      time.Time
	ExpiresAt      time.Time

	secretHash []byte
}

// Format redacts secret PKCE, nonce, and state material when formatted with fmt.
func (a AuthFlow) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "AuthFlow{ProviderID:%s Intent:%s State:%s}", a.ProviderID, a.Intent, redactedSecret)
}

// LogValue redacts secret PKCE, nonce, and state material when logged with log/slog.
func (a AuthFlow) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("provider_id", a.ProviderID),
		slog.String("intent", string(a.Intent)),
		slog.String("target_user_id", a.TargetUserID),
		slog.Time("expires_at", a.ExpiresAt),
		slog.String("state", redactedSecret),
	)
}

// CreateAuthFlowInput configures low-level persistence of a single-use OAuth/OIDC flow state.
type CreateAuthFlowInput struct {
	ProviderID     string
	Intent         FlowIntent
	TargetUserID   string
	BootstrapCode  string
	InviteToken    string
	RedirectURI    string
	RedirectTarget string
	TTL            time.Duration
}

// StartAuthInput starts an external OAuth/OIDC authorization flow through a registered Provider.
type StartAuthInput struct {
	ProviderID     string
	Intent         FlowIntent
	TargetUserID   string
	BootstrapCode  string
	InviteToken    string
	RedirectURI    string
	RedirectTarget string
	TTL            time.Duration
}

// StartAuthResult returns the authorization URL and flow state for an external login redirect.
type StartAuthResult struct {
	AuthURL   string
	State     string
	ExpiresAt time.Time
}

// Format redacts state and authorization URL parameters when formatted with fmt.
func (r StartAuthResult) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "StartAuthResult{State:%s ExpiresAt:%s}", redactedSecret, r.ExpiresAt.Format(time.RFC3339))
}

// LogValue redacts state and authorization URL parameters when logged with log/slog.
func (r StartAuthResult) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("state", redactedSecret),
		slog.Time("expires_at", r.ExpiresAt),
	)
}

// CompleteAuthInput finishes a previously started OAuth/OIDC authorization flow.
type CompleteAuthInput struct {
	State         string
	Code          string
	BootstrapCode string
	InviteToken   string
}

// AuthResult reports the outcome of a bootstrap, invite redemption, or login operation.
type AuthResult struct {
	User     User
	Identity LinkedIdentity
	Session  IssuedSession
	Created  bool
}

// CompleteAuthResult reports the outcome of completing an external authorization flow.
type CompleteAuthResult struct {
	Intent         FlowIntent
	User           User
	Identity       LinkedIdentity
	Session        *IssuedSession
	Created        bool
	RedirectTarget string
}

// LocalBootstrapInput configures first-admin creation with local username and
// password credentials. BootstrapCode is required only when configured on the store.
type LocalBootstrapInput struct {
	Username      string
	Password      string
	DisplayName   string
	Email         string
	BootstrapCode string
}

// Format redacts password and bootstrap code secrets when formatted with fmt.
func (in LocalBootstrapInput) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(
		f,
		"LocalBootstrapInput{Username:%s Password:%s BootstrapCode:%s}",
		in.Username, redactedSecret, redactedSecret,
	)
}

// LogValue redacts password and bootstrap code secrets when logged with log/slog.
func (in LocalBootstrapInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("username", in.Username),
		slog.String("password", redactedSecret),
		slog.String("bootstrap_code", redactedSecret),
	)
}

// LocalLoginInput authenticates an existing user with local username and password.
type LocalLoginInput struct {
	Username string
	Password string
}

// Format redacts the password secret when formatted with fmt.
func (in LocalLoginInput) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "LocalLoginInput{Username:%s Password:%s}", in.Username, redactedSecret)
}

// LogValue redacts the password secret when logged with log/slog.
func (in LocalLoginInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("username", in.Username),
		slog.String("password", redactedSecret),
	)
}

// LocalRegisterInviteInput creates a new user account with local username and
// password credentials by redeeming a single-use invite token.
type LocalRegisterInviteInput struct {
	InviteToken string
	Username    string
	Password    string
	DisplayName string
	Email       string
}

// Format redacts password and invite token secrets when formatted with fmt.
func (in LocalRegisterInviteInput) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(
		f,
		"LocalRegisterInviteInput{Username:%s Password:%s InviteToken:%s}",
		in.Username, redactedSecret, redactedSecret,
	)
}

// LogValue redacts password and invite token secrets when logged with log/slog.
func (in LocalRegisterInviteInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("username", in.Username),
		slog.String("password", redactedSecret),
		slog.String("invite_token", redactedSecret),
	)
}
