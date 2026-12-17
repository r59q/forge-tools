package github_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/github"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

var _ users.Provider = (*github.Provider)(nil)

type fakeGitHubServer struct {
	srv          *httptest.Server
	mu           sync.Mutex
	tokenHandler func(w http.ResponseWriter, r *http.Request)
	userHandler  func(w http.ResponseWriter, r *http.Request)
}

func newFakeGitHubServer(t *testing.T) *fakeGitHubServer {
	t.Helper()
	f := &fakeGitHubServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		fn := f.tokenHandler
		f.mu.Unlock()
		if fn == nil {
			http.Error(w, "no token handler", http.StatusInternalServerError)
			return
		}
		fn(w, r)
	})
	mux.HandleFunc("/api/v3/user", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		fn := f.userHandler
		f.mu.Unlock()
		if fn == nil {
			http.Error(w, "no user handler", http.StatusInternalServerError)
			return
		}
		fn(w, r)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHubServer) Config() github.Config {
	return github.Config{
		ClientID:                  "gh-client-id",
		ClientSecret:              "gh-super-secret-value",
		AuthorizeURL:              f.srv.URL + "/login/oauth/authorize",
		TokenURL:                  f.srv.URL + "/login/oauth/access_token",
		APIBaseURL:                f.srv.URL + "/api/v3",
		AllowInsecureLoopbackHTTP: true,
		HTTPClient:                f.srv.Client(),
	}
}

func TestConfigValidationAndRedaction(t *testing.T) {
	cfg := github.Config{
		ClientID:     "gh-client",
		ClientSecret: "gh-secret-do-not-leak",
	}
	p, err := github.New(cfg)
	if err != nil {
		t.Fatalf("New(default) failed: %v", err)
	}
	if info := p.Info(); info.ID != "github" || info.DisplayName != "GitHub" || info.Kind != github.ProviderKind {
		t.Fatalf("unexpected Info: %+v", info)
	}

	if strings.Contains(fmt.Sprintf("%v %+v", cfg, cfg), cfg.ClientSecret) {
		t.Fatal("Config.Format leaked ClientSecret")
	}
	if strings.Contains(fmt.Sprintf("%v %+v", p, p), cfg.ClientSecret) {
		t.Fatal("Provider.Format leaked ClientSecret")
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("gh", "cfg", cfg, "provider", p)
	if strings.Contains(logBuf.String(), cfg.ClientSecret) {
		t.Fatalf("slog output leaked ClientSecret: %s", logBuf.String())
	}

	badConfigs := []struct {
		name string
		cfg  github.Config
	}{
		{name: "bad_id", cfg: github.Config{ID: "Bad ID", ClientID: "c", ClientSecret: "s"}},
		{name: "missing_client_id", cfg: github.Config{ClientSecret: "s"}},
		{name: "missing_client_secret", cfg: github.Config{ClientID: "c"}},
		{name: "http_without_opt_in", cfg: github.Config{ClientID: "c", ClientSecret: "s", TokenURL: "http://127.0.0.1:8080/token"}},
		{name: "http_non_loopback", cfg: github.Config{ClientID: "c", ClientSecret: "s", APIBaseURL: "http://ghe.example.com", AllowInsecureLoopbackHTTP: true}},
		{name: "api_with_query", cfg: github.Config{ClientID: "c", ClientSecret: "s", APIBaseURL: "https://api.github.com?x=1"}},
		{name: "negative_timeout", cfg: github.Config{ClientID: "c", ClientSecret: "s", HTTPTimeout: -time.Second}},
		{name: "negative_limit", cfg: github.Config{ClientID: "c", ClientSecret: "s", MaxResponseBytes: -1}},
	}
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := github.New(tc.cfg); !errors.Is(err, github.ErrInvalidConfig) {
				t.Fatalf("New(%s) = %v, want ErrInvalidConfig", tc.name, err)
			}
		})
	}
}

func TestGitHubAuthURLUsesMinimalScope(t *testing.T) {
	ctx := t.Context()
	fake := newFakeGitHubServer(t)
	p, err := github.New(fake.Config())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	authURL, err := p.AuthURL(ctx, users.AuthRequest{
		State:       "csrf-state-123",
		RedirectURI: "https://app.example.com/auth/github/callback",
	})
	if err != nil {
		t.Fatalf("AuthURL: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	q := parsed.Query()
	if q.Get("client_id") != "gh-client-id" || q.Get("state") != "csrf-state-123" ||
		q.Get("scope") != "read:user" || q.Get("redirect_uri") != "https://app.example.com/auth/github/callback" {
		t.Fatalf("unexpected AuthURL query: %v", q)
	}
	if strings.Contains(q.Get("scope"), "repo") {
		t.Fatalf("scope must never contain repository scopes: %q", q.Get("scope"))
	}

	// RedirectURI is optional for GitHub OAuth Apps.
	noRedirURL, err := p.AuthURL(ctx, users.AuthRequest{State: "state-only"})
	if err != nil {
		t.Fatalf("AuthURL(no redirect_uri): %v", err)
	}
	if strings.Contains(noRedirURL, "redirect_uri=") {
		t.Fatalf("unexpected redirect_uri in %q", noRedirURL)
	}

	if _, err := p.AuthURL(ctx, users.AuthRequest{}); !errors.Is(err, github.ErrInvalidConfig) {
		t.Fatalf("AuthURL(empty state) = %v, want ErrInvalidConfig", err)
	}
}

func TestGitHubExchangeAndNumericIDStabilityAcrossRenames(t *testing.T) {
	ctx := t.Context()
	fake := newFakeGitHubServer(t)

	const accessToken = "gho_super_secret_access_token_12345"
	fake.tokenHandler = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		_ = r.ParseForm()
		if r.PostForm.Get("client_id") != "gh-client-id" ||
			r.PostForm.Get("client_secret") != "gh-super-secret-value" ||
			r.PostForm.Get("code") == "" {
			http.Error(w, `{"error":"bad_verification_code"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": accessToken,
			"token_type":   "bearer",
			"scope":        "read:user",
		})
	}

	currentLogin := "octocat-old"
	currentName := ""
	currentEmail := "old@example.com"
	fake.userHandler = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+accessToken {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Use a 64-bit positive integer ID (> 2^32) to verify full int64 support.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    int64(4294967297),
			"login": currentLogin,
			"name":  currentName,
			"email": currentEmail,
		})
	}

	p, err := github.New(fake.Config())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	first, err := p.Exchange(ctx, users.ExchangeRequest{Code: "code-1"})
	if err != nil {
		t.Fatalf("first Exchange: %v", err)
	}
	if first.ProviderID != "github" || first.Subject != "4294967297" || first.Issuer != fake.srv.URL {
		t.Fatalf("unexpected identity key: %+v", first)
	}
	// When GitHub name is empty, DisplayName falls back to login.
	if first.DisplayName != "octocat-old" || first.Login != "octocat-old" || first.Email != "old@example.com" {
		t.Fatalf("unexpected profile metadata: %+v", first)
	}

	// Simulate user renaming their GitHub username, display name, and email.
	currentLogin = "octocat-renamed"
	currentName = "The Octocat"
	currentEmail = "new@example.com"

	second, err := p.Exchange(ctx, users.ExchangeRequest{Code: "code-2"})
	if err != nil {
		t.Fatalf("second Exchange: %v", err)
	}
	if second.Subject != first.Subject || second.Issuer != first.Issuer {
		t.Fatalf("subject/issuer drifted after rename: %+v vs %+v", second, first)
	}
	if second.DisplayName != "The Octocat" || second.Login != "octocat-renamed" || second.Email != "new@example.com" {
		t.Fatalf("updated profile metadata not reflected: %+v", second)
	}
}

func TestGitHubRejectsErrorsAndMalformedResponsesWithoutLeakingSecrets(t *testing.T) {
	ctx := t.Context()
	fake := newFakeGitHubServer(t)
	cfg := fake.Config()
	cfg.MaxResponseBytes = 512
	p, err := github.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const secretAccessToken = "gho_secret_token_never_leak"

	tokenErrCases := []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{name: "http200_oauth_error", status: http.StatusOK, body: `{"error":"bad_verification_code","error_description":"leaks ` + cfg.ClientSecret + `"}`, wantErr: github.ErrTokenExchange},
		{name: "http500_error", status: http.StatusInternalServerError, body: `{"error":"server_error"}`, wantErr: github.ErrTokenExchange},
		{name: "missing_access_token", status: http.StatusOK, body: `{"token_type":"bearer"}`, wantErr: github.ErrTokenExchange},
		{name: "unsupported_token_type", status: http.StatusOK, body: `{"access_token":"tok","token_type":"mac"}`, wantErr: github.ErrTokenExchange},
		{name: "malformed_json", status: http.StatusOK, body: `{not json`, wantErr: github.ErrTokenExchange},
		{name: "oversized_body", status: http.StatusOK, body: strings.Repeat("x", 1024), wantErr: github.ErrTokenExchange},
	}
	for _, tc := range tokenErrCases {
		t.Run("token/"+tc.name, func(t *testing.T) {
			fake.tokenHandler = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}
			_, err := p.Exchange(ctx, users.ExchangeRequest{Code: "secret-auth-code"})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			for _, secret := range []string{cfg.ClientSecret, "secret-auth-code"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaked secret %q: %v", secret, err)
				}
			}
		})
	}

	// Valid token exchange, malformed /user responses.
	fake.tokenHandler = func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": secretAccessToken, "token_type": "bearer"})
	}
	userErrCases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "http401", status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`},
		{name: "missing_id", status: http.StatusOK, body: `{"login":"octocat"}`},
		{name: "zero_id", status: http.StatusOK, body: `{"id":0,"login":"octocat"}`},
		{name: "negative_id", status: http.StatusOK, body: `{"id":-42,"login":"octocat"}`},
		{name: "string_id", status: http.StatusOK, body: `{"id":"12345","login":"octocat"}`},
		{name: "float_id", status: http.StatusOK, body: `{"id":12.5,"login":"octocat"}`},
		{name: "null_id", status: http.StatusOK, body: `{"id":null,"login":"octocat"}`},
		{name: "malformed_json", status: http.StatusOK, body: `{bad`},
	}
	for _, tc := range userErrCases {
		t.Run("user/"+tc.name, func(t *testing.T) {
			fake.userHandler = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}
			_, err := p.Exchange(ctx, users.ExchangeRequest{Code: "code-ok"})
			if !errors.Is(err, github.ErrUserLookup) {
				t.Fatalf("err = %v, want ErrUserLookup", err)
			}
			if strings.Contains(err.Error(), secretAccessToken) || strings.Contains(err.Error(), cfg.ClientSecret) {
				t.Fatalf("error leaked secret material: %v", err)
			}
		})
	}

	// Redirects from /user must be rejected so Bearer tokens are never forwarded.
	fake.userHandler = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://attacker.example/steal", http.StatusFound)
	}
	if _, err := p.Exchange(ctx, users.ExchangeRequest{Code: "code-ok"}); !errors.Is(err, github.ErrUserLookup) {
		t.Fatalf("user redirect err = %v, want ErrUserLookup", err)
	}
}
