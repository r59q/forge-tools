// Package authhttp implements hardened browser HTTP authentication routes,
// OAuth/OIDC login/callback handlers, session cookies, CSRF/cross-origin
// protection, self-service identity management, and admin endpoints.
package authhttp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

const (
	// DefaultCookieName is the default browser session cookie name.
	DefaultCookieName = "forge_users_session"

	maxCookieNameLen = 64
	flowCookiePath   = "/auth/callback"
)

// CookieSecureMode controls the Secure attribute on session and flow cookies.
type CookieSecureMode string

const (
	// CookieSecureAuto enables Secure by default and disables it only when
	// PublicURL is an explicit http:// loopback address for local dev/testing.
	CookieSecureAuto CookieSecureMode = "auto"
	// CookieSecureTrue always sets the Secure cookie attribute.
	CookieSecureTrue CookieSecureMode = "true"
	// CookieSecureFalse explicitly disables the Secure cookie attribute.
	CookieSecureFalse CookieSecureMode = "false"
)

// ErrInvalid means New received an invalid configuration.
var ErrInvalid = errors.New("authhttp: invalid configuration")

// Config configures the browser authentication HTTP handler.
type Config struct {
	Store        *users.Store
	PublicURL    string
	CookieName   string
	CookieSecure CookieSecureMode
	Now          func() time.Time
}

// Handler serves /auth/... browser authentication, self-service, and admin routes.
type Handler struct {
	store          *users.Store
	publicURL      string
	cookieName     string
	flowCookieName string
	cookieSecure   bool
	nowFn          func() time.Time
	handler        http.Handler
}

// New validates cfg and constructs a hardened browser auth HTTP handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, ErrInvalid
	}

	cookieName := cfg.CookieName
	if cookieName == "" {
		cookieName = DefaultCookieName
	}
	if !validCookieName(cookieName) {
		return nil, ErrInvalid
	}

	publicURL, publicOrigin, parsedPublic, err := parsePublicURL(cfg.PublicURL)
	if err != nil {
		return nil, err
	}

	cookieSecure, err := resolveCookieSecure(cfg.CookieSecure, parsedPublic)
	if err != nil {
		return nil, err
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	h := &Handler{
		store:          cfg.Store,
		publicURL:      publicURL,
		cookieName:     cookieName,
		flowCookieName: cookieName + "_flow",
		cookieSecure:   cookieSecure,
		nowFn:          nowFn,
	}

	mux := http.NewServeMux()
	h.registerRoutes(mux)

	cop := http.NewCrossOriginProtection()
	if publicOrigin != "" {
		if err := cop.AddTrustedOrigin(publicOrigin); err != nil {
			return nil, ErrInvalid
		}
	}

	h.handler = servicekit.Secure(cop.Handler(mux))
	return h, nil
}

// ServeHTTP dispatches browser auth requests through security and CSRF middleware.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.handler.ServeHTTP(w, r)
}

// CookieName returns the configured session cookie name.
func (h *Handler) CookieName() string {
	return h.cookieName
}

// FlowCookieName returns the short-lived OAuth flow-binding cookie name.
func (h *Handler) FlowCookieName() string {
	return h.flowCookieName
}

// CookieSecure reports whether cookies are emitted with the Secure attribute.
func (h *Handler) CookieSecure() bool {
	return h.cookieSecure
}

func (h *Handler) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/status", h.handleStatus)
	mux.HandleFunc("POST /auth/local/bootstrap", h.handleLocalBootstrap)
	mux.HandleFunc("POST /auth/local/login", h.handleLocalLogin)
	mux.HandleFunc("POST /auth/local/register", h.handleLocalRegister)
	mux.HandleFunc("POST /auth/login/{provider}", h.handleLoginStart)
	mux.HandleFunc("GET /auth/callback/{provider}", h.handleCallback)
	mux.HandleFunc("POST /auth/logout", h.handleLogout)

	mux.HandleFunc("GET /auth/me/identities", h.withSession(h.handleListMyIdentities))
	mux.HandleFunc("POST /auth/me/identities/unlink", h.withSession(h.handleUnlinkMyIdentity))

	mux.HandleFunc("GET /auth/admin/users", h.withAdmin(h.handleAdminListUsers))
	mux.HandleFunc("GET /auth/admin/users/{userId}", h.withAdmin(h.handleAdminGetUser))
	mux.HandleFunc("PATCH /auth/admin/users/{userId}/role", h.withAdmin(h.handleAdminUpdateRole))
	mux.HandleFunc("POST /auth/admin/users/{userId}/disable", h.withAdmin(h.handleAdminDisableUser))
	mux.HandleFunc("POST /auth/admin/users/{userId}/enable", h.withAdmin(h.handleAdminEnableUser))

	mux.HandleFunc("GET /auth/admin/users/{userId}/sessions", h.withAdmin(h.handleAdminListSessions))
	mux.HandleFunc("POST /auth/admin/users/{userId}/sessions/revoke", h.withAdmin(h.handleAdminRevokeUserSessions))
	mux.HandleFunc("DELETE /auth/admin/sessions/{sessionId}", h.withAdmin(h.handleAdminRevokeSession))

	mux.HandleFunc("GET /auth/admin/users/{userId}/identities", h.withAdmin(h.handleAdminListIdentities))
	mux.HandleFunc("POST /auth/admin/users/{userId}/identities/unlink", h.withAdmin(h.handleAdminUnlinkIdentity))

	mux.HandleFunc("GET /auth/admin/invites", h.withAdmin(h.handleAdminListInvites))
	mux.HandleFunc("POST /auth/admin/invites", h.withAdmin(h.handleAdminCreateInvite))
	mux.HandleFunc("DELETE /auth/admin/invites/{inviteId}", h.withAdmin(h.handleAdminRevokeInvite))

	mux.HandleFunc("GET /auth/admin/allowlist", h.withAdmin(h.handleAdminListAllowlist))
	mux.HandleFunc("POST /auth/admin/allowlist", h.withAdmin(h.handleAdminAddAllowlist))
	mux.HandleFunc("DELETE /auth/admin/allowlist/{entryId}", h.withAdmin(h.handleAdminRemoveAllowlist))
}

func (h *Handler) now() time.Time {
	return h.nowFn().UTC()
}

func (h *Handler) writeCookie(w http.ResponseWriter, name, value, path string, expires time.Time, maxAge int) {
	cookie := &http.Cookie{ //nolint:gosec // G124: Secure defaults to true; false requires loopback HTTP or explicit opt-out.
		Name:     name,
		Value:    value,
		Path:     path,
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
	http.SetCookie(w, cookie)
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, issued users.IssuedSession) {
	maxAge := max(1, int(issued.Session.ExpiresAt.Sub(h.now()).Seconds()))
	h.writeCookie(w, h.cookieName, issued.Token, "/", issued.Session.ExpiresAt.UTC(), maxAge)
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter) {
	h.writeCookie(w, h.cookieName, "", "/", time.Unix(0, 0).UTC(), -1)
}

func (h *Handler) setFlowCookie(w http.ResponseWriter, providerID, state string, expiresAt time.Time) {
	maxAge := max(1, int(expiresAt.Sub(h.now()).Seconds()))
	h.writeCookie(w, h.flowCookieName, flowCookieDigest(providerID, state), flowCookiePath, expiresAt.UTC(), maxAge)
}

func (h *Handler) clearFlowCookie(w http.ResponseWriter) {
	h.writeCookie(w, h.flowCookieName, "", flowCookiePath, time.Unix(0, 0).UTC(), -1)
}

func flowCookieDigest(providerID, state string) string {
	sum := sha256.Sum256([]byte(providerID + "\x00" + state))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func parsePublicURL(raw string) (string, string, *url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", nil, ErrInvalid
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", nil, ErrInvalid
	}
	normalized := strings.TrimRight(u.String(), "/")
	origin := u.Scheme + "://" + u.Host
	return normalized, origin, u, nil
}

func resolveCookieSecure(mode CookieSecureMode, publicURL *url.URL) (bool, error) {
	switch mode {
	case "", CookieSecureAuto:
		if publicURL != nil && publicURL.Scheme == "http" && isLoopbackHost(publicURL.Hostname()) {
			return false, nil
		}
		return true, nil
	case CookieSecureTrue:
		return true, nil
	case CookieSecureFalse:
		return false, nil
	default:
		return true, ErrInvalid
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func validCookieName(name string) bool {
	if len(name) == 0 || len(name) > maxCookieNameLen {
		return false
	}
	for i := range len(name) {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '_' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func decodeStrictJSON(body io.Reader, dst any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func writeStoreError(w http.ResponseWriter, err error) {
	status, code := mapStoreError(err)
	writeError(w, status, code)
}

func mapStoreError(err error) (int, string) {
	switch {
	case errors.Is(err, users.ErrInvalid):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, users.ErrInvalidFlow):
		return http.StatusBadRequest, "invalid_flow"
	case errors.Is(err, users.ErrInvalidSession):
		return http.StatusUnauthorized, "unauthenticated"
	case errors.Is(err, users.ErrInvalidCredentials):
		return http.StatusUnauthorized, "invalid_credentials"
	case errors.Is(err, users.ErrInvalidBootstrapCode):
		return http.StatusForbidden, "invalid_bootstrap_code"
	case errors.Is(err, users.ErrBootstrapClosed):
		return http.StatusForbidden, "bootstrap_closed"
	case errors.Is(err, users.ErrBootstrapRequired):
		return http.StatusForbidden, "bootstrap_required"
	case errors.Is(err, users.ErrInvalidInvite):
		return http.StatusForbidden, "invalid_invite"
	case errors.Is(err, users.ErrRegistrationClosed):
		return http.StatusForbidden, "registration_closed"
	case errors.Is(err, users.ErrUserDisabled):
		return http.StatusForbidden, "user_disabled"
	case errors.Is(err, users.ErrNotFound), errors.Is(err, users.ErrUnknownProvider):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, users.ErrLastAdmin):
		return http.StatusConflict, "last_admin"
	case errors.Is(err, users.ErrLastIdentity):
		return http.StatusConflict, "last_identity"
	case errors.Is(err, users.ErrIdentityConflict), errors.Is(err, users.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, users.ErrProvider):
		return http.StatusBadGateway, "provider_error"
	default:
		return http.StatusInternalServerError, "internal_error"
	}
}
