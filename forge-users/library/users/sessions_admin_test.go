package users_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

func TestSessionVerifyExpirySingleLogoutAndBulkRevocation(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC))
	store := openTestStore(t, users.Config{
		SessionTTL: time.Hour,
		Now:        clock.Now,
	})
	admin := bootstrapAdmin(t, store, "")

	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleMember})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	member, err := store.RedeemInvite(ctx, inv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "33301",
		Login:      "carol",
	})
	if err != nil {
		t.Fatalf("RedeemInvite: %v", err)
	}

	// Issue two more sessions for member (one short-lived, one default TTL).
	shortSess, err := store.CreateSession(ctx, member.User.ID, 10*time.Minute)
	if err != nil {
		t.Fatalf("CreateSession(short): %v", err)
	}
	longSess, err := store.CreateSession(ctx, member.User.ID, 0)
	if err != nil {
		t.Fatalf("CreateSession(long): %v", err)
	}

	active, err := store.ListUserSessions(ctx, member.User.ID)
	if err != nil || len(active) != 3 {
		t.Fatalf("ListUserSessions = (%d, %v), want 3", len(active), err)
	}

	// Role update is reflected immediately on VerifySession.
	if _, err := store.UpdateUserRole(ctx, member.User.ID, users.RoleAdmin); err != nil {
		t.Fatalf("UpdateUserRole: %v", err)
	}
	verified, err := store.VerifySession(ctx, longSess.Token)
	if err != nil {
		t.Fatalf("VerifySession: %v", err)
	}
	if verified.User.Role != users.RoleAdmin {
		t.Fatalf("verified role = %s, want admin", verified.User.Role)
	}

	// Single-session logout revokes only that session.
	if err := store.RevokeSession(ctx, member.Session.Token); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if _, err := store.VerifySession(ctx, member.Session.Token); !errors.Is(err, users.ErrInvalidSession) || !errors.Is(err, users.ErrRevoked) {
		t.Fatalf("VerifySession(revoked) = %v, want ErrInvalidSession+ErrRevoked", err)
	}
	if _, err := store.VerifySession(ctx, longSess.Token); err != nil {
		t.Fatalf("other session unexpectedly affected: %v", err)
	}

	// Expiry check on short session.
	clock.Advance(10 * time.Minute)
	if _, err := store.VerifySession(ctx, shortSess.Token); !errors.Is(err, users.ErrInvalidSession) || !errors.Is(err, users.ErrExpired) {
		t.Fatalf("VerifySession(expired) = %v, want ErrInvalidSession+ErrExpired", err)
	}

	// Bulk revocation revokes remaining active sessions for member only.
	revokedCount, err := store.RevokeUserSessions(ctx, member.User.ID)
	if err != nil || revokedCount != 2 {
		// Both shortSess (expired but not revoked) and longSess had revoked_at IS NULL.
		t.Fatalf("RevokeUserSessions = (%d, %v), want 2", revokedCount, err)
	}
	if _, err := store.VerifySession(ctx, longSess.Token); !errors.Is(err, users.ErrInvalidSession) {
		t.Fatalf("VerifySession after RevokeUserSessions = %v, want ErrInvalidSession", err)
	}

	// Admin session remains valid.
	if _, err := store.VerifySession(ctx, admin.Session.Token); err != nil {
		t.Fatalf("admin session affected by member revocation: %v", err)
	}

	// RevokeSessionByID works on admin session.
	if err := store.RevokeSessionByID(ctx, admin.Session.Session.ID); err != nil {
		t.Fatalf("RevokeSessionByID: %v", err)
	}
	if _, err := store.VerifySession(ctx, admin.Session.Token); !errors.Is(err, users.ErrInvalidSession) {
		t.Fatalf("VerifySession after RevokeSessionByID = %v, want ErrInvalidSession", err)
	}

	// PruneExpired cleans up revoked/expired sessions without error.
	if err := store.PruneExpired(ctx); err != nil {
		t.Fatalf("PruneExpired: %v", err)
	}
}

func TestLastActiveAdminProtectionAndDisableEnableUser(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(t, users.Config{})
	admin1 := bootstrapAdmin(t, store, "")

	// Sole active admin cannot be demoted or disabled.
	if _, err := store.UpdateUserRole(ctx, admin1.User.ID, users.RoleMember); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("demote sole admin = %v, want ErrLastAdmin", err)
	}
	if _, err := store.DisableUser(ctx, admin1.User.ID); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("disable sole admin = %v, want ErrLastAdmin", err)
	}

	// Add a second admin via invite.
	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleAdmin})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	admin2, err := store.RedeemInvite(ctx, inv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "88802",
		Login:      "admin2",
	})
	if err != nil {
		t.Fatalf("RedeemInvite: %v", err)
	}

	// Create a pending link flow for admin2 to verify DisableUser clears it.
	linkFlow, err := store.CreateAuthFlow(ctx, users.CreateAuthFlowInput{
		ProviderID:   "oidc",
		Intent:       users.FlowIntentLink,
		TargetUserID: admin2.User.ID,
	})
	if err != nil {
		t.Fatalf("CreateAuthFlow(link): %v", err)
	}

	// Disable admin2 -> succeeds because admin1 is still an active admin.
	disabled, err := store.DisableUser(ctx, admin2.User.ID)
	if err != nil {
		t.Fatalf("DisableUser(admin2): %v", err)
	}
	if disabled.Active() || disabled.Status != users.StatusDisabled {
		t.Fatalf("expected disabled status, got %+v", disabled)
	}

	// Disabling admin2 revoked their session, cleared their link flow, and blocks login/CreateSession/LinkIdentity.
	if _, err := store.VerifySession(ctx, admin2.Session.Token); !errors.Is(err, users.ErrInvalidSession) {
		t.Fatalf("VerifySession for disabled user = %v, want ErrInvalidSession", err)
	}
	if _, err := store.ConsumeAuthFlow(ctx, linkFlow.State); !errors.Is(err, users.ErrInvalidFlow) {
		t.Fatalf("pending link flow not cleared on disable: %v", err)
	}
	if _, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "88802",
	}); !errors.Is(err, users.ErrUserDisabled) {
		t.Fatalf("login for disabled user = %v, want ErrUserDisabled", err)
	}
	if _, err := store.CreateSession(ctx, admin2.User.ID, 0); !errors.Is(err, users.ErrUserDisabled) {
		t.Fatalf("CreateSession for disabled user = %v, want ErrUserDisabled", err)
	}
	if _, err := store.LinkIdentity(ctx, admin2.User.ID, users.ExternalIdentity{
		ProviderID: "oidc",
		Subject:    "extra-sub",
	}); !errors.Is(err, users.ErrUserDisabled) {
		t.Fatalf("LinkIdentity for disabled user = %v, want ErrUserDisabled", err)
	}

	// With admin2 disabled, admin1 is again the LAST ACTIVE admin -> cannot be demoted or disabled!
	if _, err := store.UpdateUserRole(ctx, admin1.User.ID, users.RoleMember); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("demote sole active admin while other admin disabled = %v, want ErrLastAdmin", err)
	}
	if _, err := store.DisableUser(ctx, admin1.User.ID); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("disable sole active admin while other admin disabled = %v, want ErrLastAdmin", err)
	}

	// Re-enable admin2 -> old session stays revoked, fresh login succeeds.
	enabled, err := store.EnableUser(ctx, admin2.User.ID)
	if err != nil || !enabled.Active() {
		t.Fatalf("EnableUser(admin2) = (%+v, %v)", enabled, err)
	}
	if _, err := store.VerifySession(ctx, admin2.Session.Token); !errors.Is(err, users.ErrInvalidSession) {
		t.Fatalf("previously revoked session must stay invalid after re-enable: %v", err)
	}
	freshLogin, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "88802",
	})
	if err != nil || freshLogin.User.ID != admin2.User.ID {
		t.Fatalf("fresh login after EnableUser = (%+v, %v)", freshLogin, err)
	}

	// Concurrent last-admin race: two active admins concurrently demoted/disabled.
	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		<-start
		_, errs[0] = store.UpdateUserRole(ctx, admin1.User.ID, users.RoleMember)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, errs[1] = store.DisableUser(ctx, admin2.User.ID)
	}()

	close(start)
	wg.Wait()

	succeeded := 0
	lastAdminErrs := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, users.ErrLastAdmin):
			lastAdminErrs++
		default:
			t.Fatalf("unexpected concurrent admin error: %v", err)
		}
	}
	if succeeded != 1 || lastAdminErrs != 1 {
		t.Fatalf("concurrent last-admin race: succeeded=%d lastAdminErrs=%d, want 1 and 1", succeeded, lastAdminErrs)
	}
}
