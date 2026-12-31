package users_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

func TestBootstrapOpenFirstRunLifecycle(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	clock := newTestClock(time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC))
	oidc := newFakeProvider("oidc", "oidc")
	oidc.SetCodeIdentity("code-admin", users.ExternalIdentity{
		ProviderID:  "oidc",
		Issuer:      "https://idp.example",
		Subject:     "sub-initial-admin",
		DisplayName: "Initial Admin",
		Login:       "initadmin",
		Email:       "init@example.com",
	})

	store, err := users.Open(ctx, users.Config{
		DataDir:   dataDir,
		Providers: []users.Provider{oidc},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	required, err := store.BootstrapRequired(ctx)
	if err != nil || !required {
		t.Fatalf("BootstrapRequired = (%v, %v), want (true, nil)", required, err)
	}
	codeRequired, err := store.BootstrapCodeRequired(ctx)
	if err != nil || codeRequired {
		t.Fatalf("BootstrapCodeRequired = (%v, %v), want (false, nil)", codeRequired, err)
	}
	if code, ok := store.TakeBootstrapCode(); ok || code != "" {
		t.Fatalf("TakeBootstrapCode() = (%q, %v), want empty/false for open first-run", code, ok)
	}

	// Normal login before bootstrap is blocked even if allowlist has an entry.
	if _, err := store.AddAllowlistEntry(ctx, users.AddAllowlistInput{
		ProviderID: "oidc",
		Subject:    "sub-initial-admin",
		Role:       users.RoleAdmin,
	}); err != nil {
		t.Fatalf("AddAllowlistEntry: %v", err)
	}
	if _, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Subject:    "sub-initial-admin",
	}); !errors.Is(err, users.ErrBootstrapRequired) {
		t.Fatalf("AuthenticateIdentity before bootstrap = %v, want ErrBootstrapRequired", err)
	}

	// Reopening before claim preserves open bootstrap state.
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	store = openTestStore(t, users.Config{
		DataDir:   dataDir,
		Providers: []users.Provider{oidc},
		Now:       clock.Now,
	})
	codeRequired, err = store.BootstrapCodeRequired(ctx)
	if err != nil || codeRequired {
		t.Fatalf("reopened BootstrapCodeRequired = (%v, %v), want (false, nil)", codeRequired, err)
	}

	// Claim via StartAuth + CompleteAuth without a bootstrap code.
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:     "oidc",
		Intent:         users.FlowIntentBootstrap,
		RedirectURI:    "https://app.example/callback",
		RedirectTarget: "/admin",
	})
	if err != nil {
		t.Fatalf("StartAuth bootstrap: %v", err)
	}
	completed, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "code-admin",
	})
	if err != nil {
		t.Fatalf("CompleteAuth bootstrap: %v", err)
	}
	if completed.Intent != users.FlowIntentBootstrap || !completed.Created {
		t.Fatalf("unexpected complete result: %+v", completed)
	}
	if completed.User.Role != users.RoleAdmin || !completed.User.Active() {
		t.Fatalf("expected active admin user, got %+v", completed.User)
	}
	if completed.Session == nil || completed.RedirectTarget != "/admin" {
		t.Fatalf("expected session and redirect target, got %+v", completed)
	}

	// Bootstrap is now permanently disabled.
	required, err = store.BootstrapRequired(ctx)
	if err != nil || required {
		t.Fatalf("BootstrapRequired after claim = (%v, %v), want (false, nil)", required, err)
	}
	if _, err := store.ClaimBootstrap(ctx, "", users.ExternalIdentity{
		ProviderID: "oidc",
		Subject:    "sub-attacker",
	}); !errors.Is(err, users.ErrBootstrapClosed) {
		t.Fatalf("reclaiming bootstrap = %v, want ErrBootstrapClosed", err)
	}
}

func TestBootstrapPreconfiguredCodeDisabledAcrossRestarts(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	const preconfigured = "operator-fixed-bootstrap-code-2026"
	gh := newFakeProvider("github", "github")
	gh.SetCodeIdentity("gh-1", users.ExternalIdentity{
		ProviderID:  "github",
		Subject:     "10001",
		DisplayName: "Founder",
		Login:       "founder",
	})

	store, err := users.Open(ctx, users.Config{
		DataDir:       dataDir,
		BootstrapCode: preconfigured,
		Providers:     []users.Provider{gh},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	codeRequired, err := store.BootstrapCodeRequired(ctx)
	if err != nil || !codeRequired {
		t.Fatalf("BootstrapCodeRequired = (%v, %v), want (true, nil)", codeRequired, err)
	}

	// Pre-configured code is NOT returned by TakeBootstrapCode.
	if code, ok := store.TakeBootstrapCode(); ok || code != "" {
		t.Fatalf("TakeBootstrapCode() = (%q, %v), want empty/false for preconfigured code", code, ok)
	}

	// Wrong bootstrap code fails at StartAuth and leaves bootstrap active.
	if _, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:    "github",
		Intent:        users.FlowIntentBootstrap,
		BootstrapCode: "wrong-code",
	}); !errors.Is(err, users.ErrInvalidBootstrapCode) {
		t.Fatalf("StartAuth with wrong bootstrap code = %v, want ErrInvalidBootstrapCode", err)
	}

	// Missing bootstrap code at both StartAuth and CompleteAuth fails with ErrInvalidBootstrapCode.
	missingStart, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "github",
		Intent:     users.FlowIntentBootstrap,
	})
	if err != nil {
		t.Fatalf("StartAuth(missing code): %v", err)
	}
	if _, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: missingStart.State,
		Code:  "gh-1",
	}); !errors.Is(err, users.ErrInvalidBootstrapCode) {
		t.Fatalf("CompleteAuth(missing code) = %v, want ErrInvalidBootstrapCode", err)
	}

	// Supply bootstrap code at CompleteAuth (omitted at StartAuth).
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "github",
		Intent:     users.FlowIntentBootstrap,
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	completed, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State:         started.State,
		Code:          "gh-1",
		BootstrapCode: preconfigured,
	})
	if err != nil {
		t.Fatalf("CompleteAuth: %v", err)
	}
	if completed.User.Role != users.RoleAdmin {
		t.Fatalf("role = %s, want admin", completed.User.Role)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen with BootstrapCode STILL set in config: bootstrap must remain permanently disabled.
	reopened := openTestStore(t, users.Config{
		DataDir:       dataDir,
		BootstrapCode: preconfigured,
		Providers:     []users.Provider{gh},
	})
	required, err := reopened.BootstrapRequired(ctx)
	if err != nil || required {
		t.Fatalf("BootstrapRequired after reopen = (%v, %v), want (false, nil)", required, err)
	}
	codeRequired, err = reopened.BootstrapCodeRequired(ctx)
	if err != nil || codeRequired {
		t.Fatalf("BootstrapCodeRequired after reopen = (%v, %v), want (false, nil)", codeRequired, err)
	}
	if _, err := reopened.ClaimBootstrap(ctx, preconfigured, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "99999",
	}); !errors.Is(err, users.ErrBootstrapClosed) {
		t.Fatalf("ClaimBootstrap after reopen = %v, want ErrBootstrapClosed", err)
	}
}

func TestConcurrentBootstrapClaimAllowsAtMostOneWinner(t *testing.T) {
	ctx := t.Context()
	const contenders = 16

	var (
		readyWG sync.WaitGroup
		release = make(chan struct{})
	)
	readyWG.Add(contenders)

	oidc := newFakeProvider("oidc", "oidc")
	oidc.exchFn = func(_ context.Context, req users.ExchangeRequest) (users.ExternalIdentity, error) {
		readyWG.Done()
		<-release
		return users.ExternalIdentity{
			ProviderID: "oidc",
			Issuer:     "https://idp.example",
			Subject:    "sub-" + req.Code,
			Login:      "user-" + req.Code,
		}, nil
	}

	store := openTestStore(t, users.Config{
		Providers: []users.Provider{oidc},
	})

	states := make([]string, contenders)
	for i := range contenders {
		started, err := store.StartAuth(ctx, users.StartAuthInput{
			ProviderID: "oidc",
			Intent:     users.FlowIntentBootstrap,
		})
		if err != nil {
			t.Fatalf("StartAuth[%d]: %v", i, err)
		}
		states[i] = started.State
	}

	type outcome struct {
		res users.CompleteAuthResult
		err error
	}
	outcomes := make([]outcome, contenders)
	var doneWG sync.WaitGroup
	doneWG.Add(contenders)

	for i := range contenders {
		go func(idx int) {
			defer doneWG.Done()
			res, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
				State: states[idx],
				Code:  fmt.Sprintf("contender-%d", idx),
			})
			outcomes[idx] = outcome{res: res, err: err}
		}(i)
	}

	// Release all contenders simultaneously right before entering the DB transaction.
	readyWG.Wait()
	close(release)
	doneWG.Wait()

	winners := 0
	closedErrs := 0
	for i, o := range outcomes {
		switch {
		case o.err == nil:
			winners++
			if o.res.User.Role != users.RoleAdmin {
				t.Fatalf("winner[%d] role = %s, want admin", i, o.res.User.Role)
			}
		case errors.Is(o.err, users.ErrBootstrapClosed):
			closedErrs++
		default:
			t.Fatalf("unexpected error for contender[%d]: %v", i, o.err)
		}
	}

	if winners != 1 || closedErrs != contenders-1 {
		t.Fatalf("winners=%d closedErrs=%d, want 1 and %d", winners, closedErrs, contenders-1)
	}

	allUsers, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(allUsers) != 1 || allUsers[0].Role != users.RoleAdmin {
		t.Fatalf("ListUsers = %+v, want exactly 1 admin", allUsers)
	}
}
