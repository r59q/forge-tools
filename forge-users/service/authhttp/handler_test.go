package authhttp_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/github"
	"github.com/r59q/forge-tools/forge-users/library/oidc"
	"github.com/r59q/forge-tools/forge-users/library/users"
	"github.com/r59q/forge-tools/forge-users/service/authhttp"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

type oidcPending struct {
	challenge string
	nonce     string
	redirect  string
}

type fakeOIDCServer struct {
	srv      *httptest.Server
	key      *ecdsa.PrivateKey
	clock    *testClock
	clientID string
	mu       sync.Mutex
	sub      string
	name     string
	username string
	email    string
	pending  map[string]oidcPending
}

func newFakeOIDC(t *testing.T, clock *testClock, clientID string) *fakeOIDCServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOIDCServer{
		key:      key,
		clock:    clock,
		clientID: clientID,
		sub:      "oidc-alice-1",
		name:     "Alice Admin",
		username: "alice",
		email:    "alice@example.com",
		pending:  make(map[string]oidcPending),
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
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != auth.challenge || r.PostForm.Get("redirect_uri") != auth.redirect {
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

func (f *fakeOIDCServer) setUser(sub, name, username, email string) {
	f.mu.Lock()
	f.sub, f.name, f.username, f.email = sub, name, username, email
	f.mu.Unlock()
}

func (f *fakeOIDCServer) authorize(t *testing.T, authURL, code string) string {
	t.Helper()
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	q := parsed.Query()
	f.mu.Lock()
	f.pending[code] = oidcPending{
		challenge: q.Get("code_challenge"),
		nonce:     q.Get("nonce"),
		redirect:  q.Get("redirect_uri"),
	}
	f.mu.Unlock()
	return q.Get("state")
}

func (f *fakeOIDCServer) signIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": "k1", "typ": "JWT"})
	claimsJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, f.key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type fakeGitHubServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	id    int64
	login string
	name  string
	email string
}

func newFakeGitHub(t *testing.T) *fakeGitHubServer {
	t.Helper()
	f := &fakeGitHubServer{
		id:    555123,
		login: "bob-gh",
		name:  "Bob GitHub",
		email: "bob@example.com",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("code") == "" {
			http.Error(w, `{"error":"bad_verification_code"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "gho_fake_token",
			"token_type":   "bearer",
		})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gho_fake_token" {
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

func (f *fakeGitHubServer) setUser(id int64, login, name, email string) {
	f.mu.Lock()
	f.id, f.login, f.name, f.email = id, login, name, email
	f.mu.Unlock()
}

type env struct {
	store     *users.Store
	handler   *authhttp.Handler
	oidc      *fakeOIDCServer
	github    *fakeGitHubServer
	clock     *testClock
	bootstrap string
}

func setupEnv(t *testing.T, publicURL string, secureMode authhttp.CookieSecureMode) *env {
	t.Helper()
	clock := &testClock{now: time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC)}
	fOIDC := newFakeOIDC(t, clock, "oidc-client")
	fGH := newFakeGitHub(t)

	oidcProv, err := oidc.New(oidc.Config{
		ID:                        "oidc",
		DisplayName:               "OIDC SSO",
		Issuer:                    fOIDC.srv.URL,
		ClientID:                  "oidc-client",
		ClientSecret:              "oidc-secret",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fOIDC.srv.Client(),
		Now:                       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	ghProv, err := github.New(github.Config{
		ID:                        "github",
		ClientID:                  "gh-client",
		ClientSecret:              "gh-secret",
		AuthorizeURL:              fGH.srv.URL + "/login/oauth/authorize",
		TokenURL:                  fGH.srv.URL + "/login/oauth/access_token",
		APIBaseURL:                fGH.srv.URL,
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                fGH.srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	const testBootstrapCode = "test-preconfigured-bootstrap-code"
	store, err := users.Open(context.Background(), users.Config{
		DataDir:            t.TempDir(),
		BootstrapCode:      testBootstrapCode,
		PasswordIterations: 10_000,
		Providers:          []users.Provider{oidcProv, ghProv},
		Now:                clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	code := testBootstrapCode

	h, err := authhttp.New(authhttp.Config{
		Store:        store,
		PublicURL:    publicURL,
		CookieSecure: secureMode,
		Now:          clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}

	return &env{
		store:     store,
		handler:   h,
		oidc:      fOIDC,
		github:    fGH,
		clock:     clock,
		bootstrap: code,
	}
}

func doReq(h http.Handler, method, target string, body []byte, contentType string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func findCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestCookieSecureResolutionAndValidation(t *testing.T) {
	store, err := users.Open(context.Background(), users.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cases := []struct {
		name      string
		publicURL string
		mode      authhttp.CookieSecureMode
		want      bool
	}{
		{"https auto", "https://app.example.com", authhttp.CookieSecureAuto, true},
		{"non-loopback http auto fails closed", "http://app.example.com", authhttp.CookieSecureAuto, true},
		{"empty publicURL auto fails closed", "", authhttp.CookieSecureAuto, true},
		{"loopback 127.0.0.1 http auto", "http://127.0.0.1:8100", authhttp.CookieSecureAuto, false},
		{"loopback localhost http auto", "http://localhost:8100", authhttp.CookieSecureAuto, false},
		{"loopback ipv6 http auto", "http://[::1]:8100", authhttp.CookieSecureAuto, false},
		{"explicit true overrides loopback", "http://127.0.0.1:8100", authhttp.CookieSecureTrue, true},
		{"explicit false overrides https", "https://app.example.com", authhttp.CookieSecureFalse, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := authhttp.New(authhttp.Config{
				Store:        store,
				PublicURL:    tc.publicURL,
				CookieSecure: tc.mode,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if h.CookieSecure() != tc.want {
				t.Fatalf("CookieSecure() = %v, want %v", h.CookieSecure(), tc.want)
			}
		})
	}

	if _, err := authhttp.New(authhttp.Config{}); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := authhttp.New(authhttp.Config{Store: store, PublicURL: "ftp://bad.example.com"}); err == nil {
		t.Fatal("expected error for bad publicURL scheme")
	}
	if _, err := authhttp.New(authhttp.Config{Store: store, CookieName: "bad;name"}); err == nil {
		t.Fatal("expected error for invalid cookie name")
	}
	if _, err := authhttp.New(authhttp.Config{Store: store, CookieSecure: "maybe"}); err == nil {
		t.Fatal("expected error for invalid cookie secure mode")
	}
}

func TestEndToEndBrowserOAuthCookiesCSRFRolesAndAdmin(t *testing.T) {
	e := setupEnv(t, "https://app.example.com", authhttp.CookieSecureAuto)

	// 1. Unauthenticated /auth/status reports bootstrapRequired=true and providers.
	rec := doReq(e.handler, http.MethodGet, "/auth/status", nil, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("status: code=%d headers=%v", rec.Code, rec.Header())
	}
	var st struct {
		Authenticated         bool `json:"authenticated"`
		BootstrapRequired     bool `json:"bootstrapRequired"`
		BootstrapCodeRequired bool `json:"bootstrapCodeRequired"`
		LocalAuthEnabled      bool `json:"localAuthEnabled"`
		Providers             []struct {
			ID string `json:"id"`
		} `json:"providers"`
		User *struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Authenticated || !st.BootstrapRequired || !st.BootstrapCodeRequired || !st.LocalAuthEnabled || len(st.Providers) != 2 || st.User != nil {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// 2. Reject secrets in query string on login start.
	rec = doReq(e.handler, http.MethodPost, "/auth/login/oidc?bootstrapCode="+e.bootstrap, nil, "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when secret passed in query, got %d", rec.Code)
	}

	// 3. Reject cross-origin state-changing request via CrossOriginProtection.
	crossReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/auth/login/oidc", strings.NewReader(`{}`))
	crossReq.Header.Set("Content-Type", "application/json")
	crossReq.Header.Set("Origin", "https://evil.example.com")
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	e.handler.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", crossRec.Code)
	}

	// 4. Start bootstrap login via OIDC with bootstrapCode in POST JSON body.
	bootBody, _ := json.Marshal(map[string]any{"bootstrapCode": e.bootstrap, "redirectTo": "/dashboard"})
	rec = doReq(e.handler, http.MethodPost, "/auth/login/oidc", bootBody, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("start bootstrap: status %d body=%s", rec.Code, rec.Body.String())
	}
	flowCookie := findCookie(rec, e.handler.FlowCookieName())
	if flowCookie == nil || !flowCookie.HttpOnly || !flowCookie.Secure ||
		flowCookie.SameSite != http.SameSiteLaxMode || flowCookie.Path != "/auth/callback" {
		t.Fatalf("unexpected flow cookie: %+v", flowCookie)
	}
	var startResp struct {
		AuthURL string `json:"authUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}
	state := e.oidc.authorize(t, startResp.AuthURL, "oidc-boot-code")

	// 5. Login-CSRF: callback without flow cookie is rejected with 403 and does NOT consume the flow!
	csrfRec := doReq(e.handler, http.MethodGet, "/auth/callback/oidc?state="+url.QueryEscape(state)+"&code=oidc-boot-code", nil, "")
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing flow cookie, got %d", csrfRec.Code)
	}

	// 6. Valid callback completes bootstrap, sets Secure+HttpOnly+SameSite=Lax session cookie, clears flow cookie, redirects.
	cbRec := doReq(e.handler, http.MethodGet, "/auth/callback/oidc?state="+url.QueryEscape(state)+"&code=oidc-boot-code", nil, "", flowCookie)
	if cbRec.Code != http.StatusSeeOther || cbRec.Header().Get("Location") != "https://app.example.com/dashboard" {
		t.Fatalf("bootstrap callback: status=%d location=%q body=%s", cbRec.Code, cbRec.Header().Get("Location"), cbRec.Body.String())
	}
	adminCookie := findCookie(cbRec, e.handler.CookieName())
	if adminCookie == nil || adminCookie.Value == "" || !adminCookie.HttpOnly || !adminCookie.Secure ||
		adminCookie.SameSite != http.SameSiteLaxMode || adminCookie.Path != "/" {
		t.Fatalf("unexpected admin session cookie: %+v", adminCookie)
	}
	clearedFlow := findCookie(cbRec, e.handler.FlowCookieName())
	if clearedFlow == nil || clearedFlow.MaxAge != -1 {
		t.Fatalf("expected cleared flow cookie, got %+v", clearedFlow)
	}

	// 7. Authenticated /auth/status returns admin user and bootstrapRequired=false.
	rec = doReq(e.handler, http.MethodGet, "/auth/status", nil, "", adminCookie)
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Authenticated || st.BootstrapRequired || st.User == nil || st.User.Role != "admin" {
		t.Fatalf("unexpected authenticated status: %+v", st)
	}
	adminUserID := st.User.ID

	// 8. Closed registration: unrecognized GitHub user is rejected with 403 registration_closed.
	rec = doReq(e.handler, http.MethodPost, "/auth/login/github", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("start github login: %d %s", rec.Code, rec.Body.String())
	}
	ghFlow := findCookie(rec, e.handler.FlowCookieName())
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	ghURL, _ := url.Parse(startResp.AuthURL)
	rec = doReq(e.handler, http.MethodGet, "/auth/callback/github?state="+url.QueryEscape(ghURL.Query().Get("state"))+"&code=gh-closed", nil, "", ghFlow)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "registration_closed") {
		t.Fatalf("expected 403 registration_closed, got %d %s", rec.Code, rec.Body.String())
	}

	// 9. Admin creates a member invite; Bob redeems it via form-encoded POST /auth/login/github.
	rec = doReq(e.handler, http.MethodPost, "/auth/admin/invites", []byte(`{"role":"member","note":"bob"}`), "application/json", adminCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", rec.Code, rec.Body.String())
	}
	var invResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &invResp)

	form := url.Values{"inviteCode": {invResp.Token}}
	rec = doReq(e.handler, http.MethodPost, "/auth/login/github", []byte(form.Encode()), "application/x-www-form-urlencoded")
	if rec.Code != http.StatusOK {
		t.Fatalf("start invite login: %d %s", rec.Code, rec.Body.String())
	}
	invFlow := findCookie(rec, e.handler.FlowCookieName())
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	ghURL, _ = url.Parse(startResp.AuthURL)
	cbRec = doReq(e.handler, http.MethodGet, "/auth/callback/github?state="+url.QueryEscape(ghURL.Query().Get("state"))+"&code=gh-invite", nil, "", invFlow)
	if cbRec.Code != http.StatusSeeOther {
		t.Fatalf("invite callback: %d %s", cbRec.Code, cbRec.Body.String())
	}
	memberCookie := findCookie(cbRec, e.handler.CookieName())
	if memberCookie == nil || memberCookie.Value == "" {
		t.Fatal("expected member session cookie")
	}

	// 10. Admin role enforcement: unauthenticated -> 401, member -> 403, admin -> 200.
	if r := doReq(e.handler, http.MethodGet, "/auth/admin/users", nil, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated admin route, got %d", r.Code)
	}
	if r := doReq(e.handler, http.MethodGet, "/auth/admin/users", nil, "", memberCookie); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member on admin route, got %d", r.Code)
	}
	if r := doReq(e.handler, http.MethodPost, "/auth/admin/invites", []byte(`{"role":"member"}`), "application/json", memberCookie); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member creating invite, got %d", r.Code)
	}
	rec = doReq(e.handler, http.MethodGet, "/auth/admin/users", nil, "", adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin list users: %d %s", rec.Code, rec.Body.String())
	}
	var listUsersResp struct {
		Users []struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"users"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listUsersResp)
	if len(listUsersResp.Users) != 2 {
		t.Fatalf("expected 2 users, got %+v", listUsersResp.Users)
	}

	// 11. Allowlist admission: admin adds Carol's OIDC subject; Carol signs in cleanly.
	rec = doReq(e.handler, http.MethodPost, "/auth/admin/allowlist",
		[]byte(`{"providerId":"oidc","subject":"oidc-carol-2","role":"member","note":"carol"}`),
		"application/json", adminCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add allowlist: %d %s", rec.Code, rec.Body.String())
	}
	e.oidc.setUser("oidc-carol-2", "Carol", "carol", "carol@example.com")
	rec = doReq(e.handler, http.MethodPost, "/auth/login/oidc", []byte(`{}`), "application/json")
	carolFlow := findCookie(rec, e.handler.FlowCookieName())
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	carolState := e.oidc.authorize(t, startResp.AuthURL, "oidc-carol-code")
	cbRec = doReq(e.handler, http.MethodGet, "/auth/callback/oidc?state="+url.QueryEscape(carolState)+"&code=oidc-carol-code", nil, "", carolFlow)
	if cbRec.Code != http.StatusSeeOther || findCookie(cbRec, e.handler.CookieName()) == nil {
		t.Fatalf("carol allowlist login failed: %d %s", cbRec.Code, cbRec.Body.String())
	}

	// 12. Provider linking & self-service identity viewing/unlinking.
	if r := doReq(e.handler, http.MethodPost, "/auth/login/github", []byte(`{"link":true}`), "application/json"); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated link start, got %d", r.Code)
	}
	e.github.setUser(777888, "alice-gh", "Alice GH", "alice-gh@example.com")
	rec = doReq(e.handler, http.MethodPost, "/auth/login/github", []byte(`{"link":true}`), "application/json", adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("start link: %d %s", rec.Code, rec.Body.String())
	}
	linkFlow := findCookie(rec, e.handler.FlowCookieName())
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	ghURL, _ = url.Parse(startResp.AuthURL)
	cbRec = doReq(e.handler, http.MethodGet, "/auth/callback/github?state="+url.QueryEscape(ghURL.Query().Get("state"))+"&code=gh-link", nil, "", linkFlow)
	if cbRec.Code != http.StatusSeeOther {
		t.Fatalf("link callback: %d %s", cbRec.Code, cbRec.Body.String())
	}

	rec = doReq(e.handler, http.MethodGet, "/auth/me/identities", nil, "", adminCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"777888"`) || !strings.Contains(rec.Body.String(), `"oidc-alice-1"`) {
		t.Fatalf("my identities: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(e.handler, http.MethodPost, "/auth/me/identities/unlink",
		[]byte(`{"providerId":"github","subject":"777888"}`), "application/json", adminCookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unlink identity: %d %s", rec.Code, rec.Body.String())
	}
	// Last identity guard returns 409.
	rec = doReq(e.handler, http.MethodPost, "/auth/me/identities/unlink",
		[]byte(`{"providerId":"oidc","subject":"oidc-alice-1"}`), "application/json", adminCookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 unlinking last identity, got %d %s", rec.Code, rec.Body.String())
	}

	// 13. Admin user management: get, role update, disable, enable, session list/revoke.
	var bobID string
	for _, u := range listUsersResp.Users {
		if u.ID != adminUserID {
			bobID = u.ID
		}
	}
	if r := doReq(e.handler, http.MethodGet, "/auth/admin/users/"+bobID, nil, "", adminCookie); r.Code != http.StatusOK {
		t.Fatalf("admin get user: %d", r.Code)
	}
	if r := doReq(e.handler, http.MethodPatch, "/auth/admin/users/"+bobID+"/role", []byte(`{"role":"admin"}`), "application/json", adminCookie); r.Code != http.StatusOK {
		t.Fatalf("admin update role: %d %s", r.Code, r.Body.String())
	}
	if r := doReq(e.handler, http.MethodPost, "/auth/admin/users/"+bobID+"/disable", nil, "", adminCookie); r.Code != http.StatusOK {
		t.Fatalf("admin disable user: %d %s", r.Code, r.Body.String())
	}
	// Disabled user's session is immediately rejected.
	if r := doReq(e.handler, http.MethodGet, "/auth/me/identities", nil, "", memberCookie); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for disabled user session, got %d", r.Code)
	}
	if r := doReq(e.handler, http.MethodPost, "/auth/admin/users/"+bobID+"/enable", nil, "", adminCookie); r.Code != http.StatusOK {
		t.Fatalf("admin enable user: %d", r.Code)
	}

	// 14. Logout revokes session in SQLite and expires cookie (Max-Age=0).
	logoutRec := doReq(e.handler, http.MethodPost, "/auth/logout", nil, "", adminCookie)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", logoutRec.Code, logoutRec.Body.String())
	}
	setCookieHeader := strings.Join(logoutRec.Header().Values("Set-Cookie"), "; ")
	if !strings.Contains(setCookieHeader, "Max-Age=0") {
		t.Fatalf("expected Max-Age=0 on logout cookie, got %q", setCookieHeader)
	}
	if r := doReq(e.handler, http.MethodGet, "/auth/me/identities", nil, "", adminCookie); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", r.Code)
	}
}

func doReqWithAccept(
	h http.Handler,
	method, target, accept string,
	cookies ...*http.Cookie,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBrowserCallbackErrorsRedirectWithAuthError(t *testing.T) {
	e := setupEnv(t, "https://app.example.com", authhttp.CookieSecureAuto)
	browserAccept := "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	// Bootstrap an initial admin so subsequent unrecognized logins hit closed registration.
	bootBody, _ := json.Marshal(map[string]any{"bootstrapCode": e.bootstrap})
	rec := doReq(e.handler, http.MethodPost, "/auth/login/oidc", bootBody, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("start bootstrap: %d %s", rec.Code, rec.Body.String())
	}
	bootFlow := findCookie(rec, e.handler.FlowCookieName())
	var startResp struct {
		AuthURL string `json:"authUrl"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	bootState := e.oidc.authorize(t, startResp.AuthURL, "oidc-boot-code")
	cbRec := doReq(e.handler, http.MethodGet, "/auth/callback/oidc?state="+url.QueryEscape(bootState)+"&code=oidc-boot-code", nil, "", bootFlow)
	if cbRec.Code != http.StatusSeeOther {
		t.Fatalf("complete bootstrap: %d %s", cbRec.Code, cbRec.Body.String())
	}

	// Browser navigation receiving closed registration redirects cleanly with ?authError=registration_closed.
	rec = doReq(e.handler, http.MethodPost, "/auth/login/github", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("start github login: %d %s", rec.Code, rec.Body.String())
	}
	ghFlow := findCookie(rec, e.handler.FlowCookieName())
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	ghURL, _ := url.Parse(startResp.AuthURL)
	state := ghURL.Query().Get("state")

	// Missing flow cookie redirects with invalid_flow_cookie without clearing any cookie or consuming the flow.
	csrfRec := doReqWithAccept(e.handler, http.MethodGet, "/auth/callback/github?state="+url.QueryEscape(state)+"&code=gh-closed", browserAccept)
	if csrfRec.Code != http.StatusSeeOther || csrfRec.Header().Get("Location") != "https://app.example.com/?authError=invalid_flow_cookie" {
		t.Fatalf("expected 303 invalid_flow_cookie redirect, got %d location=%q", csrfRec.Code, csrfRec.Header().Get("Location"))
	}
	if findCookie(csrfRec, e.handler.FlowCookieName()) != nil {
		t.Fatal("invalid_flow_cookie must not clear an existing flow cookie")
	}

	// Valid flow cookie hits registration_closed, clears the flow cookie, and redirects with ?authError=registration_closed.
	closedRec := doReqWithAccept(e.handler, http.MethodGet, "/auth/callback/github?state="+url.QueryEscape(state)+"&code=gh-closed", browserAccept, ghFlow)
	if closedRec.Code != http.StatusSeeOther || closedRec.Header().Get("Location") != "https://app.example.com/?authError=registration_closed" {
		t.Fatalf("expected 303 registration_closed redirect, got %d location=%q", closedRec.Code, closedRec.Header().Get("Location"))
	}
	if cleared := findCookie(closedRec, e.handler.FlowCookieName()); cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("expected cleared flow cookie on registration_closed, got %+v", cleared)
	}
	if findCookie(closedRec, e.handler.CookieName()) != nil {
		t.Fatal("must not set session cookie on callback failure")
	}

	// Provider-supplied ?error=... redirects with fixed provider_error without echoing error_description.
	provRec := doReqWithAccept(e.handler, http.MethodGet, "/auth/callback/github?error=access_denied&error_description=sensitive-text", browserAccept)
	if provRec.Code != http.StatusSeeOther || provRec.Header().Get("Location") != "https://app.example.com/?authError=provider_error" {
		t.Fatalf("expected 303 provider_error redirect, got %d location=%q", provRec.Code, provRec.Header().Get("Location"))
	}

	// Missing state/code redirects with invalid_callback.
	missingRec := doReqWithAccept(e.handler, http.MethodGet, "/auth/callback/github?state=only-state", browserAccept)
	if missingRec.Code != http.StatusSeeOther || missingRec.Header().Get("Location") != "https://app.example.com/?authError=invalid_callback" {
		t.Fatalf("expected 303 invalid_callback redirect, got %d location=%q", missingRec.Code, missingRec.Header().Get("Location"))
	}

	// Non-HTML callers (curl */*, JSON, or text/html;q=0) continue to receive JSON error responses.
	for _, accept := range []string{"", "*/*", "application/json", "text/html;q=0", "text/html; q=0.0"} {
		apiRec := doReqWithAccept(e.handler, http.MethodGet, "/auth/callback/github?error=access_denied", accept)
		if apiRec.Code != http.StatusBadRequest || !strings.Contains(apiRec.Body.String(), `"provider_error"`) {
			t.Fatalf("accept=%q: expected 400 provider_error JSON, got %d %s", accept, apiRec.Code, apiRec.Body.String())
		}
	}
}
