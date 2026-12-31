package authhttp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
	"github.com/r59q/forge-tools/forge-users/service/authhttp"
)

func setupLocalEnv(t *testing.T, bootstrapCode string) (*users.Store, *authhttp.Handler) {
	t.Helper()
	clock := &testClock{now: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)}
	store, err := users.Open(context.Background(), users.Config{
		DataDir:            t.TempDir(),
		BootstrapCode:      bootstrapCode,
		PasswordIterations: 10_000,
		Now:                clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	h, err := authhttp.New(authhttp.Config{
		Store:        store,
		PublicURL:    "https://app.example.com",
		CookieSecure: authhttp.CookieSecureAuto,
		Now:          clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, h
}

func TestLocalAuthBootstrapLoginInviteAndSecurity(t *testing.T) {
	store, h := setupLocalEnv(t, "")

	// Status reports open bootstrap + localAuthEnabled=true.
	rec := doReq(h, http.MethodGet, "/auth/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Authenticated         bool `json:"authenticated"`
		BootstrapRequired     bool `json:"bootstrapRequired"`
		BootstrapCodeRequired bool `json:"bootstrapCodeRequired"`
		LocalAuthEnabled      bool `json:"localAuthEnabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Authenticated || !st.BootstrapRequired || st.BootstrapCodeRequired || !st.LocalAuthEnabled {
		t.Fatalf("unexpected open local status: %+v", st)
	}

	// Reject password in query string.
	rec = doReq(h, http.MethodPost, "/auth/local/bootstrap?password=secret", []byte(`{"username":"admin","password":"strong-password-1"}`), "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for secret in query, got %d", rec.Code)
	}

	// Reject cross-origin POST.
	crossReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/auth/local/bootstrap", strings.NewReader(`{"username":"admin","password":"strong-password-1"}`))
	crossReq.Header.Set("Content-Type", "application/json")
	crossReq.Header.Set("Origin", "https://evil.example.com")
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", crossRec.Code)
	}

	// Bootstrap admin without bootstrap code.
	rec = doReq(
		h,
		http.MethodPost,
		"/auth/local/bootstrap",
		[]byte(`{"username":"admin","password":"strong-password-1","displayName":"Local Admin"}`),
		"application/json",
	)
	if rec.Code != http.StatusCreated {
		t.Fatalf("local bootstrap: %d %s", rec.Code, rec.Body.String())
	}
	adminCookie := findCookie(rec, h.CookieName())
	if adminCookie == nil || !adminCookie.HttpOnly || !adminCookie.Secure {
		t.Fatalf("unexpected session cookie: %+v", adminCookie)
	}

	// Self-service identities reports hasLocalPassword=true.
	idRec := doReq(h, http.MethodGet, "/auth/me/identities", nil, "", adminCookie)
	if idRec.Code != http.StatusOK || !strings.Contains(idRec.Body.String(), `"hasLocalPassword":true`) {
		t.Fatalf("me identities: %d %s", idRec.Code, idRec.Body.String())
	}

	// Second bootstrap is rejected with 403 bootstrap_closed.
	rec = doReq(h, http.MethodPost, "/auth/local/bootstrap", []byte(`{"username":"other","password":"strong-password-2"}`), "application/json")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"bootstrap_closed"`) {
		t.Fatalf("second bootstrap: %d %s", rec.Code, rec.Body.String())
	}

	// Wrong password returns 401 invalid_credentials.
	rec = doReq(h, http.MethodPost, "/auth/local/login", []byte(`{"username":"admin","password":"wrong-password"}`), "application/json")
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"invalid_credentials"`) {
		t.Fatalf("bad login: %d %s", rec.Code, rec.Body.String())
	}

	// Valid login issues fresh session cookie.
	rec = doReq(h, http.MethodPost, "/auth/local/login", []byte(`{"username":"admin","password":"strong-password-1"}`), "application/json")
	if rec.Code != http.StatusOK || findCookie(rec, h.CookieName()) == nil {
		t.Fatalf("valid login: %d %s", rec.Code, rec.Body.String())
	}

	// Admin creates invite; member registers via /auth/local/register.
	invRec := doReq(h, http.MethodPost, "/auth/admin/invites", []byte(`{"role":"member","note":"dev"}`), "application/json", adminCookie)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", invRec.Code, invRec.Body.String())
	}
	var inv struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &inv)

	regPayload, _ := json.Marshal(map[string]string{
		"inviteCode":  inv.Token,
		"username":    "alice",
		"password":    "member-password-1",
		"displayName": "Alice",
	})
	regRec := doReq(h, http.MethodPost, "/auth/local/register", regPayload, "application/json")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("local register: %d %s", regRec.Code, regRec.Body.String())
	}
	memberCookie := findCookie(regRec, h.CookieName())
	if memberCookie == nil {
		t.Fatal("expected member session cookie")
	}

	// Member cannot access admin routes.
	if r := doReq(h, http.MethodGet, "/auth/admin/users", nil, "", memberCookie); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member on admin route, got %d", r.Code)
	}

	// Verify store holds both users.
	allUsers, err := store.ListUsers(context.Background())
	if err != nil || len(allUsers) != 2 {
		t.Fatalf("ListUsers = (%d, %v), want 2", len(allUsers), err)
	}
}

func TestLocalBootstrapCodeGatedOverHTTP(t *testing.T) {
	_, h := setupLocalEnv(t, "ops-fixed-code")

	rec := doReq(h, http.MethodPost, "/auth/local/bootstrap", []byte(`{"username":"admin","password":"strong-password-1"}`), "application/json")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"invalid_bootstrap_code"`) {
		t.Fatalf("missing code: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(
		h,
		http.MethodPost,
		"/auth/local/bootstrap",
		[]byte(`{"username":"admin","password":"strong-password-1","bootstrapCode":"ops-fixed-code"}`),
		"application/json",
	)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid code bootstrap: %d %s", rec.Code, rec.Body.String())
	}
}
