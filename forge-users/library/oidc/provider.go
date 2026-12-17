package oidc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/internal/oauthhttp"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

const (
	pkceMethodS256  = "S256"
	acceptJSON      = "application/json"
	contentTypeForm = "application/x-www-form-urlencoded"
)

type cachedDiscovery struct {
	doc       DiscoveryDocument
	expiresAt time.Time
}

// Provider implements users.Provider for a standard OpenID Connect identity provider.
type Provider struct {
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
	maxResponseBytes       int64
	allowInsecureLoopback  bool
	client                 *http.Client
	nowFn                  func() time.Time

	mu               sync.RWMutex
	discovery        *cachedDiscovery
	jwks             *cachedJWKS
	discoveryFetchMu sync.Mutex
	jwksFetchMu      sync.Mutex
}

// New validates cfg and constructs a standard OIDC login provider.
// Discovery and JWKS requests are performed lazily when AuthURL, Exchange, or
// Discover is called.
func New(cfg Config) (*Provider, error) {
	norm, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Provider{
		info:                   norm.info,
		issuer:                 norm.issuer,
		discoveryURL:           norm.discoveryURL,
		clientID:               norm.clientID,
		clientSecret:           norm.clientSecret,
		clientAuthMethod:       norm.clientAuthMethod,
		scopes:                 norm.scopes,
		allowedAlgs:            norm.allowedAlgs,
		clockSkew:              norm.clockSkew,
		maxTokenAge:            norm.maxTokenAge,
		discoveryTTL:           norm.discoveryTTL,
		jwksTTL:                norm.jwksTTL,
		jwksMinRefreshInterval: norm.jwksMinRefreshInterval,
		maxResponseBytes:       norm.maxResponseBytes,
		allowInsecureLoopback:  norm.allowInsecureLoopback,
		client:                 oauthhttp.NewClient(cfg.HTTPClient, norm.httpTimeout),
		nowFn:                  norm.nowFn,
	}, nil
}

// Format redacts client credentials when Provider is formatted with fmt.
func (p *Provider) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "oidc.Provider{ID:%s Issuer:%s ClientID:%s}", p.info.ID, p.issuer, p.clientID)
}

// LogValue redacts client credentials when Provider is logged with log/slog.
func (p *Provider) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", p.info.ID),
		slog.String("issuer", p.issuer),
		slog.String("client_id", p.clientID),
	)
}

// Info returns stable metadata identifying this OIDC provider.
func (p *Provider) Info() users.ProviderInfo {
	return p.info
}

// Discover returns cached OIDC discovery metadata, fetching and validating
// /.well-known/openid-configuration when uncached or expired.
func (p *Provider) Discover(ctx context.Context) (DiscoveryDocument, error) {
	now := p.now()
	if doc, ok := p.cachedDiscovery(now); ok {
		return doc, nil
	}

	p.discoveryFetchMu.Lock()
	defer p.discoveryFetchMu.Unlock()

	now = p.now()
	if doc, ok := p.cachedDiscovery(now); ok {
		return doc, nil
	}

	doc, err := p.fetchDiscovery(ctx)
	if err != nil {
		return DiscoveryDocument{}, err
	}

	p.mu.Lock()
	p.discovery = &cachedDiscovery{
		doc:       doc,
		expiresAt: p.now().Add(p.discoveryTTL),
	}
	p.mu.Unlock()
	return doc, nil
}

// AuthURL builds the OIDC authorization URL with response_type=code, configured
// scopes, state, nonce, and PKCE S256 parameters.
func (p *Provider) AuthURL(ctx context.Context, req users.AuthRequest) (string, error) {
	if err := validateAuthRequest(req); err != nil {
		return "", err
	}

	doc, err := p.Discover(ctx)
	if err != nil {
		return "", err
	}

	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", fmt.Errorf("%w: parse authorization endpoint: %w", ErrDiscovery, err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.clientID)
	q.Set("redirect_uri", req.RedirectURI)
	q.Set("scope", strings.Join(p.scopes, " "))
	q.Set("state", req.State)
	q.Set("nonce", req.Nonce)
	q.Set("code_challenge", req.CodeChallenge)
	q.Set("code_challenge_method", pkceMethodS256)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange exchanges the callback authorization code using PKCE and client
// credentials, cryptographically verifies the returned ID token against the
// discovered JWKS, and returns an immutable ExternalIdentity keyed on (issuer, sub).
func (p *Provider) Exchange(ctx context.Context, req users.ExchangeRequest) (users.ExternalIdentity, error) {
	if err := validateExchangeRequest(req); err != nil {
		return users.ExternalIdentity{}, err
	}

	doc, err := p.Discover(ctx)
	if err != nil {
		return users.ExternalIdentity{}, err
	}

	idToken, err := p.exchangeToken(ctx, doc, req)
	if err != nil {
		return users.ExternalIdentity{}, err
	}

	claims, err := p.verifyIDToken(ctx, doc.JWKSURI, idToken, req.Nonce)
	if err != nil {
		return users.ExternalIdentity{}, err
	}

	displayName := strings.TrimSpace(claims.Name)
	login := strings.TrimSpace(claims.PreferredUsername)
	if displayName == "" {
		displayName = login
	}

	return users.ExternalIdentity{
		ProviderID:  p.info.ID,
		Subject:     claims.Sub,
		Issuer:      claims.Iss,
		DisplayName: displayName,
		Login:       login,
		Email:       strings.TrimSpace(claims.Email),
	}, nil
}

func (p *Provider) now() time.Time {
	return p.nowFn().UTC()
}

func (p *Provider) cachedDiscovery(now time.Time) (DiscoveryDocument, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.discovery != nil && now.Before(p.discovery.expiresAt) {
		return p.discovery.doc, true
	}
	return DiscoveryDocument{}, false
}

func (p *Provider) fetchDiscovery(ctx context.Context) (DiscoveryDocument, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.discoveryURL, nil)
	if err != nil {
		return DiscoveryDocument{}, fmt.Errorf("%w: build request: %w", ErrDiscovery, err)
	}
	req.Header.Set("Accept", acceptJSON)

	status, body, err := oauthhttp.Do(ctx, p.client, req, p.maxResponseBytes)
	if err != nil {
		return DiscoveryDocument{}, fmt.Errorf("%w: %w", ErrDiscovery, err)
	}
	if status != http.StatusOK {
		return DiscoveryDocument{}, fmt.Errorf("%w: unexpected status %d", ErrDiscovery, status)
	}

	var doc DiscoveryDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return DiscoveryDocument{}, fmt.Errorf("%w: decode metadata: %w", ErrDiscovery, err)
	}
	if err := p.validateDiscovery(doc); err != nil {
		return DiscoveryDocument{}, err
	}
	return doc, nil
}

func (p *Provider) validateDiscovery(doc DiscoveryDocument) error {
	if doc.Issuer != p.issuer {
		return fmt.Errorf("%w: discovered issuer mismatch", ErrDiscovery)
	}
	if _, err := oauthhttp.ValidateEndpointURL(doc.AuthorizationEndpoint, p.allowInsecureLoopback); err != nil {
		return fmt.Errorf("%w: authorization_endpoint: %w", ErrDiscovery, err)
	}
	if _, err := oauthhttp.ValidateEndpointURL(doc.TokenEndpoint, p.allowInsecureLoopback); err != nil {
		return fmt.Errorf("%w: token_endpoint: %w", ErrDiscovery, err)
	}
	if _, err := oauthhttp.ValidateEndpointURL(doc.JWKSURI, p.allowInsecureLoopback); err != nil {
		return fmt.Errorf("%w: jwks_uri: %w", ErrDiscovery, err)
	}
	return nil
}

func (p *Provider) resolveAuthMethod(supported []string) ClientAuthMethod {
	if p.clientAuthMethod != ClientAuthAuto {
		return p.clientAuthMethod
	}
	if p.clientSecret == "" {
		return ClientAuthPost
	}
	if len(supported) == 0 || slices.Contains(supported, string(ClientAuthBasic)) {
		return ClientAuthBasic
	}
	if slices.Contains(supported, string(ClientAuthPost)) {
		return ClientAuthPost
	}
	return ClientAuthBasic
}

func (p *Provider) exchangeToken(ctx context.Context, doc DiscoveryDocument, req users.ExchangeRequest) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", req.Code)
	form.Set("redirect_uri", req.RedirectURI)
	form.Set("code_verifier", req.CodeVerifier)

	method := p.resolveAuthMethod(doc.TokenEndpointAuthMethods)
	if method == ClientAuthPost {
		form.Set("client_id", p.clientID)
		if p.clientSecret != "" {
			form.Set("client_secret", p.clientSecret)
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrTokenExchange, err)
	}
	httpReq.Header.Set("Content-Type", contentTypeForm)
	httpReq.Header.Set("Accept", acceptJSON)
	if method == ClientAuthBasic {
		httpReq.Header.Set("Authorization", formatOAuthBasicAuth(p.clientID, p.clientSecret))
	}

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

	var tokenResp struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return "", fmt.Errorf("%w: decode token response: %w", ErrTokenExchange, err)
	}
	if tokenResp.Error != "" {
		code := oauthhttp.SanitizeErrorCode(tokenResp.Error)
		if code == "" {
			code = "unknown_error"
		}
		return "", fmt.Errorf("%w: provider error %q", ErrTokenExchange, code)
	}
	if strings.TrimSpace(tokenResp.IDToken) == "" {
		return "", fmt.Errorf("%w: response missing id_token", ErrTokenExchange)
	}
	return tokenResp.IDToken, nil
}

// formatOAuthBasicAuth encodes client_id and client_secret per RFC 6749 Section 2.3.1.
func formatOAuthBasicAuth(clientID, clientSecret string) string {
	creds := url.QueryEscape(clientID) + ":" + url.QueryEscape(clientSecret)
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(creds))
}

func validateAuthRequest(req users.AuthRequest) error {
	if req.State == "" {
		return fmt.Errorf("%w: state is required", ErrInvalidConfig)
	}
	if req.Nonce == "" {
		return fmt.Errorf("%w: nonce is required", ErrInvalidConfig)
	}
	if req.CodeChallenge == "" {
		return fmt.Errorf("%w: code_challenge is required", ErrInvalidConfig)
	}
	if req.CodeChallengeMethod != pkceMethodS256 {
		return fmt.Errorf("%w: code_challenge_method must be %s", ErrInvalidConfig, pkceMethodS256)
	}
	if _, err := oauthhttp.ValidateRedirectURI(req.RedirectURI); err != nil {
		return fmt.Errorf("%w: redirect_uri: %w", ErrInvalidConfig, err)
	}
	return nil
}

func validateExchangeRequest(req users.ExchangeRequest) error {
	if req.Code == "" {
		return fmt.Errorf("%w: authorization code is required", ErrTokenExchange)
	}
	if req.CodeVerifier == "" {
		return fmt.Errorf("%w: code_verifier is required", ErrTokenExchange)
	}
	if req.Nonce == "" {
		return fmt.Errorf("%w: nonce is required", ErrTokenExchange)
	}
	if _, err := oauthhttp.ValidateRedirectURI(req.RedirectURI); err != nil {
		return fmt.Errorf("%w: redirect_uri: %w", ErrTokenExchange, err)
	}
	return nil
}
