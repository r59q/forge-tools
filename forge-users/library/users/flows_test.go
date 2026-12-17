package users_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

func TestAuthFlowPKCEExpiryAndSingleUseConcurrency(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC))
	oidc := newFakeProvider("oidc", "oidc")
	oidc.SetCodeIdentity("login-code", users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://idp.example",
		Subject:    "admin-sub-1",
	})

	store := openTestStore(t, users.Config{
		FlowTTL:   5 * time.Minute,
		Providers: []users.Provider{oidc},
		Now:       clock.Now,
	})
	_ = bootstrapAdmin(t, store, "")

	providers := store.Providers()
	if len(providers) != 1 || providers[0].ID != "oidc" {
		t.Fatalf("Providers() = %+v, want [oidc]", providers)
	}

	// StartAuth generates PKCE S256 challenge, nonce, and state.
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:     "oidc",
		Intent:         users.FlowIntentLogin,
		RedirectURI:    "https://app.example/auth/callback",
		RedirectTarget: "/dashboard",
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	authReq := oidc.LastAuthRequest()
	if authReq.State != started.State || authReq.CodeChallengeMethod != "S256" || authReq.Nonce == "" {
		t.Fatalf("unexpected AuthRequest: %+v", authReq)
	}

	// Race 8 goroutines calling CompleteAuth with the EXACT SAME state.
	// Only 1 may consume the state and invoke Provider.Exchange.
	const racers = 8
	startCh := make(chan struct{})
	errs := make([]error, racers)
	var winnerRes users.CompleteAuthResult
	var wg sync.WaitGroup
	wg.Add(racers)

	for i := range racers {
		go func(idx int) {
			defer wg.Done()
			<-startCh
			res, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
				State: started.State,
				Code:  "login-code",
			})
			errs[idx] = err
			if err == nil {
				winnerRes = res
			}
		}(i)
	}

	close(startCh)
	wg.Wait()

	winners := 0
	invalidFlows := 0
	for i, err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, users.ErrInvalidFlow):
			invalidFlows++
		default:
			t.Fatalf("racer[%d] unexpected error: %v", i, err)
		}
	}
	if winners != 1 || invalidFlows != racers-1 {
		t.Fatalf("winners=%d invalidFlows=%d, want 1 and %d", winners, invalidFlows, racers-1)
	}
	if oidc.ExchangeCalls() != 1 {
		t.Fatalf("Provider.Exchange called %d times, want 1", oidc.ExchangeCalls())
	}
	if winnerRes.RedirectTarget != "/dashboard" {
		t.Fatalf("RedirectTarget = %q, want /dashboard", winnerRes.RedirectTarget)
	}

	// Verify PKCE code_verifier passed to Exchange hashes to the CodeChallenge sent to AuthURL.
	exchReq := oidc.LastExchangeRequest()
	if s256(exchReq.CodeVerifier) != authReq.CodeChallenge {
		t.Fatal("PKCE code_verifier does not match S256 code_challenge")
	}
	if exchReq.Nonce != authReq.Nonce || exchReq.RedirectURI != "https://app.example/auth/callback" {
		t.Fatalf("ExchangeRequest mismatch: %+v", exchReq)
	}

	// Expired flow is rejected with ErrInvalidFlow + ErrExpired.
	expFlow, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "oidc",
		Intent:     users.FlowIntentLogin,
		TTL:        2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("StartAuth(exp): %v", err)
	}
	clock.Advance(2 * time.Minute)
	if _, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: expFlow.State,
		Code:  "login-code",
	}); !errors.Is(err, users.ErrInvalidFlow) || !errors.Is(err, users.ErrExpired) {
		t.Fatalf("CompleteAuth(expired) = %v, want ErrInvalidFlow+ErrExpired", err)
	}
}

func TestProviderFailureCleanupAndValidation(t *testing.T) {
	ctx := t.Context()
	flaky := newFakeProvider("flaky", "oidc")
	store := openTestStore(t, users.Config{Providers: []users.Provider{flaky}})
	_ = bootstrapAdmin(t, store, "")

	// Unknown provider fails cleanly.
	if _, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "does-not-exist",
		Intent:     users.FlowIntentLogin,
	}); !errors.Is(err, users.ErrUnknownProvider) {
		t.Fatalf("StartAuth(unknown) = %v, want ErrUnknownProvider", err)
	}

	// AuthURL failure cleans up the persisted flow state.
	var leakedState string
	flaky.authURLFn = func(_ context.Context, req users.AuthRequest) (string, error) {
		leakedState = req.State
		return "", errors.New("idp unreachable")
	}
	if _, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "flaky",
		Intent:     users.FlowIntentLogin,
	}); !errors.Is(err, users.ErrProvider) {
		t.Fatalf("StartAuth(provider err) = %v, want ErrProvider", err)
	}
	if _, err := store.ConsumeAuthFlow(ctx, leakedState); !errors.Is(err, users.ErrInvalidFlow) {
		t.Fatalf("failed StartAuth left flow behind: %v", err)
	}

	// Provider returning mismatched ProviderID is rejected, and the flow state stays consumed.
	flaky.authURLFn = nil
	flaky.SetCodeIdentity("spoof", users.ExternalIdentity{
		ProviderID: "other-provider",
		Subject:    "sub-1",
	})
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "flaky",
		Intent:     users.FlowIntentLogin,
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if _, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "spoof",
	}); !errors.Is(err, users.ErrProvider) {
		t.Fatalf("CompleteAuth(provider mismatch) = %v, want ErrProvider", err)
	}
	if _, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "spoof",
	}); !errors.Is(err, users.ErrInvalidFlow) {
		t.Fatalf("replaying state after failed Exchange = %v, want ErrInvalidFlow", err)
	}
}
