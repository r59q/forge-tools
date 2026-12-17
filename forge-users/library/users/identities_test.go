package users_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

func TestMultiProviderLinkingAndReloginAfterMutableProfileChanges(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC))
	oidc := newFakeProvider("oidc", "oidc")
	gh := newFakeProvider("github", "github")
	gh.SetCodeIdentity("link-gh", users.ExternalIdentity{
		ProviderID:  "github",
		Subject:     "881234",
		DisplayName: "Alice GH",
		Login:       "alice-old",
		Email:       "alice-old@example.com",
	})

	store := openTestStore(t, users.Config{
		Providers: []users.Provider{oidc, gh},
		Now:       clock.Now,
	})
	admin := bootstrapAdmin(t, store, "")

	// Link GitHub identity to the existing OIDC-bootstrapped admin via FlowIntentLink.
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:     "github",
		Intent:         users.FlowIntentLink,
		TargetUserID:   admin.User.ID,
		RedirectTarget: "/settings/security",
	})
	if err != nil {
		t.Fatalf("StartAuth(link): %v", err)
	}
	linked, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "link-gh",
	})
	if err != nil {
		t.Fatalf("CompleteAuth(link): %v", err)
	}
	if linked.Intent != users.FlowIntentLink || linked.Session != nil || linked.User.ID != admin.User.ID {
		t.Fatalf("unexpected link result: %+v", linked)
	}

	identities, err := store.ListIdentities(ctx, admin.User.ID)
	if err != nil || len(identities) != 2 {
		t.Fatalf("ListIdentities = (%d, %v), want 2", len(identities), err)
	}

	// Re-login via GitHub AFTER username, display name, and email all change.
	// Mapping must resolve by immutable (provider_id, subject) to the exact same user_id.
	clock.Advance(time.Hour)
	relogin, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID:  "github",
		Subject:     "881234",
		DisplayName: "Alice Renamed",
		Login:       "alice-new-handle",
		Email:       "alice-new@example.org",
	})
	if err != nil {
		t.Fatalf("re-login after handle/email change: %v", err)
	}
	if relogin.Created || relogin.User.ID != admin.User.ID {
		t.Fatalf("re-login resolved to %+v, want existing user %s", relogin, admin.User.ID)
	}
	if relogin.User.Login != "alice-new-handle" || relogin.User.Email != "alice-new@example.org" {
		t.Fatalf("metadata snapshot not refreshed: %+v", relogin.User)
	}
	if relogin.Identity.LastLoginAt == nil || !relogin.Identity.LastLoginAt.Equal(clock.Now()) {
		t.Fatalf("LastLoginAt = %v, want %v", relogin.Identity.LastLoginAt, clock.Now())
	}

	// OIDC issuer mismatch on an existing (provider_id, subject) must be rejected.
	if _, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://different-issuer.example",
		Subject:    "admin-sub-1",
	}); !errors.Is(err, users.ErrIdentityConflict) {
		t.Fatalf("issuer mismatch login = %v, want ErrIdentityConflict", err)
	}

	// Create a second user and verify an already-linked identity cannot be stolen.
	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleMember})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	member, err := store.RedeemInvite(ctx, inv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "990001",
		Login:      "bob",
	})
	if err != nil {
		t.Fatalf("RedeemInvite: %v", err)
	}
	if _, err := store.LinkIdentity(ctx, member.User.ID, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "881234",
	}); !errors.Is(err, users.ErrIdentityConflict) {
		t.Fatalf("linking identity owned by another user = %v, want ErrIdentityConflict", err)
	}

	// Linking already-linked identity to the same user is also rejected.
	if _, err := store.LinkIdentity(ctx, admin.User.ID, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "881234",
	}); !errors.Is(err, users.ErrIdentityConflict) {
		t.Fatalf("duplicate link to same user = %v, want ErrIdentityConflict", err)
	}

	// Lookup by identity returns the expected user.
	foundUser, foundID, err := store.GetUserByIdentity(ctx, "github", "881234")
	if err != nil || foundUser.ID != admin.User.ID || foundID.Subject != "881234" {
		t.Fatalf("GetUserByIdentity = (%+v, %+v, %v)", foundUser, foundID, err)
	}
}

func TestUnlinkIdentityProtectsLastIdentityUnderConcurrency(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(t, users.Config{})
	admin := bootstrapAdmin(t, store, "")

	// Cannot unlink sole identity.
	if err := store.UnlinkIdentity(ctx, admin.User.ID, "oidc", "admin-sub-1"); !errors.Is(err, users.ErrLastIdentity) {
		t.Fatalf("UnlinkIdentity(sole) = %v, want ErrLastIdentity", err)
	}

	// Link second identity, then race two goroutines unlinking each one.
	if _, err := store.LinkIdentity(ctx, admin.User.ID, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "777111",
	}); err != nil {
		t.Fatalf("LinkIdentity: %v", err)
	}

	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		<-start
		errs[0] = store.UnlinkIdentity(ctx, admin.User.ID, "oidc", "admin-sub-1")
	}()
	go func() {
		defer wg.Done()
		<-start
		errs[1] = store.UnlinkIdentity(ctx, admin.User.ID, "github", "777111")
	}()

	close(start)
	wg.Wait()

	succeeded := 0
	lastErrs := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, users.ErrLastIdentity):
			lastErrs++
		default:
			t.Fatalf("unexpected unlink error: %v", err)
		}
	}
	if succeeded != 1 || lastErrs != 1 {
		t.Fatalf("concurrent unlink: succeeded=%d lastErrs=%d, want 1 and 1", succeeded, lastErrs)
	}

	remaining, err := store.ListIdentities(ctx, admin.User.ID)
	if err != nil || len(remaining) != 1 {
		t.Fatalf("remaining identities = (%d, %v), want 1", len(remaining), err)
	}
}
