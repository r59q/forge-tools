// Command fake_providers runs a disposable local fake OIDC and GitHub OAuth2
// HTTP server for offline forge-users integration tests. It uses only the Go
// standard library and makes no external network calls.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type oidcPersona struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

type githubPersona struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type oidcCode struct {
	challenge   string
	nonce       string
	redirectURI string
	persona     oidcPersona
}

type fakeProviders struct {
	baseURL  string
	clientID string
	key      *ecdsa.PrivateKey

	mu            sync.Mutex
	oidcPersona   oidcPersona
	githubPersona githubPersona
	oidcCodes     map[string]oidcCode
	ghCodes       map[string]githubPersona
	ghTokens      map[string]githubPersona
}

func main() {
	var (
		listen   string
		urlFile  string
		clientID string
	)
	flag.StringVar(&listen, "listen", "127.0.0.1:0", "loopback address to listen on")
	flag.StringVar(&urlFile, "url-file", "", "optional file to write the listening base URL")
	flag.StringVar(&clientID, "oidc-client-id", "fake-oidc-client", "expected OIDC client ID")
	flag.Parse()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatalf("generate key: %v", err)
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}

	fp := &fakeProviders{
		baseURL:  "http://" + ln.Addr().String(),
		clientID: clientID,
		key:      key,
		oidcPersona: oidcPersona{
			Sub:      "oidc-admin-1",
			Name:     "Bootstrap Admin",
			Username: "bootadmin",
			Email:    "admin@example.test",
		},
		githubPersona: githubPersona{
			ID:    200101,
			Login: "invited-gh",
			Name:  "Invited Member",
			Email: "invited@example.test",
		},
		oidcCodes: map[string]oidcCode{},
		ghCodes:   map[string]githubPersona{},
		ghTokens:  map[string]githubPersona{},
	}

	srv := &http.Server{
		Handler:           fp.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if urlFile != "" {
		if err := os.WriteFile(urlFile, []byte(fp.baseURL+"\n"), 0o600); err != nil {
			log.Fatalf("write url-file: %v", err)
		}
	}
	fmt.Println("READY", fp.baseURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
}

func (f *fakeProviders) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /_control/oidc", f.handleSetOIDCPersona)
	mux.HandleFunc("POST /_control/github", f.handleSetGitHubPersona)

	mux.HandleFunc("GET /oidc/.well-known/openid-configuration", f.handleOIDCDiscovery)
	mux.HandleFunc("GET /oidc/jwks", f.handleOIDCJWKS)
	mux.HandleFunc("GET /oidc/authorize", f.handleOIDCAuthorize)
	mux.HandleFunc("POST /oidc/token", f.handleOIDCToken)

	mux.HandleFunc("GET /github/login/oauth/authorize", f.handleGitHubAuthorize)
	mux.HandleFunc("POST /github/login/oauth/access_token", f.handleGitHubToken)
	mux.HandleFunc("GET /github/user", f.handleGitHubUser)
	return mux
}

func (f *fakeProviders) handleSetOIDCPersona(w http.ResponseWriter, r *http.Request) {
	var p oidcPersona
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.Sub == "" {
		http.Error(w, "invalid persona", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.oidcPersona = p
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeProviders) handleSetGitHubPersona(w http.ResponseWriter, r *http.Request) {
	var p githubPersona
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.ID <= 0 || p.Login == "" {
		http.Error(w, "invalid persona", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.githubPersona = p
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeProviders) handleOIDCDiscovery(w http.ResponseWriter, _ *http.Request) {
	issuer := f.baseURL + "/oidc"
	writeJSON(w, map[string]any{
		"issuer":                 issuer,
		"authorization_endpoint": issuer + "/authorize",
		"token_endpoint":         issuer + "/token",
		"jwks_uri":               issuer + "/jwks",
	})
}

func (f *fakeProviders) handleOIDCJWKS(w http.ResponseWriter, _ *http.Request) {
	raw, err := f.key.PublicKey.Bytes()
	if err != nil {
		http.Error(w, "key encoding failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"keys": []map[string]any{{
			"kty": "EC", "use": "sig", "kid": "fake-k1", "alg": "ES256", "crv": "P-256",
			"x": base64.RawURLEncoding.EncodeToString(raw[1:33]),
			"y": base64.RawURLEncoding.EncodeToString(raw[33:65]),
		}},
	})
}

func (f *fakeProviders) handleOIDCAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	if redirectURI == "" || state == "" {
		http.Error(w, "missing redirect_uri or state", http.StatusBadRequest)
		return
	}
	code := randomHex(12)
	f.mu.Lock()
	f.oidcCodes[code] = oidcCode{
		challenge:   q.Get("code_challenge"),
		nonce:       q.Get("nonce"),
		redirectURI: redirectURI,
		persona:     f.oidcPersona,
	}
	f.mu.Unlock()

	target, err := appendQuery(redirectURI, map[string]string{"code": code, "state": state})
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (f *fakeProviders) handleOIDCToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	code := r.PostForm.Get("code")
	f.mu.Lock()
	entry, ok := f.oidcCodes[code]
	delete(f.oidcCodes, code)
	f.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != entry.challenge || r.PostForm.Get("redirect_uri") != entry.redirectURI {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}

	now := time.Now().UTC()
	hdr, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": "fake-k1", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":                f.baseURL + "/oidc",
		"sub":                entry.persona.Sub,
		"aud":                f.clientID,
		"exp":                now.Add(5 * time.Minute).Unix(),
		"iat":                now.Unix(),
		"nonce":              entry.nonce,
		"name":               entry.persona.Name,
		"preferred_username": entry.persona.Username,
		"email":              entry.persona.Email,
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	rr, ss, err := ecdsa.Sign(rand.Reader, f.key, digest[:])
	if err != nil {
		http.Error(w, "sign failed", http.StatusInternalServerError)
		return
	}
	sig := make([]byte, 64)
	rr.FillBytes(sig[:32])
	ss.FillBytes(sig[32:])
	idToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	writeJSON(w, map[string]any{"id_token": idToken, "token_type": "Bearer"})
}

func (f *fakeProviders) handleGitHubAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	if redirectURI == "" || state == "" {
		http.Error(w, "missing redirect_uri or state", http.StatusBadRequest)
		return
	}
	code := randomHex(12)
	f.mu.Lock()
	f.ghCodes[code] = f.githubPersona
	f.mu.Unlock()

	target, err := appendQuery(redirectURI, map[string]string{"code": code, "state": state})
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (f *fakeProviders) handleGitHubToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	code := r.PostForm.Get("code")
	f.mu.Lock()
	persona, ok := f.ghCodes[code]
	delete(f.ghCodes, code)
	token := "gho_" + randomHex(16)
	if ok {
		f.ghTokens[token] = persona
	}
	f.mu.Unlock()
	if !ok {
		http.Error(w, `{"error":"bad_verification_code"}`, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"access_token": token, "token_type": "bearer"})
}

func (f *fakeProviders) handleGitHubUser(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	persona, ok := f.ghTokens[token]
	f.mu.Unlock()
	if !ok {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		return
	}
	writeJSON(w, persona)
}

func appendQuery(rawURL string, params map[string]string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}
