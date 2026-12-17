package users_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/github"
	"github.com/r59q/forge-tools/forge-users/library/oidc"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

type integrationOIDCServer struct {
	srv      *httptest.Server
	key      *ecdsa.PrivateKey
	mu       sync.Mutex
	clock    *testClock
	clientID string
	sub      string
	name     string
	username string
	email    string
	pending  map[string]oidcPendingAuth
}

type oidcPendingAuth struct {
	challenge string
	nonce     string
	redirect  string
}

func newIntegrationOIDCServer(t *testing.T, clock *testClock, clientID string) *integrationOIDCServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	f := &integrationOIDCServer{
		key:      key,
		clock:    clock,
		clientID: clientID,
		sub:      "oidc-immutable-sub-1",
		name:     "Alice Initial",
		username: "alice-old",
		email:    "alice-old@example.com",
		pending:  make(map[string]oidcPendingAuth),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 f.srv.URL,
			"authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint":         f.srv.URL + "/token",
			"jwks_uri":               f.srv.URL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		raw, err := f.key.PublicKey.Bytes()
		if err != nil {
			t.Errorf("PublicKey.Bytes: %v", err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "EC",
				"use": "sig",
				"kid": "k1",
				"alg": "ES256",
				"crv": "P-256",
				"x":   base64.RawURLEncoding.EncodeToString(raw[1:33]),
				"y":   base64.RawURLEncoding.EncodeToString(raw[33:65]),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		f.mu.Lock()
		auth, ok := f.pending[code]
		delete(f.pending, code)
		sub, name, username, email := f.sub, f.name, f.username, f.email
		f.mu.Unlock()
		if !ok || s256(r.PostForm.Get("code_verifier")) != auth.challenge || r.PostForm.Get("redirect_uri") != auth.redirect {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		tok := f.signIDToken(t, map[string]any{
			"iss":                f.srv.URL,
			"sub":                sub,
			"aud":                f.clientID,
			"exp":                f.clock.Now().Add(5 * time.Minute).Unix(),
			"iat":                f.clock.Now().Unix(),
			"nonce":              auth.nonce,
			"name":               name,
			"preferred_username": username,
			"email":              email,
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": tok})
	})

	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *integrationOIDCServer) Authorize(t *testing.T, authURL, code string) string {
	t.Helper()
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse OIDC authURL: %v", err)
	}
	q := parsed.Query()
	f.mu.Lock()
	f.pending[code] = oidcPendingAuth{
		challenge: q.Get("code_challenge"),
		nonce:     q.Get("nonce"),
		redirect:  q.Get("redirect_uri"),
	}
	f.mu.Unlock()
	return q.Get("state")
}

func (f *integrationOIDCServer) signIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": "k1", "typ": "JWT"})
	claimsJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, f.key, sum[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type integrationGitHubServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	id    int64
	login string
	name  string
	email string
}

func newIntegrationGitHubServer(t *testing.T) *integrationGitHubServer {
	t.Helper()
	f := &integrationGitHubServer{
		id:    987654321,
		login: "alice-gh-old",
		name:  "Alice GH Old",
		email: "alice-gh-old@example.com",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("code") == "" {
			http.Error(w, `{"error":"bad_verification_code"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "gho_test_token",
			"token_type":   "bearer",
		})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gho_test_token" {
			http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		id, login, name, email := f.id, f.login, f.name, f.email
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    id,
			"login": login,
			"name":  name,
			"email": email,
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestEndToEndOIDCAndGitHubBootstrapLoginRenameAndLink(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC))

	fakeOIDC := newIntegrationOIDCServer(t, clock, "forge-users-client")
	fakeGH := newIntegrationGitHubServer(t)

	oidcProvider, err := oidc.New(oidc.Config{
		ID:                        "oidc",
		DisplayName:               "OIDC SSO",
		Issuer:                    fakeOIDC.srv.URL,
		ClientID:                  "forge-users-client",
		ClientSecret:              "oidc-secret",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fakeOIDC.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}
	ghProvider, err := github.New(github.Config{
		ID:                        "github",
		ClientID:                  "gh-client",
		ClientSecret:              "gh-secret",
		AuthorizeURL:              fakeGH.srv.URL + "/login/oauth/authorize",
		TokenURL:                  fakeGH.srv.URL + "/login/oauth/access_token",
		APIBaseURL:                fakeGH.srv.URL,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fakeGH.srv.Client(),
	})
	if err != nil {
		t.Fatalf("github.New: %v", err)
	}

	store := openTestStore(t, users.Config{
		Providers: []users.Provider{oidcProvider, ghProvider},
		Now:       clock.Now,
	})

	bootstrapCode, ok := store.TakeBootstrapCode()
	if !ok {
		t.Fatal("expected generated bootstrap code")
	}

	// 1. Claim first-admin bootstrap through real OIDC provider.
	startBoot, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:    "oidc",
		Intent:        users.FlowIntentBootstrap,
		BootstrapCode: bootstrapCode,
		RedirectURI:   "https://app.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatalf("StartAuth(bootstrap): %v", err)
	}
	state := fakeOIDC.Authorize(t, startBoot.AuthURL, "oidc-code-boot")
	bootRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: state,
		Code:  "oidc-code-boot",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(bootstrap): %v", err)
	}
	if !bootRes.Created || bootRes.User.Role != users.RoleAdmin || bootRes.Session == nil {
		t.Fatalf("unexpected bootstrap result: %+v", bootRes)
	}
	adminUserID := bootRes.User.ID

	// 2. Rename OIDC username/email/name and log in again: must resolve to same user_id.
	fakeOIDC.mu.Lock()
	fakeOIDC.username = "alice-renamed"
	fakeOIDC.name = "Alice Renamed"
	fakeOIDC.email = "alice-new@example.com"
	fakeOIDC.mu.Unlock()

	startOIDCLogin, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:  "oidc",
		Intent:      users.FlowIntentLogin,
		RedirectURI: "https://app.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatalf("StartAuth(oidc login): %v", err)
	}
	state = fakeOIDC.Authorize(t, startOIDCLogin.AuthURL, "oidc-code-login")
	oidcLoginRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: state,
		Code:  "oidc-code-login",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(oidc login): %v", err)
	}
	if oidcLoginRes.Created || oidcLoginRes.User.ID != adminUserID {
		t.Fatalf("OIDC re-login changed user_id: got (%v, %s), want (false, %s)", oidcLoginRes.Created, oidcLoginRes.User.ID, adminUserID)
	}
	if oidcLoginRes.User.Login != "alice-renamed" || oidcLoginRes.User.Email != "alice-new@example.com" {
		t.Fatalf("expected refreshed profile metadata, got %+v", oidcLoginRes.User)
	}

	// 3. Link GitHub OAuth2 identity to the same internal user_id.
	startLink, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:   "github",
		Intent:       users.FlowIntentLink,
		TargetUserID: adminUserID,
		RedirectURI:  "https://app.example.com/auth/github/callback",
	})
	if err != nil {
		t.Fatalf("StartAuth(github link): %v", err)
	}
	linkRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: startLink.State,
		Code:  "gh-code-link",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(github link): %v", err)
	}
	if linkRes.User.ID != adminUserID || linkRes.Identity.Subject != "987654321" {
		t.Fatalf("unexpected link result: %+v", linkRes)
	}

	// 4. Rename GitHub username/email and log in via GitHub: must resolve to same user_id.
	fakeGH.mu.Lock()
	fakeGH.login = "alice-gh-renamed"
	fakeGH.name = "Alice GH Renamed"
	fakeGH.email = "alice-gh-new@example.com"
	fakeGH.mu.Unlock()

	startGHLogin, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:  "github",
		Intent:      users.FlowIntentLogin,
		RedirectURI: "https://app.example.com/auth/github/callback",
	})
	if err != nil {
		t.Fatalf("StartAuth(github login): %v", err)
	}
	ghLoginRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: startGHLogin.State,
		Code:  "gh-code-login",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(github login): %v", err)
	}
	if ghLoginRes.Created || ghLoginRes.User.ID != adminUserID {
		t.Fatalf("GitHub login changed user_id: got (%v, %s), want (false, %s)", ghLoginRes.Created, ghLoginRes.User.ID, adminUserID)
	}

	// Both identities are linked to the single internal user_id; last-identity guard still holds.
	identities, err := store.ListIdentities(ctx, adminUserID)
	if err != nil {
		t.Fatalf("ListIdentities: %v", err)
	}
	if len(identities) != 2 {
		t.Fatalf("len(identities) = %d, want 2", len(identities))
	}
	if err := store.UnlinkIdentity(ctx, adminUserID, "oidc", "oidc-immutable-sub-1"); err != nil {
		t.Fatalf("UnlinkIdentity(oidc): %v", err)
	}
	if err := store.UnlinkIdentity(ctx, adminUserID, "github", "987654321"); !errors.Is(err, users.ErrLastIdentity) {
		t.Fatalf("UnlinkIdentity(last) = %v, want ErrLastIdentity", err)
	}
}

func TestEndToEndBootstrapViaGitHubAndLinkOIDC(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC))

	fakeOIDC := newIntegrationOIDCServer(t, clock, "forge-client-2")
	fakeGH := newIntegrationGitHubServer(t)

	oidcProvider, err := oidc.New(oidc.Config{
		ID:                        "oidc",
		Issuer:                    fakeOIDC.srv.URL,
		ClientID:                  "forge-client-2",
		ClientSecret:              "oidc-secret-2",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fakeOIDC.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}
	ghProvider, err := github.New(github.Config{
		ID:                        "github",
		ClientID:                  "gh-client-2",
		ClientSecret:              "gh-secret-2",
		AuthorizeURL:              fakeGH.srv.URL + "/login/oauth/authorize",
		TokenURL:                  fakeGH.srv.URL + "/login/oauth/access_token",
		APIBaseURL:                fakeGH.srv.URL,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fakeGH.srv.Client(),
	})
	if err != nil {
		t.Fatalf("github.New: %v", err)
	}

	store := openTestStore(t, users.Config{
		Providers: []users.Provider{oidcProvider, ghProvider},
		Now:       clock.Now,
	})
	code, ok := store.TakeBootstrapCode()
	if !ok {
		t.Fatal("expected generated bootstrap code")
	}

	startBoot, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:    "github",
		Intent:        users.FlowIntentBootstrap,
		BootstrapCode: code,
	})
	if err != nil {
		t.Fatalf("StartAuth(github bootstrap): %v", err)
	}
	bootRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: startBoot.State,
		Code:  "gh-boot-code",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(github bootstrap): %v", err)
	}
	if !bootRes.Created || bootRes.User.Role != users.RoleAdmin {
		t.Fatalf("unexpected github bootstrap result: %+v", bootRes)
	}

	// Link OIDC to the GitHub-bootstrapped admin user.
	startLink, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:   "oidc",
		Intent:       users.FlowIntentLink,
		TargetUserID: bootRes.User.ID,
		RedirectURI:  "https://app.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatalf("StartAuth(oidc link): %v", err)
	}
	state := fakeOIDC.Authorize(t, startLink.AuthURL, "oidc-link-code")
	linkRes, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: state,
		Code:  "oidc-link-code",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(oidc link): %v", err)
	}
	if linkRes.User.ID != bootRes.User.ID {
		t.Fatalf("linked user_id = %s, want %s", linkRes.User.ID, bootRes.User.ID)
	}
}
