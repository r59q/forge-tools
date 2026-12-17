// Package github implements a GitHub OAuth2 login provider conforming to
// users.Provider. It requests only minimal identity scope ("read:user") and
// maps external accounts strictly by GitHub's immutable numeric user ID.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/internal/oauthhttp"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

const (
	// ProviderKind is the ProviderInfo.Kind value reported by GitHub providers.
	ProviderKind = "github"
	// DefaultProviderID is the default ProviderInfo.ID when Config.ID is empty.
	DefaultProviderID = "github"
	// DefaultDisplayName is the default ProviderInfo.DisplayName for GitHub.
	DefaultDisplayName = "GitHub"
	// DefaultAuthorizeURL is GitHub's OAuth2 authorization endpoint.
	DefaultAuthorizeURL = "https://github.com/login/oauth/authorize"
	// DefaultTokenURL is GitHub's OAuth2 token exchange endpoint.
	DefaultTokenURL = "https://github.com/login/oauth/access_token" //nolint:gosec // Public OAuth2 endpoint URL, not a secret.
	// DefaultAPIBaseURL is GitHub's REST API base URL.
	DefaultAPIBaseURL = "https://api.github.com"
	// DefaultScope is the minimal identity scope requested by this provider.
	DefaultScope = "read:user"
	// DefaultHTTPTimeout is the default timeout for outbound GitHub HTTP requests.
	DefaultHTTPTimeout = oauthhttp.DefaultTimeout
	// DefaultMaxResponseBytes is the default cap on outbound GitHub HTTP response bodies.
	DefaultMaxResponseBytes = oauthhttp.DefaultMaxResponseBytes

	redactedSecret   = "[REDACTED]"
	userAgentHeader  = "forge-users"
	githubAPIVersion = "2022-11-28"
)

var (
	// ErrInvalidConfig means a GitHub provider Config field is missing or invalid.
	ErrInvalidConfig = errors.New("github: invalid configuration")
	// ErrTokenExchange means exchanging the authorization code at GitHub's token endpoint failed.
	ErrTokenExchange = errors.New("github: token exchange failed")
	// ErrUserLookup means fetching or validating the user profile from GitHub's /user API failed.
	ErrUserLookup = errors.New("github: user lookup failed")
)

// Config configures a GitHub OAuth2 login provider.
type Config struct {
	// ID is the stable provider identifier used to key external identities.
	// Defaults to DefaultProviderID ("github"). Must satisfy users.ValidProviderID.
	ID string
	// DisplayName is the human-readable label shown to users.
	// Defaults to DefaultDisplayName ("GitHub") for the default ID, or ID otherwise.
	DisplayName string
	// ClientID is the GitHub OAuth App client ID. Required.
	ClientID string
	// ClientSecret is the GitHub OAuth App client secret. Required.
	ClientSecret string
	// AuthorizeURL overrides GitHub's OAuth2 authorization endpoint (for GitHub
	// Enterprise or local httptest servers). Defaults to DefaultAuthorizeURL.
	AuthorizeURL string
	// TokenURL overrides GitHub's OAuth2 token exchange endpoint.
	// Defaults to DefaultTokenURL.
	TokenURL string
	// APIBaseURL overrides GitHub's REST API base URL used for GET /user.
	// Defaults to DefaultAPIBaseURL.
	APIBaseURL string
	// HTTPTimeout sets the outbound HTTP request timeout when HTTPClient has no timeout.
	// Zero uses DefaultHTTPTimeout. Negative values are rejected.
	HTTPTimeout time.Duration
	// MaxResponseBytes caps response bodies read from token and API endpoints.
	// Zero uses DefaultMaxResponseBytes. Negative values are rejected.
	MaxResponseBytes int64
	// HTTPClient optionally supplies an HTTP client whose Transport is reused with
	// safe timeout and redirect-blocking defaults.
	HTTPClient *http.Client
	// AllowInsecureLoopbackHTTP permits plain http:// URLs strictly for loopback hosts
	// (localhost, 127.0.0.0/8, ::1) for local testing against fake servers.
	AllowInsecureLoopbackHTTP bool
}

// Format redacts ClientSecret when Config is formatted with fmt.
func (c Config) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(
		f,
		"github.Config{ID:%s ClientID:%s ClientSecret:%s}",
		c.ID, c.ClientID, redactedSecret,
	)
}

// LogValue redacts ClientSecret when Config is logged with log/slog.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("client_id", c.ClientID),
		slog.String("client_secret", redactedSecret),
	)
}

// Provider implements users.Provider for GitHub OAuth2 login.
type Provider struct {
	info             users.ProviderInfo
	clientID         string
	clientSecret     string
	authorizeURL     *url.URL
	tokenURL         string
	userURL          string
	issuer           string
	maxResponseBytes int64
	client           *http.Client
}

// New validates cfg and constructs a GitHub OAuth2 login provider.
func New(cfg Config) (*Provider, error) {
	id := cfg.ID
	if id == "" {
		id = DefaultProviderID
	}
	if !users.ValidProviderID(id) {
		return nil, fmt.Errorf("%w: invalid provider ID", ErrInvalidConfig)
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		if id == DefaultProviderID {
			displayName = DefaultDisplayName
		} else {
			displayName = id
		}
	}

	if err := validateClientConfig(cfg); err != nil {
		return nil, err
	}
	endpoints, err := validateEndpoints(cfg)
	if err != nil {
		return nil, err
	}

	timeout := cfg.HTTPTimeout
	if timeout == 0 {
		timeout = DefaultHTTPTimeout
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxResponseBytes
	}

	return &Provider{
		info: users.ProviderInfo{
			ID:          id,
			DisplayName: displayName,
			Kind:        ProviderKind,
		},
		clientID:         cfg.ClientID,
		clientSecret:     cfg.ClientSecret,
		authorizeURL:     endpoints.authorizeURL,
		tokenURL:         endpoints.tokenURL,
		userURL:          endpoints.userURL,
		issuer:           endpoints.issuer,
		maxResponseBytes: maxBytes,
		client:           oauthhttp.NewClient(cfg.HTTPClient, timeout),
	}, nil
}

// Format redacts client credentials when Provider is formatted with fmt.
func (p *Provider) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "github.Provider{ID:%s Issuer:%s ClientID:%s}", p.info.ID, p.issuer, p.clientID)
}

// LogValue redacts client credentials when Provider is logged with log/slog.
func (p *Provider) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", p.info.ID),
		slog.String("issuer", p.issuer),
		slog.String("client_id", p.clientID),
	)
}

// Info returns stable metadata identifying this GitHub provider.
func (p *Provider) Info() users.ProviderInfo {
	return p.info
}

// AuthURL builds GitHub's OAuth2 authorization URL with state and the minimal
// "read:user" identity scope (never repository scopes).
func (p *Provider) AuthURL(ctx context.Context, req users.AuthRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if req.State == "" {
		return "", fmt.Errorf("%w: state is required", ErrInvalidConfig)
	}
	if req.RedirectURI != "" {
		if _, err := oauthhttp.ValidateRedirectURI(req.RedirectURI); err != nil {
			return "", fmt.Errorf("%w: redirect_uri: %w", ErrInvalidConfig, err)
		}
	}

	u := *p.authorizeURL
	q := u.Query()
	q.Set("client_id", p.clientID)
	q.Set("state", req.State)
	q.Set("scope", DefaultScope)
	if req.RedirectURI != "" {
		q.Set("redirect_uri", req.RedirectURI)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange exchanges the GitHub OAuth2 callback code for an access token, queries
// GitHub's /user endpoint, and returns an immutable ExternalIdentity keyed strictly
// on GitHub's positive numeric user ID.
func (p *Provider) Exchange(ctx context.Context, req users.ExchangeRequest) (users.ExternalIdentity, error) {
	if req.Code == "" {
		return users.ExternalIdentity{}, fmt.Errorf("%w: authorization code is required", ErrTokenExchange)
	}
	if req.RedirectURI != "" {
		if _, err := oauthhttp.ValidateRedirectURI(req.RedirectURI); err != nil {
			return users.ExternalIdentity{}, fmt.Errorf("%w: redirect_uri: %w", ErrTokenExchange, err)
		}
	}

	accessToken, err := p.exchangeCode(ctx, req)
	if err != nil {
		return users.ExternalIdentity{}, err
	}
	return p.fetchUserIdentity(ctx, accessToken)
}

func (p *Provider) exchangeCode(ctx context.Context, req users.ExchangeRequest) (string, error) {
	form := url.Values{}
	form.Set("client_id", p.clientID)
	form.Set("client_secret", p.clientSecret)
	form.Set("code", req.Code)
	if req.RedirectURI != "" {
		form.Set("redirect_uri", req.RedirectURI)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrTokenExchange, err)
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("User-Agent", userAgentHeader)

	status, body, err := oauthhttp.Do(ctx, p.client, httpReq, p.maxResponseBytes)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTokenExchange, err)
	}
	if status != http.StatusOK {
		if code := oauthhttp.ExtractOAuthErrorCode(body); code != "" {
			return "", fmt.Errorf("%w: provider error %q (status %d)", ErrTokenExchange, code, status)
		}
		return "", fmt.Errorf("%w: unexpected status %d", ErrTokenExchange, status)
	}

	var resp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("%w: decode response: %w", ErrTokenExchange, err)
	}
	if resp.Error != "" {
		code := oauthhttp.SanitizeErrorCode(resp.Error)
		if code == "" {
			code = "unknown_error"
		}
		return "", fmt.Errorf("%w: provider error %q", ErrTokenExchange, code)
	}
	if resp.TokenType != "" && !strings.EqualFold(resp.TokenType, "bearer") {
		return "", fmt.Errorf("%w: unsupported token_type", ErrTokenExchange)
	}
	token := strings.TrimSpace(resp.AccessToken)
	if token == "" {
		return "", fmt.Errorf("%w: response missing access_token", ErrTokenExchange)
	}
	return token, nil
}

func (p *Provider) fetchUserIdentity(ctx context.Context, accessToken string) (users.ExternalIdentity, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.userURL, nil)
	if err != nil {
		return users.ExternalIdentity{}, fmt.Errorf("%w: build request: %w", ErrUserLookup, err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+accessToken)
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
	httpReq.Header.Set("User-Agent", userAgentHeader)

	status, body, err := oauthhttp.Do(ctx, p.client, httpReq, p.maxResponseBytes)
	if err != nil {
		return users.ExternalIdentity{}, fmt.Errorf("%w: %w", ErrUserLookup, err)
	}
	if status != http.StatusOK {
		return users.ExternalIdentity{}, fmt.Errorf("%w: unexpected status %d", ErrUserLookup, status)
	}

	return parseGitHubUser(p.info.ID, p.issuer, body)
}

func parseGitHubUser(providerID, issuer string, body []byte) (users.ExternalIdentity, error) {
	var raw struct {
		ID    json.RawMessage `json:"id"`
		Login string          `json:"login"`
		Name  string          `json:"name"`
		Email string          `json:"email"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return users.ExternalIdentity{}, fmt.Errorf("%w: decode user response: %w", ErrUserLookup, err)
	}

	idToken := bytes.TrimSpace(raw.ID)
	if len(idToken) == 0 || idToken[0] < '1' || idToken[0] > '9' {
		return users.ExternalIdentity{}, fmt.Errorf("%w: missing or non-positive numeric user id", ErrUserLookup)
	}
	// strconv.ParseInt on raw JSON bytes rejects strings, floats, scientific notation, and overflow.
	numericID, err := strconv.ParseInt(string(idToken), 10, 64)
	if err != nil || numericID <= 0 {
		return users.ExternalIdentity{}, fmt.Errorf("%w: invalid numeric user id", ErrUserLookup)
	}

	login := strings.TrimSpace(raw.Login)
	displayName := strings.TrimSpace(raw.Name)
	if displayName == "" {
		displayName = login
	}

	return users.ExternalIdentity{
		ProviderID:  providerID,
		Subject:     strconv.FormatInt(numericID, 10),
		Issuer:      issuer,
		DisplayName: displayName,
		Login:       login,
		Email:       strings.TrimSpace(raw.Email),
	}, nil
}

type validatedEndpoints struct {
	authorizeURL *url.URL
	tokenURL     string
	userURL      string
	issuer       string
}

func validateClientConfig(cfg Config) error {
	if cfg.ClientID == "" || strings.TrimSpace(cfg.ClientID) != cfg.ClientID {
		return fmt.Errorf("%w: client ID is required without surrounding whitespace", ErrInvalidConfig)
	}
	if cfg.ClientSecret == "" || strings.TrimSpace(cfg.ClientSecret) != cfg.ClientSecret {
		return fmt.Errorf("%w: client secret is required without surrounding whitespace", ErrInvalidConfig)
	}
	if cfg.HTTPTimeout < 0 {
		return fmt.Errorf("%w: HTTP timeout must not be negative", ErrInvalidConfig)
	}
	if cfg.MaxResponseBytes < 0 {
		return fmt.Errorf("%w: max response bytes must not be negative", ErrInvalidConfig)
	}
	return nil
}

func validateEndpoints(cfg Config) (validatedEndpoints, error) {
	rawAuth := cfg.AuthorizeURL
	if rawAuth == "" {
		rawAuth = DefaultAuthorizeURL
	}
	rawToken := cfg.TokenURL
	if rawToken == "" {
		rawToken = DefaultTokenURL
	}
	rawAPI := cfg.APIBaseURL
	if rawAPI == "" {
		rawAPI = DefaultAPIBaseURL
	}

	authURL, err := oauthhttp.ValidateEndpointURL(rawAuth, cfg.AllowInsecureLoopbackHTTP)
	if err != nil {
		return validatedEndpoints{}, fmt.Errorf("%w: authorize_url: %w", ErrInvalidConfig, err)
	}
	tokenURL, err := oauthhttp.ValidateEndpointURL(rawToken, cfg.AllowInsecureLoopbackHTTP)
	if err != nil {
		return validatedEndpoints{}, fmt.Errorf("%w: token_url: %w", ErrInvalidConfig, err)
	}
	apiURL, err := oauthhttp.ValidateEndpointURL(rawAPI, cfg.AllowInsecureLoopbackHTTP)
	if err != nil {
		return validatedEndpoints{}, fmt.Errorf("%w: api_base_url: %w", ErrInvalidConfig, err)
	}
	if apiURL.RawQuery != "" {
		return validatedEndpoints{}, fmt.Errorf("%w: api_base_url must not contain query parameters", ErrInvalidConfig)
	}

	return validatedEndpoints{
		authorizeURL: authURL,
		tokenURL:     tokenURL.String(),
		userURL:      strings.TrimRight(apiURL.String(), "/") + "/user",
		issuer:       oauthhttp.Origin(authURL),
	}, nil
}
