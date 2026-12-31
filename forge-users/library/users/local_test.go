package users_test

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
	_ "modernc.org/sqlite"
)

func TestLocalBootstrapLoginInviteAndSecurityGuards(t *testing.T) {
	ctx := t.Context()
	clock := newTestClock(time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC))
	store := openTestStore(t, users.Config{Now: clock.Now})

	// Local login before bootstrap fails with ErrBootstrapRequired.
	if _, err := store.AuthenticateLocal(ctx, users.LocalLoginInput{
		Username: "admin",
		Password: "strong-password-1",
	}); !errors.Is(err, users.ErrBootstrapRequired) {
		t.Fatalf("AuthenticateLocal before bootstrap = %v, want ErrBootstrapRequired", err)
	}

	// Short password and invalid username are rejected.
	if _, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username: "admin",
		Password: "short",
	}); !errors.Is(err, users.ErrInvalid) {
		t.Fatalf("short password = %v, want ErrInvalid", err)
	}
	if _, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username: "-bad-name",
		Password: "strong-password-1",
	}); !errors.Is(err, users.ErrInvalid) {
		t.Fatalf("invalid username = %v, want ErrInvalid", err)
	}

	// Open first-run local admin bootstrap succeeds without a bootstrap code.
	boot, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username:    "  Founder.Admin  ",
		Password:    "strong-password-1",
		DisplayName: "Founder Admin",
		Email:       "founder@example.com",
	})
	if err != nil {
		t.Fatalf("BootstrapLocalAdmin: %v", err)
	}
	if !boot.Created || boot.User.Role != users.RoleAdmin || boot.User.Login != "founder.admin" {
		t.Fatalf("unexpected bootstrap result: %+v", boot)
	}
	if boot.User.DisplayName != "Founder Admin" || boot.Session.Token == "" {
		t.Fatalf("unexpected user/session: %+v", boot)
	}

	// Second bootstrap attempt is permanently blocked.
	if _, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username: "attacker",
		Password: "strong-password-2",
	}); !errors.Is(err, users.ErrBootstrapClosed) {
		t.Fatalf("second BootstrapLocalAdmin = %v, want ErrBootstrapClosed", err)
	}

	// Verify session from local bootstrap works.
	verified, err := store.VerifySession(ctx, boot.Session.Token)
	if err != nil || verified.User.ID != boot.User.ID {
		t.Fatalf("VerifySession = (%+v, %v)", verified, err)
	}

	// Local login normalizes username case/whitespace and verifies password.
	clock.Advance(5 * time.Minute)
	loggedIn, err := store.AuthenticateLocal(ctx, users.LocalLoginInput{
		Username: "FOUNDER.ADMIN",
		Password: "strong-password-1",
	})
	if err != nil || loggedIn.Created || loggedIn.User.ID != boot.User.ID {
		t.Fatalf("AuthenticateLocal = (%+v, %v)", loggedIn, err)
	}

	// Wrong password and unknown user both return ErrInvalidCredentials.
	if _, err := store.AuthenticateLocal(ctx, users.LocalLoginInput{
		Username: "founder.admin",
		Password: "wrong-password-1",
	}); !errors.Is(err, users.ErrInvalidCredentials) {
		t.Fatalf("wrong password = %v, want ErrInvalidCredentials", err)
	}
	if _, err := store.AuthenticateLocal(ctx, users.LocalLoginInput{
		Username: "nobody",
		Password: "strong-password-1",
	}); !errors.Is(err, users.ErrInvalidCredentials) {
		t.Fatalf("unknown user = %v, want ErrInvalidCredentials", err)
	}

	// Invite registration with local credentials enforces role, uniqueness, and single-use.
	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{
		Role:      users.RoleMember,
		CreatedBy: boot.User.ID,
	})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	// Duplicate username fails with ErrConflict without consuming the invite.
	if _, err := store.RegisterLocalWithInvite(ctx, users.LocalRegisterInviteInput{
		InviteToken: inv.Token,
		Username:    "founder.admin",
		Password:    "member-password-1",
	}); !errors.Is(err, users.ErrConflict) {
		t.Fatalf("duplicate username register = %v, want ErrConflict", err)
	}

	// Invite is still redeemable with a unique username.
	member, err := store.RegisterLocalWithInvite(ctx, users.LocalRegisterInviteInput{
		InviteToken: inv.Token,
		Username:    "alice",
		Password:    "member-password-1",
		DisplayName: "Alice Dev",
	})
	if err != nil {
		t.Fatalf("RegisterLocalWithInvite: %v", err)
	}
	if !member.Created || member.User.Role != users.RoleMember || member.User.Login != "alice" {
		t.Fatalf("unexpected member result: %+v", member)
	}

	// Reusing invite fails with ErrInvalidInvite.
	if _, err := store.RegisterLocalWithInvite(ctx, users.LocalRegisterInviteInput{
		InviteToken: inv.Token,
		Username:    "bob",
		Password:    "member-password-2",
	}); !errors.Is(err, users.ErrInvalidInvite) {
		t.Fatalf("reused invite = %v, want ErrInvalidInvite", err)
	}

	// Disabled local user cannot log in.
	if _, err := store.DisableUser(ctx, member.User.ID); err != nil {
		t.Fatalf("DisableUser: %v", err)
	}
	if _, err := store.AuthenticateLocal(ctx, users.LocalLoginInput{
		Username: "alice",
		Password: "member-password-1",
	}); !errors.Is(err, users.ErrUserDisabled) {
		t.Fatalf("disabled user AuthenticateLocal = %v, want ErrUserDisabled", err)
	}

	// Local credential allows linking and later unlinking the sole external identity.
	hasLocal, err := store.HasLocalCredential(ctx, boot.User.ID)
	if err != nil || !hasLocal {
		t.Fatalf("HasLocalCredential = (%v, %v), want (true, nil)", hasLocal, err)
	}
	if _, err := store.LinkIdentity(ctx, boot.User.ID, users.ExternalIdentity{
		ProviderID: "github",
		Subject:    "12345",
		Login:      "founder-gh",
	}); err != nil {
		t.Fatalf("LinkIdentity: %v", err)
	}
	if err := store.UnlinkIdentity(ctx, boot.User.ID, "github", "12345"); err != nil {
		t.Fatalf("UnlinkIdentity with local credential should succeed, got: %v", err)
	}

	// Verify local input types redact secrets in fmt and slog.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	bootIn := users.LocalBootstrapInput{Username: "u", Password: "secret-boot-password", BootstrapCode: "secret-code-123"}
	loginIn := users.LocalLoginInput{Username: "u", Password: "secret-login-password"}
	regIn := users.LocalRegisterInviteInput{Username: "u", Password: "secret-reg-password", InviteToken: "secret-invite-xyz"}
	logger.Info("local", "boot", bootIn, "login", loginIn, "reg", regIn)
	out := fmt.Sprintf("%v %v %v", bootIn, loginIn, regIn) + logBuf.String()
	for _, secret := range []string{
		"secret-boot-password",
		"secret-code-123",
		"secret-login-password",
		"secret-reg-password",
		"secret-invite-xyz",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked into fmt/slog output", secret)
		}
	}
}

func TestLocalBootstrapCodeGatedAndConcurrentRace(t *testing.T) {
	ctx := t.Context()
	const secretCode = "ops-secret-bootstrap-code"
	store := openTestStore(t, users.Config{BootstrapCode: secretCode})

	if _, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username: "admin",
		Password: "strong-password-1",
	}); !errors.Is(err, users.ErrInvalidBootstrapCode) {
		t.Fatalf("missing bootstrap code = %v, want ErrInvalidBootstrapCode", err)
	}
	if _, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username:      "admin",
		Password:      "strong-password-1",
		BootstrapCode: "wrong-code",
	}); !errors.Is(err, users.ErrInvalidBootstrapCode) {
		t.Fatalf("wrong bootstrap code = %v, want ErrInvalidBootstrapCode", err)
	}

	const contenders = 10
	startCh := make(chan struct{})
	errs := make([]error, contenders)
	var wg sync.WaitGroup
	wg.Add(contenders)

	for i := range contenders {
		go func(idx int) {
			defer wg.Done()
			<-startCh
			_, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
				Username:      fmt.Sprintf("admin-%d", idx),
				Password:      "strong-password-1",
				BootstrapCode: secretCode,
			})
			errs[idx] = err
		}(i)
	}

	close(startCh)
	wg.Wait()

	winners := 0
	closed := 0
	for i, err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, users.ErrBootstrapClosed):
			closed++
		default:
			t.Fatalf("contender[%d] unexpected err: %v", i, err)
		}
	}
	if winners != 1 || closed != contenders-1 {
		t.Fatalf("winners=%d closed=%d, want 1 and %d", winners, closed, contenders-1)
	}
}

func TestMigrateSchemaV1ToV2AndUpgradeOpenBootstrap(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, users.DefaultDBFilename)

	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = rawDB.ExecContext(ctx, `
		CREATE TABLE users (
			id TEXT PRIMARY KEY,
			role TEXT NOT NULL CHECK(role IN ('admin', 'member')),
			status TEXT NOT NULL CHECK(status IN ('active', 'disabled')),
			display_name TEXT NOT NULL DEFAULT '',
			login TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT;
		CREATE TABLE bootstrap_state (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			code_hash BLOB CHECK(code_hash IS NULL OR length(code_hash) = 32),
			disabled INTEGER NOT NULL CHECK(disabled IN (0, 1)),
			created_at INTEGER NOT NULL,
			claimed_at INTEGER,
			claimed_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL
		) STRICT;
		INSERT INTO bootstrap_state (id, code_hash, disabled, created_at)
		VALUES (1, randomblob(32), 0, 1);
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			token_hash BLOB NOT NULL UNIQUE CHECK(length(token_hash) = 32),
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			revoked_at INTEGER
		) STRICT;
		PRAGMA user_version = 1;
	`)
	if err != nil {
		t.Fatalf("seed v1 schema: %v", err)
	}
	_ = rawDB.Close()

	// Reopening without BootstrapCode migrates v1->v2 and transitions unbootstrapped DB to open bootstrap.
	store := openTestStore(t, users.Config{DataDir: dataDir})
	required, err := store.BootstrapRequired(ctx)
	if err != nil || !required {
		t.Fatalf("BootstrapRequired = (%v, %v), want (true, nil)", required, err)
	}
	codeRequired, err := store.BootstrapCodeRequired(ctx)
	if err != nil || codeRequired {
		t.Fatalf("BootstrapCodeRequired = (%v, %v), want (false, nil)", codeRequired, err)
	}

	res, err := store.BootstrapLocalAdmin(ctx, users.LocalBootstrapInput{
		Username: "migrated-admin",
		Password: "strong-password-9",
	})
	if err != nil {
		t.Fatalf("BootstrapLocalAdmin after v1->v2 migration: %v", err)
	}
	if res.User.Role != users.RoleAdmin {
		t.Fatalf("role = %s, want admin", res.User.Role)
	}
}
