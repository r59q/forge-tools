// Package oidc implements a standard OpenID Connect Authorization Code + PKCE
// login provider conforming to users.Provider.
package oidc

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/internal/oauthhttp"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

const (
	// ProviderKind is the ProviderInfo.Kind value reported by OIDC providers.
	ProviderKind = "oidc"
	// DefaultClockSkew is the default leeway applied to exp, nbf, and iat claims.
	DefaultClockSkew = time.Minute
	// DefaultDiscoveryTTL is the default cache lifetime for OIDC discovery metadata.
	DefaultDiscoveryTTL = time.Hour
	// DefaultJWKSTTL is the default cache lifetime for fetched JWKS keys.
	DefaultJWKSTTL = 15 * time.Minute
	// DefaultJWKSMinRefreshInterval bounds forced JWKS refreshes triggered by unknown kid values.
	DefaultJWKSMinRefreshInterval = 10 * time.Second
	// DefaultHTTPTimeout is the default timeout for outbound OIDC HTTP requests.
	DefaultHTTPTimeout = oauthhttp.DefaultTimeout
	// DefaultMaxResponseBytes is the default cap on outbound OIDC HTTP response bodies.
	DefaultMaxResponseBytes = oauthhttp.DefaultMaxResponseBytes

	redactedSecret = "[REDACTED]"
)

var (
	// ErrInvalidConfig means an OIDC provider Config field is missing or invalid.
	ErrInvalidConfig = errors.New("oidc: invalid configuration")
	// ErrDiscovery means OIDC discovery metadata could not be fetched or validated.
	ErrDiscovery = errors.New("oidc: discovery failed")
	// ErrTokenExchange means exchanging the authorization code at the token endpoint failed.
	ErrTokenExchange = errors.New("oidc: token exchange failed")
	// ErrJWKS means fetching or parsing the provider's JWKS failed.
	ErrJWKS = errors.New("oidc: jwks failed")
	// ErrInvalidToken means the returned ID token failed cryptographic or claim verification.
	ErrInvalidToken = errors.New("oidc: invalid id token")
)

// ClientAuthMethod selects how client credentials are sent to the OIDC token endpoint.
type ClientAuthMethod string

const (
	// ClientAuthAuto uses client_secret_basic unless discovery advertises only client_secret_post.
	ClientAuthAuto ClientAuthMethod = ""
	// ClientAuthBasic authenticates at the token endpoint using HTTP Basic authentication.
	ClientAuthBasic ClientAuthMethod = "client_secret_basic"
	// ClientAuthPost authenticates at the token endpoint using form body parameters.
	ClientAuthPost ClientAuthMethod = "client_secret_post"
)

// DefaultScopes returns the default OIDC authorization scopes ("openid", "profile", "email").
func DefaultScopes() []string {
	return []string{"openid", "profile", "email"}
}

// DefaultAllowedAlgorithms returns the supported asymmetric JWS signing algorithms.
func DefaultAllowedAlgorithms() []string {
	return []string{
		"RS256", "RS384", "RS512",
		"PS256", "PS384", "PS512",
		"ES256", "ES384", "ES512",
		"EdDSA",
	}
}

func isSupportedAsymmetricAlg(alg string) bool {
	return slices.Contains(DefaultAllowedAlgorithms(), alg)
}

// Config configures a standard OpenID Connect Authorization Code + PKCE provider.
type Config struct {
	// ID is the stable provider identifier used to key external identities.
	// Must satisfy users.ValidProviderID. Required.
	ID string
	// DisplayName is the human-readable label shown to users. Defaults to ID.
	DisplayName string
	// Issuer is the expected OIDC issuer URL (for example "https://idp.example.com").
	// Discovery fetches "<Issuer>/.well-known/openid-configuration". Required.
	Issuer string
	// ClientID is the registered OAuth2/OIDC client identifier. Required.
	ClientID string
	// ClientSecret is the registered OAuth2/OIDC client secret. Optional for
	// public PKCE-only clients; required when ClientAuthMethod is ClientAuthBasic.
	ClientSecret string
	// ClientAuthMethod selects client_secret_basic, client_secret_post, or automatic selection.
	ClientAuthMethod ClientAuthMethod
	// Scopes lists OIDC scopes requested at authorization time.
	// Defaults to DefaultScopes ("openid", "profile", "email"). Must include "openid".
	Scopes []string
	// AllowedAlgorithms restricts accepted ID token JWS signing algorithms to a subset
	// of DefaultAllowedAlgorithms. Symmetric algorithms and "none" are always rejected.
	AllowedAlgorithms []string
	// ClockSkew sets the tolerance applied when validating exp, nbf, and iat claims.
	// Zero uses DefaultClockSkew. Negative values are rejected.
	ClockSkew time.Duration
	// MaxTokenAge optionally limits how old an ID token's iat claim may be.
	// Zero disables an extra max-age check beyond exp. Negative values are rejected.
	MaxTokenAge time.Duration
	// DiscoveryTTL controls how long discovery metadata is cached.
	// Zero uses DefaultDiscoveryTTL. Negative values are rejected.
	DiscoveryTTL time.Duration
	// JWKSTTL controls how long fetched JWKS keys are cached.
	// Zero uses DefaultJWKSTTL. Negative values are rejected.
	JWKSTTL time.Duration
	// JWKSMinRefreshInterval bounds forced JWKS refreshes triggered by unknown kid values.
	// Zero uses DefaultJWKSMinRefreshInterval. Negative values are rejected.
	JWKSMinRefreshInterval time.Duration
	// HTTPTimeout sets the outbound HTTP request timeout when HTTPClient has no timeout.
	// Zero uses DefaultHTTPTimeout. Negative values are rejected.
	HTTPTimeout time.Duration
	// MaxResponseBytes caps response bodies read from discovery, JWKS, and token endpoints.
	// Zero uses DefaultMaxResponseBytes. Negative values are rejected.
	MaxResponseBytes int64
	// HTTPClient optionally supplies an HTTP client whose Transport is reused with
	// safe timeout and redirect-blocking defaults.
	HTTPClient *http.Client
	// AllowInsecureLoopbackHTTP permits plain http:// URLs strictly for loopback hosts
	// (localhost, 127.0.0.0/8, ::1) for local testing against fake providers.
	AllowInsecureLoopbackHTTP bool
	// Now returns the current UTC time. Defaults to time.Now().UTC().
	Now func() time.Time
}

// Format redacts ClientSecret when Config is formatted with fmt.
func (c Config) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(
		f,
		"oidc.Config{ID:%s Issuer:%s ClientID:%s ClientSecret:%s}",
		c.ID, c.Issuer, c.ClientID, redactedSecret,
	)
}

// LogValue redacts ClientSecret when Config is logged with log/slog.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("issuer", c.Issuer),
		slog.String("client_id", c.ClientID),
		slog.String("client_secret", redactedSecret),
	)
}

// DiscoveryDocument holds the validated endpoints resolved from an OIDC
// provider's /.well-known/openid-configuration document.
type DiscoveryDocument struct {
	Issuer                   string   `json:"issuer"`
	AuthorizationEndpoint    string   `json:"authorization_endpoint"`
	TokenEndpoint            string   `json:"token_endpoint"`
	JWKSURI                  string   `json:"jwks_uri"`
	TokenEndpointAuthMethods []string `json:"token_endpoint_auth_methods_supported"`
}

type normalizedConfig struct {
	info                   users.ProviderInfo
	issuer                 string
	discoveryURL           string
	clientID               string
	clientSecret           string
	clientAuthMethod       ClientAuthMethod
	scopes                 []string
	allowedAlgs            map[string]struct{}
	clockSkew              time.Duration
	maxTokenAge            time.Duration
	discoveryTTL           time.Duration
	jwksTTL                time.Duration
	jwksMinRefreshInterval time.Duration
	httpTimeout            time.Duration
	maxResponseBytes       int64
	allowInsecureLoopback  bool
	nowFn                  func() time.Time
}

func normalizeConfig(cfg Config) (normalizedConfig, error) {
	if !users.ValidProviderID(cfg.ID) {
		return normalizedConfig{}, fmt.Errorf("%w: invalid provider ID", ErrInvalidConfig)
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		displayName = cfg.ID
	}

	issuerURL, err := validateIssuerURL(cfg.Issuer, cfg.AllowInsecureLoopbackHTTP)
	if err != nil {
		return normalizedConfig{}, err
	}
	if err := validateClientCredentials(cfg.ClientID, cfg.ClientSecret, cfg.ClientAuthMethod); err != nil {
		return normalizedConfig{}, err
	}
	scopes, err := normalizeScopes(cfg.Scopes)
	if err != nil {
		return normalizedConfig{}, err
	}
	allowedAlgs, err := normalizeAllowedAlgs(cfg.AllowedAlgorithms)
	if err != nil {
		return normalizedConfig{}, err
	}
	durations, err := resolveDurations(cfg)
	if err != nil {
		return normalizedConfig{}, err
	}
	if cfg.MaxResponseBytes < 0 {
		return normalizedConfig{}, fmt.Errorf("%w: max response bytes must not be negative", ErrInvalidConfig)
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return normalizedConfig{
		info: users.ProviderInfo{
			ID:          cfg.ID,
			DisplayName: displayName,
			Kind:        ProviderKind,
		},
		issuer:                 cfg.Issuer,
		discoveryURL:           strings.TrimRight(issuerURL.String(), "/") + "/.well-known/openid-configuration",
		clientID:               cfg.ClientID,
		clientSecret:           cfg.ClientSecret,
		clientAuthMethod:       cfg.ClientAuthMethod,
		scopes:                 scopes,
		allowedAlgs:            allowedAlgs,
		clockSkew:              durations.clockSkew,
		maxTokenAge:            durations.maxTokenAge,
		discoveryTTL:           durations.discoveryTTL,
		jwksTTL:                durations.jwksTTL,
		jwksMinRefreshInterval: durations.jwksMinRefreshInterval,
		httpTimeout:            durations.httpTimeout,
		maxResponseBytes:       maxBytes,
		allowInsecureLoopback:  cfg.AllowInsecureLoopbackHTTP,
		nowFn:                  nowFn,
	}, nil
}

type configDurations struct {
	clockSkew              time.Duration
	maxTokenAge            time.Duration
	discoveryTTL           time.Duration
	jwksTTL                time.Duration
	jwksMinRefreshInterval time.Duration
	httpTimeout            time.Duration
}

func resolveDurations(cfg Config) (configDurations, error) {
	if cfg.ClockSkew < 0 || cfg.MaxTokenAge < 0 || cfg.DiscoveryTTL < 0 ||
		cfg.JWKSTTL < 0 || cfg.JWKSMinRefreshInterval < 0 || cfg.HTTPTimeout < 0 {
		return configDurations{}, fmt.Errorf("%w: durations must not be negative", ErrInvalidConfig)
	}
	return configDurations{
		clockSkew:              defaultDuration(cfg.ClockSkew, DefaultClockSkew),
		maxTokenAge:            cfg.MaxTokenAge,
		discoveryTTL:           defaultDuration(cfg.DiscoveryTTL, DefaultDiscoveryTTL),
		jwksTTL:                defaultDuration(cfg.JWKSTTL, DefaultJWKSTTL),
		jwksMinRefreshInterval: defaultDuration(cfg.JWKSMinRefreshInterval, DefaultJWKSMinRefreshInterval),
		httpTimeout:            defaultDuration(cfg.HTTPTimeout, DefaultHTTPTimeout),
	}, nil
}

func defaultDuration(v, fallback time.Duration) time.Duration {
	if v == 0 {
		return fallback
	}
	return v
}

func validateIssuerURL(issuer string, allowLoopback bool) (*url.URL, error) {
	u, err := oauthhttp.ValidateEndpointURL(issuer, allowLoopback)
	if err != nil {
		return nil, fmt.Errorf("%w: issuer: %w", ErrInvalidConfig, err)
	}
	if u.RawQuery != "" {
		return nil, fmt.Errorf("%w: issuer must not contain query parameters", ErrInvalidConfig)
	}
	return u, nil
}

func validateClientCredentials(clientID, clientSecret string, method ClientAuthMethod) error {
	if clientID == "" || strings.TrimSpace(clientID) != clientID {
		return fmt.Errorf("%w: client ID is required without surrounding whitespace", ErrInvalidConfig)
	}
	if clientSecret != "" && strings.TrimSpace(clientSecret) != clientSecret {
		return fmt.Errorf("%w: client secret must not have surrounding whitespace", ErrInvalidConfig)
	}
	switch method {
	case ClientAuthAuto, ClientAuthPost:
		return nil
	case ClientAuthBasic:
		if clientSecret == "" {
			return fmt.Errorf("%w: client_secret_basic requires a non-empty client secret", ErrInvalidConfig)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported client auth method %q", ErrInvalidConfig, method)
	}
}

func normalizeScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return DefaultScopes(), nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	hasOpenID := false
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
			return nil, fmt.Errorf("%w: invalid scope %q", ErrInvalidConfig, s)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
		if trimmed == "openid" {
			hasOpenID = true
		}
	}
	if !hasOpenID {
		return nil, fmt.Errorf("%w: scopes must include \"openid\"", ErrInvalidConfig)
	}
	return out, nil
}

func normalizeAllowedAlgs(raw []string) (map[string]struct{}, error) {
	algs := raw
	if len(algs) == 0 {
		algs = DefaultAllowedAlgorithms()
	}
	out := make(map[string]struct{}, len(algs))
	for _, alg := range algs {
		if !isSupportedAsymmetricAlg(alg) {
			return nil, fmt.Errorf("%w: unsupported or disallowed algorithm %q", ErrInvalidConfig, alg)
		}
		out[alg] = struct{}{}
	}
	return out, nil
}
