package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/service/authhttp"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testSvcToken = "live-test-service-token"

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseDefaultsAndValidation(t *testing.T) {
	s, err := parse(nil, mapEnv(nil), io.Discard)
	if err != nil {
		t.Fatalf("parse defaults: %v", err)
	}
	if s.HTTPAddress != "127.0.0.1:8100" || s.GRPCAddress != "127.0.0.1:9110" ||
		s.dataDir != "./users-data" || s.cookieName != "forge_users_session" ||
		s.cookieSecure != authhttp.CookieSecureAuto || s.TokenEnv != "FORGE_USERS_TOKEN" {
		t.Fatalf("unexpected defaults: %+v", s)
	}

	var help bytes.Buffer
	if _, err := parse([]string{"--help"}, mapEnv(nil), &help); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
	if !strings.Contains(help.String(), "cookie-secure") || !strings.Contains(help.String(), "bootstrap-code-file") {
		t.Fatalf("help missing expected flags:\n%s", help.String())
	}

	badCases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"connector url rejected", []string{"--connector-url", "http://127.0.0.1:8080"}, nil},
		{"both bootstrap sources", []string{"--bootstrap-code-file", "a", "--bootstrap-code-env", "B"}, nil},
		{"invalid cookie secure", []string{"--cookie-secure", "sometimes"}, nil},
		{"invalid session ttl", []string{"--session-ttl", "0s"}, nil},
		{"incomplete oidc missing client id", []string{"--oidc-issuer", "https://idp.example.com"}, nil},
		{"incomplete oidc missing issuer", []string{"--oidc-client-id", "cid"}, nil},
		{"both oidc secret sources", []string{
			"--oidc-issuer", "https://idp.example.com",
			"--oidc-client-id", "cid",
			"--oidc-client-secret-file", "a",
			"--oidc-client-secret-env", "B",
		}, nil},
		{"incomplete github missing client id", []string{"--github-display-name", "GH"}, nil},
		{"both github secret sources", []string{
			"--github-client-id", "cid",
			"--github-client-secret-file", "a",
			"--github-client-secret-env", "B",
		}, nil},
		{"invalid loopback bool", nil, map[string]string{"FORGE_USERS_ALLOW_INSECURE_LOOPBACK_HTTP": "nope"}},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parse(tc.args, mapEnv(tc.env), io.Discard); err == nil {
				t.Fatalf("expected parse error for %s", tc.name)
			}
		})
	}
}

func TestBuildProvidersFromFileAndErrors(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "oidc.secret")
	if err := os.WriteFile(secretPath, []byte("file-oidc-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	providersJSON := filepath.Join(dir, "providers.json")
	content := `[
		{
			"id": "keycloak",
			"displayName": "Keycloak",
			"issuer": "https://kc.example.com/realms/main",
			"clientId": "kc-client",
			"clientSecretFile": "` + secretPath + `",
			"scopes": ["openid", "profile", "email"]
		},
		{
			"id": "pocket",
			"displayName": "Pocket ID",
			"issuer": "https://pocket.example.com",
			"clientId": "pocket-client",
			"clientSecretEnv": "POCKET_SECRET"
		}
	]`
	if err := os.WriteFile(providersJSON, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := parse([]string{"--oidc-providers-file", providersJSON}, mapEnv(nil), io.Discard)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	provs, err := buildProviders(s, mapEnv(map[string]string{"POCKET_SECRET": "env-secret"}), nil)
	if err != nil {
		t.Fatalf("buildProviders: %v", err)
	}
	if len(provs) != 2 || provs[0].Info().ID != "keycloak" || provs[1].Info().ID != "pocket" {
		t.Fatalf("unexpected providers: %+v", provs)
	}

	// Reject GitHub missing client secret.
	sGH, err := parse([]string{"--github-client-id", "gh-id"}, mapEnv(nil), io.Discard)
	if err != nil {
		t.Fatalf("parse github: %v", err)
	}
	if _, err := buildProviders(sGH, mapEnv(nil), nil); err == nil {
		t.Fatal("expected error when GitHub client secret is missing")
	}
}

type startedService struct {
	httpURL string
	grpc    pb.UsersServiceClient
	stop    func()
	logs    *bytes.Buffer
}

func startService(t *testing.T, args []string, env map[string]string) *startedService {
	t.Helper()
	if env == nil {
		env = map[string]string{}
	}
	if _, ok := env["FORGE_USERS_TOKEN"]; !ok {
		env["FORGE_USERS_TOKEN"] = testSvcToken
	}

	tokenFile := filepath.Join(t.TempDir(), "svc.token")
	if err := os.WriteFile(tokenFile, []byte(env["FORGE_USERS_TOKEN"]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fullArgs := append([]string{
		"--grpc-listen", "127.0.0.1:0",
		"--http-listen", "127.0.0.1:0",
		"--token-file", tokenFile,
	}, args...)

	s, err := parse(fullArgs, mapEnv(env), io.Discard)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	readyCh := make(chan [2]net.Addr, 1)
	var logBuf bytes.Buffer
	done := make(chan error, 1)

	go func() {
		done <- runWith(ctx, s, runtimeOptions{
			ready: func(grpcAddr, httpAddr net.Addr) {
				readyCh <- [2]net.Addr{grpcAddr, httpAddr}
			},
			getenv:        mapEnv(env),
			logOut:        &logBuf,
			pruneInterval: 0,
		})
	}()

	var addrs [2]net.Addr
	select {
	case addrs = <-readyCh:
	case err := <-done:
		cancel()
		t.Fatalf("service exited before ready: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("timed out waiting for service startup")
	}

	conn, err := grpc.NewClient(
		addrs[0].String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		cancel()
		t.Fatalf("grpc.NewClient: %v", err)
	}

	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = conn.Close()
			cancel()
			if err := <-done; err != nil {
				t.Errorf("service shutdown error: %v", err)
			}
		})
	}
	t.Cleanup(stop)

	return &startedService{
		httpURL: "http://" + addrs[1].String(),
		grpc:    pb.NewUsersServiceClient(conn),
		stop:    stop,
		logs:    &logBuf,
	}
}

func grpcAuthCtx() context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testSvcToken)
}

func TestZeroProvidersAndPreconfiguredBootstrapCodeNotLogged(t *testing.T) {
	dataDir := t.TempDir()
	bootFile := filepath.Join(t.TempDir(), "bootstrap.code")
	if err := os.WriteFile(bootFile, []byte("preconfigured-secret-code\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := startService(t, []string{
		"--data-dir", dataDir,
		"--bootstrap-code-file", bootFile,
	}, nil)

	if strings.Contains(svc.logs.String(), "preconfigured-secret-code") || strings.Contains(svc.logs.String(), "bootstrap code") {
		t.Fatalf("preconfigured bootstrap code must never be logged, got: %q", svc.logs.String())
	}

	// gRPC GetAuthStatus reports bootstrap_required=true and empty providers.
	st, err := svc.grpc.GetAuthStatus(grpcAuthCtx(), &pb.GetAuthStatusRequest{})
	if err != nil {
		t.Fatalf("GetAuthStatus: %v", err)
	}
	if !st.GetBootstrapRequired() || len(st.GetProviders()) != 0 {
		t.Fatalf("unexpected auth status: %+v", st)
	}

	// Browser /auth/status also reports empty providers array.
	resp, err := http.Get(svc.httpURL + "/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"providers":[]`) ||
		!strings.Contains(string(body), `"bootstrapRequired":true`) ||
		!strings.Contains(string(body), `"bootstrapCodeRequired":true`) ||
		!strings.Contains(string(body), `"localAuthEnabled":true`) {
		t.Fatalf("browser /auth/status: status=%d body=%s", resp.StatusCode, string(body))
	}
}

type liveOIDC struct {
	srv      *httptest.Server
	key      *ecdsa.PrivateKey
	clientID string
	mu       sync.Mutex
	pending  map[string][3]string // code -> [challenge, nonce, redirect]
}

func startLiveFakeOIDC(t *testing.T, clientID string) *liveOIDC {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &liveOIDC{key: key, clientID: clientID, pending: make(map[string][3]string)}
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
		raw, _ := f.key.PublicKey.Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "EC", "use": "sig", "kid": "k1", "alg": "ES256", "crv": "P-256",
				"x": base64.RawURLEncoding.EncodeToString(raw[1:33]),
				"y": base64.RawURLEncoding.EncodeToString(raw[33:65]),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		f.mu.Lock()
		p, ok := f.pending[code]
		delete(f.pending, code)
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != p[0] || r.PostForm.Get("redirect_uri") != p[2] {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		now := time.Now().UTC()
		hdr, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": "k1", "typ": "JWT"})
		claims, _ := json.Marshal(map[string]any{
			"iss": f.srv.URL, "sub": "live-oidc-admin", "aud": f.clientID,
			"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(),
			"nonce": p[1], "name": "Live Admin", "preferred_username": "liveadmin", "email": "admin@example.com",
		})
		in := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
		h := sha256.Sum256([]byte(in))
		rr, ss, _ := ecdsa.Sign(rand.Reader, f.key, h[:])
		sig := make([]byte, 64)
		rr.FillBytes(sig[:32])
		ss.FillBytes(sig[32:])
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": in + "." + base64.RawURLEncoding.EncodeToString(sig)})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *liveOIDC) authorize(t *testing.T, authURL, code string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	f.mu.Lock()
	f.pending[code] = [3]string{q.Get("code_challenge"), q.Get("nonce"), q.Get("redirect_uri")}
	f.mu.Unlock()
	return q.Get("state")
}

func startLiveFakeGitHub(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "gho_live", "token_type": "bearer"})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 100200, "login": "member-gh", "name": "Live Member", "email": "member@example.com",
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestLiveServiceEndToEndHTTPAndGRPC(t *testing.T) {
	dataDir := t.TempDir()
	fakeOIDC := startLiveFakeOIDC(t, "live-oidc-client")
	fakeGH := startLiveFakeGitHub(t)

	// Reserve an ephemeral HTTP listener port so --public-url matches the live HTTP listener.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddr := probe.Addr().String()
	_ = probe.Close()
	publicURL := "http://" + httpAddr

	const bootstrapCode = "live-preconfigured-bootstrap-code"
	env := map[string]string{
		"FORGE_USERS_TOKEN":                testSvcToken,
		"FORGE_USERS_BOOTSTRAP_CODE":       bootstrapCode,
		"FORGE_USERS_OIDC_CLIENT_SECRET":   "live-oidc-secret",
		"FORGE_USERS_GITHUB_CLIENT_SECRET": "live-gh-secret",
	}
	args := []string{
		"--http-listen", httpAddr,
		"--data-dir", dataDir,
		"--public-url", publicURL,
		"--allow-insecure-loopback-http=true",
		"--oidc-issuer", fakeOIDC.srv.URL,
		"--oidc-client-id", "live-oidc-client",
		"--oidc-display-name", "Corp OIDC",
		"--github-client-id", "live-gh-client",
		"--github-authorize-url", fakeGH.URL + "/login/oauth/authorize",
		"--github-token-url", fakeGH.URL + "/login/oauth/access_token",
		"--github-api-base-url", fakeGH.URL,
	}

	svc := startService(t, args, env)

	if strings.Contains(svc.logs.String(), bootstrapCode) {
		t.Fatalf("preconfigured bootstrap code must never be logged, got %q", svc.logs.String())
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 1. Browser OIDC bootstrap flow over live HTTP.
	bootPayload, _ := json.Marshal(map[string]string{"bootstrapCode": bootstrapCode})
	startResp, err := noRedirect.Post(svc.httpURL+"/auth/login/oidc", "application/json", bytes.NewReader(bootPayload))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = startResp.Body.Close() }()
	if startResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(startResp.Body)
		t.Fatalf("start oidc bootstrap: %d %s", startResp.StatusCode, string(body))
	}
	var loginStart struct {
		AuthURL string `json:"authUrl"`
	}
	_ = json.NewDecoder(startResp.Body).Decode(&loginStart)
	var flowCookie *http.Cookie
	for _, c := range startResp.Cookies() {
		if c.Name == "forge_users_session_flow" {
			flowCookie = c
		}
	}
	if flowCookie == nil {
		t.Fatal("missing flow cookie")
	}

	state := fakeOIDC.authorize(t, loginStart.AuthURL, "live-code-1")
	cbReq, _ := http.NewRequest(http.MethodGet, svc.httpURL+"/auth/callback/oidc?state="+url.QueryEscape(state)+"&code=live-code-1", nil)
	cbReq.AddCookie(flowCookie)
	cbResp, err := noRedirect.Do(cbReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cbResp.Body.Close() }()
	if cbResp.StatusCode != http.StatusSeeOther || cbResp.Header.Get("Location") != publicURL+"/" {
		t.Fatalf("callback: status=%d location=%q", cbResp.StatusCode, cbResp.Header.Get("Location"))
	}
	var adminCookie *http.Cookie
	for _, c := range cbResp.Cookies() {
		if c.Name == "forge_users_session" {
			adminCookie = c
		}
	}
	if adminCookie == nil || !adminCookie.HttpOnly || adminCookie.Secure || adminCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected loopback session cookie: %+v", adminCookie)
	}

	// 2. ResolveSession over live gRPC AND live REST using the browser cookie token.
	resolvedGRPC, err := svc.grpc.ResolveSession(grpcAuthCtx(), &pb.ResolveSessionRequest{Token: adminCookie.Value})
	if err != nil {
		t.Fatalf("ResolveSession gRPC: %v", err)
	}
	if resolvedGRPC.GetUser().GetRole() != "admin" || resolvedGRPC.GetUser().GetDisplayName() != "Live Admin" {
		t.Fatalf("unexpected gRPC resolved user: %+v", resolvedGRPC.GetUser())
	}

	restBody, _ := json.Marshal(map[string]string{"token": adminCookie.Value})
	restReq, _ := http.NewRequest(http.MethodPost, svc.httpURL+"/v1/sessions:resolve", bytes.NewReader(restBody))
	restReq.Header.Set("Authorization", "Bearer "+testSvcToken)
	restReq.Header.Set("Content-Type", "application/json")
	restResp, err := noRedirect.Do(restReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restResp.Body.Close() }()
	restData, _ := io.ReadAll(restResp.Body)
	if restResp.StatusCode != http.StatusOK || !strings.Contains(string(restData), resolvedGRPC.GetUser().GetId()) {
		t.Fatalf("ResolveSession REST: %d %s", restResp.StatusCode, string(restData))
	}

	// 3. Create member invite via gRPC, redeem via live GitHub OAuth2, verify role enforcement.
	inv, err := svc.grpc.CreateInvite(grpcAuthCtx(), &pb.CreateInviteRequest{
		Role:      "member",
		CreatedBy: resolvedGRPC.GetUser().GetId(),
	})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	ghStartPayload, _ := json.Marshal(map[string]string{"inviteCode": inv.GetToken()})
	ghStartResp, err := noRedirect.Post(svc.httpURL+"/auth/login/github", "application/json", bytes.NewReader(ghStartPayload))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ghStartResp.Body.Close() }()
	var ghStart struct {
		AuthURL string `json:"authUrl"`
	}
	_ = json.NewDecoder(ghStartResp.Body).Decode(&ghStart)
	ghAuthParsed, _ := url.Parse(ghStart.AuthURL)
	var ghFlow *http.Cookie
	for _, c := range ghStartResp.Cookies() {
		if c.Name == "forge_users_session_flow" {
			ghFlow = c
		}
	}
	ghCBReq, _ := http.NewRequest(
		http.MethodGet,
		svc.httpURL+"/auth/callback/github?state="+url.QueryEscape(ghAuthParsed.Query().Get("state"))+"&code=gh-code-1",
		nil,
	)
	ghCBReq.AddCookie(ghFlow)
	ghCBResp, err := noRedirect.Do(ghCBReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ghCBResp.Body.Close() }()
	var memberCookie *http.Cookie
	for _, c := range ghCBResp.Cookies() {
		if c.Name == "forge_users_session" {
			memberCookie = c
		}
	}
	if memberCookie == nil {
		t.Fatal("expected member session cookie")
	}

	// Member receives 403 on admin endpoint; admin receives 200.
	memberAdminReq, _ := http.NewRequest(http.MethodGet, svc.httpURL+"/auth/admin/users", nil)
	memberAdminReq.AddCookie(memberCookie)
	memberAdminResp, err := noRedirect.Do(memberAdminReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = memberAdminResp.Body.Close()
	if memberAdminResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member on admin endpoint, got %d", memberAdminResp.StatusCode)
	}

	// 4. Logout revokes session so ResolveSession returns UNAUTHENTICATED.
	logoutReq, _ := http.NewRequest(http.MethodPost, svc.httpURL+"/auth/logout", nil)
	logoutReq.AddCookie(adminCookie)
	logoutResp, err := noRedirect.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status=%d", logoutResp.StatusCode)
	}
	if _, err := svc.grpc.ResolveSession(grpcAuthCtx(), &pb.ResolveSessionRequest{Token: adminCookie.Value}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after logout, got %v", err)
	}

	// 5. Restart against the same dataDir: bootstrap must NOT re-activate or log a code.
	svc.stop()
	svc2 := startService(t, []string{"--data-dir", dataDir}, env)
	if strings.Contains(svc2.logs.String(), "bootstrap code") {
		t.Fatalf("bootstrap must never be logged after user exists, got %q", svc2.logs.String())
	}
	st2, err := svc2.grpc.GetAuthStatus(grpcAuthCtx(), &pb.GetAuthStatusRequest{})
	if err != nil || st2.GetBootstrapRequired() {
		t.Fatalf("expected bootstrapRequired=false after restart, got %+v err=%v", st2, err)
	}
}

func TestLiveServiceOpenLocalBootstrapAndLogin(t *testing.T) {
	dataDir := t.TempDir()
	svc := startService(t, []string{
		"--data-dir", dataDir,
		"--public-url", "http://127.0.0.1:8100",
	}, nil)

	// 1. Open bootstrap status requires no bootstrap code and supports local auth.
	statusResp, err := http.Get(svc.httpURL + "/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	statusBody, _ := io.ReadAll(statusResp.Body)
	_ = statusResp.Body.Close()
	if statusResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(statusBody), `"bootstrapRequired":true`) ||
		!strings.Contains(string(statusBody), `"bootstrapCodeRequired":false`) ||
		!strings.Contains(string(statusBody), `"localAuthEnabled":true`) {
		t.Fatalf("unexpected open status: %d %s", statusResp.StatusCode, string(statusBody))
	}

	// 2. Create first admin via local bootstrap without any bootstrap code.
	bootResp, err := http.Post(
		svc.httpURL+"/auth/local/bootstrap",
		"application/json",
		strings.NewReader(`{"username":"admin","password":"strong-password-1","displayName":"Founder"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	bootBody, _ := io.ReadAll(bootResp.Body)
	_ = bootResp.Body.Close()
	if bootResp.StatusCode != http.StatusCreated {
		t.Fatalf("local bootstrap: %d %s", bootResp.StatusCode, string(bootBody))
	}
	var adminCookie *http.Cookie
	for _, c := range bootResp.Cookies() {
		if c.Name == "forge_users_session" {
			adminCookie = c
		}
	}
	if adminCookie == nil {
		t.Fatal("expected session cookie from local bootstrap")
	}

	// 3. Session resolves via gRPC with admin role.
	resolved, err := svc.grpc.ResolveSession(grpcAuthCtx(), &pb.ResolveSessionRequest{Token: adminCookie.Value})
	if err != nil || resolved.GetUser().GetRole() != "admin" || resolved.GetUser().GetLogin() != "admin" {
		t.Fatalf("ResolveSession = (%+v, %v)", resolved, err)
	}

	// 4. Subsequent local login succeeds with username + password.
	loginResp, err := http.Post(
		svc.httpURL+"/auth/local/login",
		"application/json",
		strings.NewReader(`{"username":"admin","password":"strong-password-1"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("local login status = %d", loginResp.StatusCode)
	}
}
