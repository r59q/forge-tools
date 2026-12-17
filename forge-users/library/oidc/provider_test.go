package oidc_test

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/oidc"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

var _ users.Provider = (*oidc.Provider)(nil)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{now: start.UTC()}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type signingKey struct {
	kid string
	alg string
	kty string
	pub any
	sec any
}

func newRSAKey(t *testing.T, kid, alg string) signingKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return signingKey{kid: kid, alg: alg, kty: "RSA", pub: &key.PublicKey, sec: key}
}

func newECKey(t *testing.T, kid, alg string, curve elliptic.Curve) signingKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	return signingKey{kid: kid, alg: alg, kty: "EC", pub: &key.PublicKey, sec: key}
}

func newEd25519Key(t *testing.T, kid string) signingKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	return signingKey{kid: kid, alg: "EdDSA", kty: "OKP", pub: pub, sec: priv}
}

func (k signingKey) toJWK() map[string]any {
	jwk := map[string]any{
		"kty": k.kty,
		"use": "sig",
		"kid": k.kid,
		"alg": k.alg,
	}
	switch pub := k.pub.(type) {
	case *rsa.PublicKey:
		jwk["n"] = base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
		jwk["e"] = base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	case *ecdsa.PublicKey:
		raw, err := pub.Bytes()
		if err != nil {
			panic(err)
		}
		size := (len(raw) - 1) / 2
		jwk["crv"] = pub.Curve.Params().Name
		jwk["x"] = base64.RawURLEncoding.EncodeToString(raw[1 : 1+size])
		jwk["y"] = base64.RawURLEncoding.EncodeToString(raw[1+size:])
	case ed25519.PublicKey:
		jwk["crv"] = "Ed25519"
		jwk["x"] = base64.RawURLEncoding.EncodeToString(pub)
	}
	return jwk
}

func (k signingKey) signJWT(t *testing.T, headerOverrides map[string]any, claims map[string]any) string {
	t.Helper()
	hdr := map[string]any{
		"alg": k.alg,
		"typ": "JWT",
		"kid": k.kid,
	}
	for hk, hv := range headerOverrides {
		if hv == nil {
			delete(hdr, hk)
		} else {
			hdr[hk] = hv
		}
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)

	alg, _ := hdr["alg"].(string)
	sig := k.signBytes(t, alg, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (k signingKey) signBytes(t *testing.T, alg string, data []byte) []byte {
	t.Helper()
	switch sec := k.sec.(type) {
	case *rsa.PrivateKey:
		sum := sha256.Sum256(data)
		if alg == "PS256" {
			sig, err := rsa.SignPSS(rand.Reader, sec, crypto.SHA256, sum[:], &rsa.PSSOptions{
				SaltLength: rsa.PSSSaltLengthEqualsHash,
				Hash:       crypto.SHA256,
			})
			if err != nil {
				t.Fatalf("SignPSS: %v", err)
			}
			return sig
		}
		sig, err := rsa.SignPKCS1v15(rand.Reader, sec, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatalf("SignPKCS1v15: %v", err)
		}
		return sig
	case *ecdsa.PrivateKey:
		sum := sha256.Sum256(data)
		r, s, err := ecdsa.Sign(rand.Reader, sec, sum[:])
		if err != nil {
			t.Fatalf("ecdsa.Sign: %v", err)
		}
		size := (sec.Curve.Params().BitSize + 7) / 8
		out := make([]byte, 2*size)
		r.FillBytes(out[:size])
		s.FillBytes(out[size:])
		return out
	case ed25519.PrivateKey:
		return ed25519.Sign(sec, data)
	default:
		t.Fatalf("unsupported signing key %T", sec)
		return nil
	}
}

type fakeOIDCServer struct {
	srv            *httptest.Server
	mu             sync.Mutex
	issuerOverride string
	authMethods    []string
	keys           []signingKey
	extraJWKs      []map[string]any
	tokenHandler   func(w http.ResponseWriter, r *http.Request)
	discoveryCalls atomic.Int32
	jwksCalls      atomic.Int32
	tokenCalls     atomic.Int32
	lastTokenForm  url.Values
	lastAuthHeader string
}

func newFakeOIDCServer(t *testing.T, initialKeys ...signingKey) *fakeOIDCServer {
	t.Helper()
	f := &fakeOIDCServer{
		keys:        initialKeys,
		authMethods: []string{"client_secret_basic", "client_secret_post"},
		extraJWKs: []map[string]any{
			{"kty": "RSA", "use": "enc", "kid": "enc-only", "alg": "RSA-OAEP", "n": "AQAB", "e": "AQAB"},
			{"kty": "oct", "use": "sig", "kid": "sym-1", "alg": "HS256", "k": "c2VjcmV0"},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", f.handleDiscovery)
	mux.HandleFunc("/jwks", f.handleJWKS)
	mux.HandleFunc("/token", f.handleToken)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOIDCServer) Issuer() string {
	return f.srv.URL
}

func (f *fakeOIDCServer) SetKeys(keys ...signingKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = keys
}

func (f *fakeOIDCServer) SetAuthMethods(methods ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authMethods = methods
}

func (f *fakeOIDCServer) SetTokenHandler(fn func(w http.ResponseWriter, r *http.Request)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenHandler = fn
}

func (f *fakeOIDCServer) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	f.discoveryCalls.Add(1)
	f.mu.Lock()
	issuer := f.issuerOverride
	if issuer == "" {
		issuer = f.srv.URL
	}
	methods := append([]string(nil), f.authMethods...)
	f.mu.Unlock()

	doc := map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                f.srv.URL + "/authorize",
		"token_endpoint":                        f.srv.URL + "/token",
		"jwks_uri":                              f.srv.URL + "/jwks",
		"token_endpoint_auth_methods_supported": methods,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(doc)
}

func (f *fakeOIDCServer) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	f.jwksCalls.Add(1)
	f.mu.Lock()
	jwks := make([]map[string]any, 0, len(f.keys)+len(f.extraJWKs))
	for _, k := range f.keys {
		jwks = append(jwks, k.toJWK())
	}
	jwks = append(jwks, f.extraJWKs...)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": jwks})
}

func (f *fakeOIDCServer) handleToken(w http.ResponseWriter, r *http.Request) {
	f.tokenCalls.Add(1)
	_ = r.ParseForm()
	f.mu.Lock()
	f.lastTokenForm = r.PostForm
	f.lastAuthHeader = r.Header.Get("Authorization")
	fn := f.tokenHandler
	f.mu.Unlock()

	if fn != nil {
		fn(w, r)
		return
	}
	http.Error(w, `{"error":"server_error"}`, http.StatusInternalServerError)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestConfigValidationAndRedaction(t *testing.T) {
	validCfg := oidc.Config{
		ID:           "keycloak",
		Issuer:       "https://idp.example.com/realms/main",
		ClientID:     "forge-client",
		ClientSecret: "super-secret-oidc-value",
	}

	if _, err := oidc.New(validCfg); err != nil {
		t.Fatalf("New(valid) failed: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v", validCfg, validCfg), validCfg.ClientSecret) {
		t.Fatal("Config.Format leaked ClientSecret")
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	p, err := oidc.New(validCfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Info("oidc", "cfg", validCfg, "provider", p)
	if strings.Contains(logBuf.String(), validCfg.ClientSecret) {
		t.Fatalf("slog output leaked ClientSecret: %s", logBuf.String())
	}
	if strings.Contains(fmt.Sprintf("%v %+v", p, p), validCfg.ClientSecret) {
		t.Fatal("Provider.Format leaked ClientSecret")
	}

	badConfigs := []struct {
		name string
		cfg  oidc.Config
	}{
		{name: "bad_id", cfg: oidc.Config{ID: "Bad ID!", Issuer: "https://idp.example.com", ClientID: "c"}},
		{name: "http_without_opt_in", cfg: oidc.Config{ID: "oidc", Issuer: "http://127.0.0.1:9999", ClientID: "c"}},
		{name: "http_non_loopback_with_opt_in", cfg: oidc.Config{ID: "oidc", Issuer: "http://idp.example.com", ClientID: "c", AllowInsecureLoopbackHTTP: true}},
		{name: "issuer_with_query", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com?a=1", ClientID: "c"}},
		{name: "empty_client_id", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com"}},
		{name: "basic_without_secret", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", ClientAuthMethod: oidc.ClientAuthBasic}},
		{name: "scopes_missing_openid", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", Scopes: []string{"profile", "email"}}},
		{name: "alg_none", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", AllowedAlgorithms: []string{"none"}}},
		{name: "alg_hs256", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", AllowedAlgorithms: []string{"HS256"}}},
		{name: "negative_clock_skew", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", ClockSkew: -time.Second}},
		{name: "negative_max_bytes", cfg: oidc.Config{ID: "oidc", Issuer: "https://idp.example.com", ClientID: "c", MaxResponseBytes: -1}},
	}
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := oidc.New(tc.cfg); !errors.Is(err, oidc.ErrInvalidConfig) {
				t.Fatalf("New(%s) = %v, want ErrInvalidConfig", tc.name, err)
			}
		})
	}
}

func TestOIDCAuthURLAndPKCEAndAlgorithms(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))

	rsaKey := newRSAKey(t, "rsa-1", "RS256")
	pssKey := newRSAKey(t, "pss-1", "PS256")
	ecKey := newECKey(t, "ec-1", "ES256", elliptic.P256())
	edKey := newEd25519Key(t, "ed-1")

	fake := newFakeOIDCServer(t, rsaKey, pssKey, ecKey, edKey)

	clientID := "client+id/1"
	clientSecret := "sec:ret+value/="
	verifier := "pkce-verifier-high-entropy-value-1234567890"
	challenge := pkceChallenge(verifier)
	redirectURI := "https://app.example.com/auth/callback"

	p, err := oidc.New(oidc.Config{
		ID:                        "oidc-main",
		DisplayName:               "Corporate SSO",
		Issuer:                    fake.Issuer(),
		ClientID:                  clientID,
		ClientSecret:              clientSecret,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if info := p.Info(); info.ID != "oidc-main" || info.DisplayName != "Corporate SSO" || info.Kind != oidc.ProviderKind {
		t.Fatalf("unexpected Info: %+v", info)
	}

	authURL, err := p.AuthURL(ctx, users.AuthRequest{
		State:               "state-1",
		Nonce:               "nonce-1",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
		RedirectURI:         redirectURI,
	})
	if err != nil {
		t.Fatalf("AuthURL: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	q := parsed.Query()
	if q.Get("response_type") != "code" || q.Get("scope") != "openid profile email" ||
		q.Get("state") != "state-1" || q.Get("nonce") != "nonce-1" ||
		q.Get("code_challenge") != challenge || q.Get("code_challenge_method") != "S256" ||
		q.Get("client_id") != clientID || q.Get("redirect_uri") != redirectURI {
		t.Fatalf("unexpected AuthURL query: %v", q)
	}

	// Reject non-S256 PKCE method.
	if _, err := p.AuthURL(ctx, users.AuthRequest{
		State: "s", Nonce: "n", CodeChallenge: challenge, CodeChallengeMethod: "plain", RedirectURI: redirectURI,
	}); !errors.Is(err, oidc.ErrInvalidConfig) {
		t.Fatalf("AuthURL(plain) = %v, want ErrInvalidConfig", err)
	}

	// Verify RS256, PS256, ES256, and EdDSA plus multi-audience + azp and RFC 6749 Basic Auth encoding.
	cases := []struct {
		name string
		key  signingKey
		aud  any
		azp  string
	}{
		{name: "RS256_single_aud", key: rsaKey, aud: clientID},
		{name: "PS256_multi_aud_azp", key: pssKey, aud: []string{clientID, "extra-aud"}, azp: clientID},
		{name: "ES256", key: ecKey, aud: []string{clientID}},
		{name: "EdDSA", key: edKey, aud: clientID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake.SetTokenHandler(func(w http.ResponseWriter, r *http.Request) {
				// Verify RFC 6749 Section 2.3.1 Basic Auth encoding.
				wantBasic := "Basic " + base64.StdEncoding.EncodeToString(
					[]byte(url.QueryEscape(clientID)+":"+url.QueryEscape(clientSecret)),
				)
				if got := r.Header.Get("Authorization"); got != wantBasic {
					t.Errorf("Authorization = %q, want %q", got, wantBasic)
					http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
					return
				}
				if pkceChallenge(r.PostForm.Get("code_verifier")) != challenge {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				claims := map[string]any{
					"iss":                fake.Issuer(),
					"sub":                "immutable-sub-42",
					"aud":                tc.aud,
					"exp":                clock.Now().Add(5 * time.Minute).Unix(),
					"nbf":                clock.Now().Add(-time.Second).Unix(),
					"iat":                clock.Now().Unix(),
					"nonce":              "nonce-1",
					"name":               "Alice Example",
					"preferred_username": "alice",
					"email":              "alice@example.com",
				}
				if tc.azp != "" {
					claims["azp"] = tc.azp
				}
				tok := tc.key.signJWT(t, nil, claims)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok, "access_token": "unused-access-token"})
			})

			id, err := p.Exchange(ctx, users.ExchangeRequest{
				Code:         "auth-code-1",
				CodeVerifier: verifier,
				Nonce:        "nonce-1",
				RedirectURI:  redirectURI,
			})
			if err != nil {
				t.Fatalf("Exchange(%s) failed: %v", tc.name, err)
			}
			if id.ProviderID != "oidc-main" || id.Issuer != fake.Issuer() || id.Subject != "immutable-sub-42" {
				t.Fatalf("unexpected identity key: %+v", id)
			}
			if id.DisplayName != "Alice Example" || id.Login != "alice" || id.Email != "alice@example.com" {
				t.Fatalf("unexpected profile metadata: %+v", id)
			}
		})
	}

	// Wrong PKCE verifier fails cleanly without leaking secrets.
	_, err = p.Exchange(ctx, users.ExchangeRequest{
		Code:         "auth-code-1",
		CodeVerifier: "wrong-verifier-secret-value",
		Nonce:        "nonce-1",
		RedirectURI:  redirectURI,
	})
	if !errors.Is(err, oidc.ErrTokenExchange) {
		t.Fatalf("wrong verifier err = %v, want ErrTokenExchange", err)
	}
	if strings.Contains(err.Error(), clientSecret) || strings.Contains(err.Error(), "wrong-verifier-secret-value") {
		t.Fatalf("token exchange error leaked secret material: %v", err)
	}
}

func TestOIDCClientSecretPostAndPublicClient(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	key := newECKey(t, "k1", "ES256", elliptic.P256())
	fake := newFakeOIDCServer(t, key)
	fake.SetAuthMethods("client_secret_post")

	fake.SetTokenHandler(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		if r.PostForm.Get("client_id") != "post-client" || r.PostForm.Get("client_secret") != "post-secret" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		tok := key.signJWT(t, nil, map[string]any{
			"iss":   fake.Issuer(),
			"sub":   "sub-post",
			"aud":   "post-client",
			"exp":   clock.Now().Add(time.Minute).Unix(),
			"iat":   clock.Now().Unix(),
			"nonce": "n-post",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
	})

	p, err := oidc.New(oidc.Config{
		ID:                        "oidc-post",
		Issuer:                    fake.Issuer(),
		ClientID:                  "post-client",
		ClientSecret:              "post-secret",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id, err := p.Exchange(ctx, users.ExchangeRequest{
		Code:         "code-post",
		CodeVerifier: "verifier-post",
		Nonce:        "n-post",
		RedirectURI:  "https://app.example.com/cb",
	})
	if err != nil {
		t.Fatalf("Exchange(client_secret_post) failed: %v", err)
	}
	if id.Subject != "sub-post" {
		t.Fatalf("Subject = %q, want sub-post", id.Subject)
	}

	// Public PKCE-only client (empty client secret) sends client_id in form body without Authorization header.
	fake.SetTokenHandler(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.PostForm.Get("client_id") != "public-client" || r.PostForm.Get("client_secret") != "" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		tok := key.signJWT(t, nil, map[string]any{
			"iss":   fake.Issuer(),
			"sub":   "sub-public",
			"aud":   "public-client",
			"exp":   clock.Now().Add(time.Minute).Unix(),
			"iat":   clock.Now().Unix(),
			"nonce": "n-public",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
	})

	pubProvider, err := oidc.New(oidc.Config{
		ID:                        "oidc-public",
		Issuer:                    fake.Issuer(),
		ClientID:                  "public-client",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New(public): %v", err)
	}
	pubID, err := pubProvider.Exchange(ctx, users.ExchangeRequest{
		Code:         "code-public",
		CodeVerifier: "verifier-public",
		Nonce:        "n-public",
		RedirectURI:  "https://app.example.com/cb",
	})
	if err != nil {
		t.Fatalf("Exchange(public) failed: %v", err)
	}
	if pubID.Subject != "sub-public" {
		t.Fatalf("public Subject = %q, want sub-public", pubID.Subject)
	}
}

func TestOIDCClockSkewToleranceAndDiscoveryCacheExpiry(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	key := newEd25519Key(t, "ed-skew")
	fake := newFakeOIDCServer(t, key)

	p, err := oidc.New(oidc.Config{
		ID:                        "oidc-skew",
		Issuer:                    fake.Issuer(),
		ClientID:                  "skew-client",
		ClientSecret:              "skew-secret",
		ClockSkew:                 30 * time.Second,
		MaxTokenAge:               5 * time.Minute,
		DiscoveryTTL:              time.Minute,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Within ClockSkew: exp 20s ago, nbf 20s ahead, iat 20s ahead should be accepted.
	fake.SetTokenHandler(func(w http.ResponseWriter, _ *http.Request) {
		tok := key.signJWT(t, nil, map[string]any{
			"iss":   fake.Issuer(),
			"sub":   "skew-user",
			"aud":   "skew-client",
			"exp":   clock.Now().Add(-20 * time.Second).Unix(),
			"nbf":   clock.Now().Add(20 * time.Second).Unix(),
			"iat":   clock.Now().Add(20 * time.Second).Unix(),
			"nonce": "skew-nonce",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
	})
	if _, err := p.Exchange(ctx, users.ExchangeRequest{
		Code: "c", CodeVerifier: "v", Nonce: "skew-nonce", RedirectURI: "https://app.example.com/cb",
	}); err != nil {
		t.Fatalf("Exchange within ClockSkew failed: %v", err)
	}
	if fake.discoveryCalls.Load() != 1 {
		t.Fatalf("discoveryCalls = %d, want 1", fake.discoveryCalls.Load())
	}

	// Token exceeding MaxTokenAge is rejected.
	fake.SetTokenHandler(func(w http.ResponseWriter, _ *http.Request) {
		tok := key.signJWT(t, nil, map[string]any{
			"iss":   fake.Issuer(),
			"sub":   "skew-user",
			"aud":   "skew-client",
			"exp":   clock.Now().Add(time.Hour).Unix(),
			"iat":   clock.Now().Add(-10 * time.Minute).Unix(),
			"nonce": "skew-nonce",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
	})
	if _, err := p.Exchange(ctx, users.ExchangeRequest{
		Code: "c", CodeVerifier: "v", Nonce: "skew-nonce", RedirectURI: "https://app.example.com/cb",
	}); !errors.Is(err, oidc.ErrInvalidToken) {
		t.Fatalf("Exchange exceeding MaxTokenAge = %v, want ErrInvalidToken", err)
	}

	// Advancing past DiscoveryTTL triggers a discovery refresh.
	clock.Advance(2 * time.Minute)
	if _, err := p.Discover(ctx); err != nil {
		t.Fatalf("Discover after TTL: %v", err)
	}
	if fake.discoveryCalls.Load() != 2 {
		t.Fatalf("discoveryCalls after TTL = %d, want 2", fake.discoveryCalls.Load())
	}
}

func TestOIDCJWKSKeyRotationAndBoundedRefresh(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	key1 := newECKey(t, "key-1", "ES256", elliptic.P256())
	key2 := newECKey(t, "key-2", "ES256", elliptic.P256())
	unknownKey := newECKey(t, "unknown-kid", "ES256", elliptic.P256())
	fake := newFakeOIDCServer(t, key1)

	p, err := oidc.New(oidc.Config{
		ID:                        "oidc-rot",
		Issuer:                    fake.Issuer(),
		ClientID:                  "rot-client",
		ClientSecret:              "rot-secret",
		JWKSMinRefreshInterval:    10 * time.Second,
		JWKSTTL:                   15 * time.Minute,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	issueToken := func(k signingKey) {
		fake.SetTokenHandler(func(w http.ResponseWriter, _ *http.Request) {
			tok := k.signJWT(t, nil, map[string]any{
				"iss":   fake.Issuer(),
				"sub":   "user-rot",
				"aud":   "rot-client",
				"exp":   clock.Now().Add(5 * time.Minute).Unix(),
				"iat":   clock.Now().Unix(),
				"nonce": "nonce-rot",
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
		})
	}

	// First login populates discovery + JWKS caches.
	issueToken(key1)
	if _, err := p.Exchange(ctx, users.ExchangeRequest{
		Code: "c1", CodeVerifier: "v1", Nonce: "nonce-rot", RedirectURI: "https://app.example.com/cb",
	}); err != nil {
		t.Fatalf("first Exchange failed: %v", err)
	}
	if fake.jwksCalls.Load() != 1 {
		t.Fatalf("jwksCalls = %d, want 1", fake.jwksCalls.Load())
	}

	// Second login with same key hits cache.
	if _, err := p.Exchange(ctx, users.ExchangeRequest{
		Code: "c2", CodeVerifier: "v2", Nonce: "nonce-rot", RedirectURI: "https://app.example.com/cb",
	}); err != nil {
		t.Fatalf("second Exchange failed: %v", err)
	}
	if fake.jwksCalls.Load() != 1 {
		t.Fatalf("jwksCalls after cached login = %d, want 1", fake.jwksCalls.Load())
	}

	// Rotate to key2 and advance clock past JWKSMinRefreshInterval.
	fake.SetKeys(key2)
	clock.Advance(15 * time.Second)
	issueToken(key2)

	// Run concurrent exchanges to verify race-free single-refresh coalescing.
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = p.Exchange(ctx, users.ExchangeRequest{
				Code: "c-rot", CodeVerifier: "v-rot", Nonce: "nonce-rot", RedirectURI: "https://app.example.com/cb",
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent rotated Exchange[%d] failed: %v", i, err)
		}
	}
	if fake.jwksCalls.Load() != 2 {
		t.Fatalf("jwksCalls after rotation = %d, want 2", fake.jwksCalls.Load())
	}

	// Flood with unknown kid within cooldown: must NOT trigger any extra JWKS fetch.
	issueToken(unknownKey)
	for i := range 3 {
		if _, err := p.Exchange(ctx, users.ExchangeRequest{
			Code: "c-bad", CodeVerifier: "v-bad", Nonce: "nonce-rot", RedirectURI: "https://app.example.com/cb",
		}); !errors.Is(err, oidc.ErrInvalidToken) {
			t.Fatalf("unknown kid attempt %d = %v, want ErrInvalidToken", i, err)
		}
	}
	if fake.jwksCalls.Load() != 2 {
		t.Fatalf("jwksCalls during cooldown = %d, want 2 (bounded refresh)", fake.jwksCalls.Load())
	}
}

func TestOIDCRejectsInvalidIDTokensAndDiscoveryMismatch(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	rsaKey := newRSAKey(t, "rsa-1", "RS256")
	ecKey := newECKey(t, "ec-1", "ES256", elliptic.P256())
	ec384Key := newECKey(t, "ec-384", "ES384", elliptic.P384())
	fake := newFakeOIDCServer(t, rsaKey, ecKey, ec384Key)

	p, err := oidc.New(oidc.Config{
		ID:                        "oidc-sec",
		Issuer:                    fake.Issuer(),
		ClientID:                  "sec-client",
		ClientSecret:              "sec-secret",
		ClockSkew:                 30 * time.Second,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fake.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	baseClaims := func() map[string]any {
		return map[string]any{
			"iss":   fake.Issuer(),
			"sub":   "user-1",
			"aud":   "sec-client",
			"exp":   clock.Now().Add(5 * time.Minute).Unix(),
			"nbf":   clock.Now().Add(-10 * time.Second).Unix(),
			"iat":   clock.Now().Unix(),
			"nonce": "expected-nonce",
		}
	}

	buildNoneToken := func(claims map[string]any) string {
		h, _ := json.Marshal(map[string]any{"alg": "none", "typ": "JWT"})
		c, _ := json.Marshal(claims)
		return base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c) + ".sig"
	}

	buildHS256Token := func(claims map[string]any) string {
		h, _ := json.Marshal(map[string]any{"alg": "HS256", "kid": "rsa-1", "typ": "JWT"})
		c, _ := json.Marshal(claims)
		input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
		mac := hmac.New(sha256.New, []byte("sec-secret"))
		_, _ = mac.Write([]byte(input))
		return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}

	validTok := rsaKey.signJWT(t, nil, baseClaims())
	parts := strings.Split(validTok, ".")
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sigBytes[0] ^= 0xff
	tamperedSigTok := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigBytes)

	tamperedClaims := baseClaims()
	tamperedClaims["sub"] = "admin-takeover"
	tamperedPayloadJSON, _ := json.Marshal(tamperedClaims)
	tamperedPayloadTok := parts[0] + "." + base64.RawURLEncoding.EncodeToString(tamperedPayloadJSON) + "." + parts[2]

	cases := []struct {
		name  string
		token string
	}{
		{name: "tampered_signature", token: tamperedSigTok},
		{name: "tampered_payload", token: tamperedPayloadTok},
		{name: "alg_none", token: buildNoneToken(baseClaims())},
		{name: "alg_hs256_confusion", token: buildHS256Token(baseClaims())},
		{
			name:  "crit_header_rejected",
			token: rsaKey.signJWT(t, map[string]any{"crit": []string{"exp"}}, baseClaims()),
		},
		{
			name:  "ec_curve_alg_mismatch",
			token: ec384Key.signJWT(t, map[string]any{"alg": "ES256", "kid": "ec-384"}, baseClaims()),
		},
		{
			name: "wrong_issuer",
			token: func() string {
				c := baseClaims()
				c["iss"] = "https://evil-idp.example.com"
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "wrong_aud",
			token: func() string {
				c := baseClaims()
				c["aud"] = "other-client"
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "multi_aud_missing_azp",
			token: func() string {
				c := baseClaims()
				c["aud"] = []string{"sec-client", "other-client"}
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "multi_aud_wrong_azp",
			token: func() string {
				c := baseClaims()
				c["aud"] = []string{"sec-client", "other-client"}
				c["azp"] = "other-client"
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "single_aud_wrong_azp",
			token: func() string {
				c := baseClaims()
				c["azp"] = "other-client"
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "wrong_nonce",
			token: func() string {
				c := baseClaims()
				c["nonce"] = "wrong-nonce"
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "missing_nonce",
			token: func() string {
				c := baseClaims()
				delete(c, "nonce")
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "expired_exp",
			token: func() string {
				c := baseClaims()
				c["exp"] = clock.Now().Add(-31 * time.Second).Unix()
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "missing_exp",
			token: func() string {
				c := baseClaims()
				delete(c, "exp")
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "future_nbf",
			token: func() string {
				c := baseClaims()
				c["nbf"] = clock.Now().Add(31 * time.Second).Unix()
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "future_iat",
			token: func() string {
				c := baseClaims()
				c["iat"] = clock.Now().Add(31 * time.Second).Unix()
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "missing_iat",
			token: func() string {
				c := baseClaims()
				delete(c, "iat")
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "missing_sub",
			token: func() string {
				c := baseClaims()
				c["sub"] = ""
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
		{
			name: "whitespace_sub",
			token: func() string {
				c := baseClaims()
				c["sub"] = "  "
				return rsaKey.signJWT(t, nil, c)
			}(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake.SetTokenHandler(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tc.token})
			})
			_, err := p.Exchange(ctx, users.ExchangeRequest{
				Code:         "code",
				CodeVerifier: "verifier",
				Nonce:        "expected-nonce",
				RedirectURI:  "https://app.example.com/cb",
			})
			if !errors.Is(err, oidc.ErrInvalidToken) {
				t.Fatalf("case %s: err = %v, want ErrInvalidToken", tc.name, err)
			}
		})
	}

	// Verify discovery issuer mismatch is rejected.
	mismatchSrv := newFakeOIDCServer(t, rsaKey)
	mismatchSrv.issuerOverride = "https://different-issuer.example.com"
	badProvider, err := oidc.New(oidc.Config{
		ID:                        "oidc-mismatch",
		Issuer:                    mismatchSrv.Issuer(),
		ClientID:                  "c",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                mismatchSrv.srv.Client(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := badProvider.Discover(ctx); !errors.Is(err, oidc.ErrDiscovery) {
		t.Fatalf("Discover(issuer mismatch) = %v, want ErrDiscovery", err)
	}
}
