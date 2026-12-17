package users_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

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

type fakeProvider struct {
	info      users.ProviderInfo
	mu        sync.Mutex
	authURLFn func(context.Context, users.AuthRequest) (string, error)
	exchFn    func(context.Context, users.ExchangeRequest) (users.ExternalIdentity, error)
	byCode    map[string]users.ExternalIdentity
	lastAuth  users.AuthRequest
	lastExch  users.ExchangeRequest
	exchCalls int
}

func newFakeProvider(id, kind string) *fakeProvider {
	return &fakeProvider{
		info: users.ProviderInfo{
			ID:          id,
			DisplayName: "Fake " + id,
			Kind:        kind,
		},
		byCode: make(map[string]users.ExternalIdentity),
	}
}

func (p *fakeProvider) Info() users.ProviderInfo {
	return p.info
}

func (p *fakeProvider) SetCodeIdentity(code string, id users.ExternalIdentity) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byCode[code] = id
}

func (p *fakeProvider) AuthURL(ctx context.Context, req users.AuthRequest) (string, error) {
	p.mu.Lock()
	p.lastAuth = req
	fn := p.authURLFn
	p.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}
	v := url.Values{}
	v.Set("state", req.State)
	v.Set("code_challenge", req.CodeChallenge)
	v.Set("code_challenge_method", req.CodeChallengeMethod)
	v.Set("nonce", req.Nonce)
	v.Set("redirect_uri", req.RedirectURI)
	return "https://idp.example/" + p.info.ID + "/authorize?" + v.Encode(), nil
}

func (p *fakeProvider) Exchange(ctx context.Context, req users.ExchangeRequest) (users.ExternalIdentity, error) {
	p.mu.Lock()
	p.lastExch = req
	p.exchCalls++
	fn := p.exchFn
	id, ok := p.byCode[req.Code]
	p.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}
	if !ok {
		return users.ExternalIdentity{}, fmt.Errorf("unknown code %q", req.Code)
	}
	return id, nil
}

func (p *fakeProvider) ExchangeCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exchCalls
}

func (p *fakeProvider) LastAuthRequest() users.AuthRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastAuth
}

func (p *fakeProvider) LastExchangeRequest() users.ExchangeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastExch
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func openTestStore(t *testing.T, cfg users.Config) *users.Store {
	t.Helper()
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	store, err := users.Open(t.Context(), cfg)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close failed: %v", err)
		}
	})
	return store
}

func bootstrapAdmin(t *testing.T, store *users.Store, code string) users.AuthResult {
	t.Helper()
	if code == "" {
		var ok bool
		code, ok = store.TakeBootstrapCode()
		if !ok {
			t.Fatal("expected generated bootstrap code")
		}
	}
	res, err := store.ClaimBootstrap(t.Context(), code, users.ExternalIdentity{
		ProviderID:  "oidc",
		Issuer:      "https://idp.example",
		Subject:     "admin-sub-1",
		DisplayName: "Admin One",
		Login:       "admin1",
		Email:       "admin1@example.com",
	})
	if err != nil {
		t.Fatalf("ClaimBootstrap failed: %v", err)
	}
	return res
}
