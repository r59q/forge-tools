package users_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

func TestClosedRegistrationAfterBootstrap(t *testing.T) {
	ctx := t.Context()
	oidc := newFakeProvider("oidc", "oidc")
	oidc.SetCodeIdentity("stranger-code", users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://idp.example",
		Subject:    "stranger-sub",
		Login:      "stranger",
		Email:      "stranger@example.com",
	})

	store := openTestStore(t, users.Config{Providers: []users.Provider{oidc}})
	_ = bootstrapAdmin(t, store, "")

	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "oidc",
		Intent:     users.FlowIntentLogin,
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if _, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "stranger-code",
	}); !errors.Is(err, users.ErrRegistrationClosed) {
		t.Fatalf("CompleteAuth for unrecognized user = %v, want ErrRegistrationClosed", err)
	}

	allUsers, err := store.ListUsers(ctx)
	if err != nil || len(allUsers) != 1 {
		t.Fatalf("expected only bootstrapped admin user, got %+v (err=%v)", allUsers, err)
	}
}

func TestInviteCreationRedemptionExpiryRevocationAndRollback(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC))
	gh := newFakeProvider("github", "github")
	gh.SetCodeIdentity("member-code", users.ExternalIdentity{
		ProviderID:  "github",
		Subject:     "55501",
		DisplayName: "Member One",
		Login:       "member1",
	})
	gh.SetCodeIdentity("admin2-code", users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "55502",
		Login:      "admin2",
	})

	store := openTestStore(t, users.Config{
		Providers: []users.Provider{gh},
		Now:       clock.Now,
	})
	admin := bootstrapAdmin(t, store, "")

	// 1. Create a member invite and redeem via StartAuth + CompleteAuth.
	memberInv, err := store.CreateInvite(ctx, users.CreateInviteInput{
		Role:      users.RoleMember,
		TTL:       30 * time.Minute,
		Note:      "invite member",
		CreatedBy: admin.User.ID,
	})
	if err != nil {
		t.Fatalf("CreateInvite(member): %v", err)
	}

	// Attempting to redeem with an already-linked identity fails and rolls back without consuming the invite.
	if _, err := store.RedeemInvite(ctx, memberInv.Token, users.ExternalIdentity{
		ProviderID: "oidc",
		Subject:    "admin-sub-1",
	}); !errors.Is(err, users.ErrIdentityConflict) {
		t.Fatalf("RedeemInvite with existing identity = %v, want ErrIdentityConflict", err)
	}

	// Invite is still valid and redeemable by a new identity.
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID:  "github",
		Intent:      users.FlowIntentInvite,
		InviteToken: memberInv.Token,
	})
	if err != nil {
		t.Fatalf("StartAuth invite: %v", err)
	}
	completed, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State: started.State,
		Code:  "member-code",
	})
	if err != nil {
		t.Fatalf("CompleteAuth invite: %v", err)
	}
	if !completed.Created || completed.User.Role != users.RoleMember || completed.Session == nil {
		t.Fatalf("unexpected invite redemption result: %+v", completed)
	}

	// Single-use enforcement: second redemption fails.
	if _, err := store.RedeemInvite(ctx, memberInv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "55599",
	}); !errors.Is(err, users.ErrInvalidInvite) {
		t.Fatalf("second redemption = %v, want ErrInvalidInvite", err)
	}

	// Revoking an already-redeemed invite fails with ErrConflict.
	if err := store.RevokeInvite(ctx, memberInv.Invite.ID); !errors.Is(err, users.ErrConflict) {
		t.Fatalf("RevokeInvite(used) = %v, want ErrConflict", err)
	}

	// 2. Role-scoped admin invite (token provided at CompleteAuth).
	adminInv, err := store.CreateInvite(ctx, users.CreateInviteInput{
		Role: users.RoleAdmin,
		TTL:  time.Hour,
	})
	if err != nil {
		t.Fatalf("CreateInvite(admin): %v", err)
	}
	started2, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "github",
		Intent:     users.FlowIntentInvite,
	})
	if err != nil {
		t.Fatalf("StartAuth invite 2: %v", err)
	}
	completed2, err := store.CompleteAuth(ctx, users.CompleteAuthInput{
		State:       started2.State,
		Code:        "admin2-code",
		InviteToken: adminInv.Token,
	})
	if err != nil {
		t.Fatalf("CompleteAuth invite 2: %v", err)
	}
	if completed2.User.Role != users.RoleAdmin {
		t.Fatalf("admin invite yielded role %s, want admin", completed2.User.Role)
	}

	// 3. Revoked invite cannot be redeemed.
	revokedInv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleMember})
	if err != nil {
		t.Fatalf("CreateInvite(revoke): %v", err)
	}
	if err := store.RevokeInvite(ctx, revokedInv.Invite.ID); err != nil {
		t.Fatalf("RevokeInvite: %v", err)
	}
	if _, err := store.RedeemInvite(ctx, revokedInv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "55503",
	}); !errors.Is(err, users.ErrInvalidInvite) || !errors.Is(err, users.ErrRevoked) {
		t.Fatalf("RedeemInvite(revoked) = %v, want ErrInvalidInvite+ErrRevoked", err)
	}

	// 4. Expired invite cannot be redeemed.
	expInv, err := store.CreateInvite(ctx, users.CreateInviteInput{
		Role: users.RoleMember,
		TTL:  5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("CreateInvite(expire): %v", err)
	}
	clock.Advance(5 * time.Minute)
	if _, err := store.RedeemInvite(ctx, expInv.Token, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "55504",
	}); !errors.Is(err, users.ErrInvalidInvite) || !errors.Is(err, users.ErrExpired) {
		t.Fatalf("RedeemInvite(expired) = %v, want ErrInvalidInvite+ErrExpired", err)
	}

	invites, err := store.ListInvites(ctx)
	if err != nil || len(invites) != 4 {
		t.Fatalf("ListInvites = (%d, %v), want 4", len(invites), err)
	}
}

func TestConcurrentInviteRedemptionSingleUse(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(t, users.Config{})
	_ = bootstrapAdmin(t, store, "")

	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleMember})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	const racers = 12
	startCh := make(chan struct{})
	errs := make([]error, racers)
	var wg sync.WaitGroup
	wg.Add(racers)

	for i := range racers {
		go func(idx int) {
			defer wg.Done()
			<-startCh
			_, err := store.RedeemInvite(ctx, inv.Token, users.ExternalIdentity{
				ProviderID: "github",
				Subject:    fmt.Sprintf("700%d", idx),
				Login:      fmt.Sprintf("racer-%d", idx),
			})
			errs[idx] = err
		}(i)
	}

	close(startCh)
	wg.Wait()

	winners := 0
	invalid := 0
	for i, err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, users.ErrInvalidInvite):
			invalid++
		default:
			t.Fatalf("racer[%d] unexpected error: %v", i, err)
		}
	}
	if winners != 1 || invalid != racers-1 {
		t.Fatalf("winners=%d invalid=%d, want 1 and %d", winners, invalid, racers-1)
	}
}

func TestAllowlistMatchingIssuerCheckAndRemoval(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(t, users.Config{})
	admin := bootstrapAdmin(t, store, "")

	// Default role is member.
	ghEntry, err := store.AddAllowlistEntry(ctx, users.AddAllowlistInput{
		ProviderID: "github",
		Subject:    "424242",
		Note:       "github numeric ID",
		CreatedBy:  admin.User.ID,
	})
	if err != nil {
		t.Fatalf("AddAllowlistEntry(github): %v", err)
	}
	if ghEntry.Role != users.RoleMember {
		t.Fatalf("default allowlist role = %s, want member", ghEntry.Role)
	}

	// Duplicate (provider_id, subject) rejected.
	if _, err := store.AddAllowlistEntry(ctx, users.AddAllowlistInput{
		ProviderID: "github",
		Subject:    "424242",
	}); !errors.Is(err, users.ErrConflict) {
		t.Fatalf("duplicate allowlist entry = %v, want ErrConflict", err)
	}

	// Allowlist entry with OIDC issuer constraint and admin role.
	oidcEntry, err := store.AddAllowlistEntry(ctx, users.AddAllowlistInput{
		ProviderID: "oidc",
		Issuer:     "https://corp.idp.example",
		Subject:    "corp-sub-7",
		Role:       users.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("AddAllowlistEntry(oidc): %v", err)
	}

	// Wrong issuer does NOT match allowlist.
	if _, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://evil.idp.example",
		Subject:    "corp-sub-7",
	}); !errors.Is(err, users.ErrRegistrationClosed) {
		t.Fatalf("wrong issuer login = %v, want ErrRegistrationClosed", err)
	}

	// Matching issuer auto-provisions admin user.
	first, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://corp.idp.example",
		Subject:    "corp-sub-7",
		Login:      "corp-admin",
	})
	if err != nil {
		t.Fatalf("allowlisted OIDC login: %v", err)
	}
	if !first.Created || first.User.Role != users.RoleAdmin {
		t.Fatalf("first allowlist login = %+v, want Created=true RoleAdmin", first)
	}

	// Subsequent login returns existing user with Created=false.
	second, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://corp.idp.example",
		Subject:    "corp-sub-7",
		Login:      "corp-admin-renamed",
	})
	if err != nil {
		t.Fatalf("second OIDC login: %v", err)
	}
	if second.Created || second.User.ID != first.User.ID {
		t.Fatalf("second login = %+v, want Created=false UserID=%s", second, first.User.ID)
	}

	// Remove github allowlist entry before user ever logs in -> now closed.
	if err := store.RemoveAllowlistEntry(ctx, ghEntry.ID); err != nil {
		t.Fatalf("RemoveAllowlistEntry: %v", err)
	}
	if _, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "424242",
	}); !errors.Is(err, users.ErrRegistrationClosed) {
		t.Fatalf("login after allowlist removal = %v, want ErrRegistrationClosed", err)
	}

	// Removing oidc allowlist entry does not affect already-provisioned user.
	if err := store.RemoveAllowlistEntry(ctx, oidcEntry.ID); err != nil {
		t.Fatalf("RemoveAllowlistEntry(oidc): %v", err)
	}
	if err := store.RemoveAllowlistEntry(ctx, oidcEntry.ID); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("second RemoveAllowlistEntry = %v, want ErrNotFound", err)
	}
	third, err := store.AuthenticateIdentity(ctx, users.ExternalIdentity{
		ProviderID: "oidc",
		Issuer:     "https://corp.idp.example",
		Subject:    "corp-sub-7",
	})
	if err != nil || third.User.ID != first.User.ID {
		t.Fatalf("existing user login after allowlist removal = (%+v, %v)", third, err)
	}
}
