package users_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
	_ "modernc.org/sqlite"
)

func TestPrivatePermissionsSQLitePragmasAndStrictTables(t *testing.T) {
	ctx := t.Context()
	dataDir := filepath.Join(t.TempDir(), "private-users-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(dataDir, 0o755); err != nil {
		t.Fatalf("Chmod dir: %v", err)
	}
	dbPath := filepath.Join(dataDir, users.DefaultDBFilename)
	if err := os.WriteFile(dbPath, nil, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatalf("Chmod file: %v", err)
	}

	store := openTestStore(t, users.Config{DataDir: dataDir})
	_ = bootstrapAdmin(t, store, "")

	dirInfo, err := os.Stat(dataDir)
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("data dir mode = %o, want 0700", got)
	}

	fileInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat db: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("db file mode = %o, want 0600", got)
	}

	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = rawDB.Close() }()

	var journalMode string
	if err := rawDB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	// Verify STRICT table type enforcement rejects non-integer timestamps.
	_, err = rawDB.ExecContext(
		ctx,
		`INSERT INTO users (id, role, status, display_name, login, email, created_at, updated_at)
		 VALUES ('usr_bad', 'member', 'active', '', '', '', 'not-an-int', 1)`,
	)
	if err == nil {
		t.Fatal("expected STRICT table to reject TEXT in INTEGER column")
	}
}

func TestSecretsStoredOnlyAsHashesAndRedactedInLogs(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	bootstrapSecret := "preconfigured-bootstrap-secret-xyz"
	oidc := newFakeProvider("oidc", "oidc")
	store := openTestStore(t, users.Config{
		DataDir:       dataDir,
		BootstrapCode: bootstrapSecret,
		Providers:     []users.Provider{oidc},
	})

	dbPath := filepath.Join(dataDir, users.DefaultDBFilename)
	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = rawDB.Close() }()

	// Verify bootstrap_state stores only the SHA-256 hash.
	var storedBootstrapHash []byte
	if err := rawDB.QueryRowContext(ctx, "SELECT code_hash FROM bootstrap_state WHERE id = 1").Scan(&storedBootstrapHash); err != nil {
		t.Fatalf("read bootstrap_state: %v", err)
	}
	wantBootstrapHash := sha256.Sum256([]byte(bootstrapSecret))
	if !bytes.Equal(storedBootstrapHash, wantBootstrapHash[:]) {
		t.Fatal("bootstrap_state code_hash does not match SHA-256 of bootstrap code")
	}

	// Claim bootstrap and create invite + auth flow.
	admin := bootstrapAdmin(t, store, bootstrapSecret)
	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{
		Role:      users.RoleMember,
		CreatedBy: admin.User.ID,
	})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	started, err := store.StartAuth(ctx, users.StartAuthInput{
		ProviderID: "oidc",
		Intent:     users.FlowIntentLogin,
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}

	// Verify session token hash only.
	var storedSessHash []byte
	if err := rawDB.QueryRowContext(ctx, "SELECT token_hash FROM sessions WHERE id = ?", admin.Session.Session.ID).Scan(&storedSessHash); err != nil {
		t.Fatalf("read session hash: %v", err)
	}
	wantSessHash := sha256.Sum256([]byte(admin.Session.Token))
	if !bytes.Equal(storedSessHash, wantSessHash[:]) {
		t.Fatal("session token_hash does not match SHA-256")
	}

	// Verify invite token hash only.
	var storedInvHash []byte
	if err := rawDB.QueryRowContext(ctx, "SELECT token_hash FROM invites WHERE id = ?", inv.Invite.ID).Scan(&storedInvHash); err != nil {
		t.Fatalf("read invite hash: %v", err)
	}
	wantInvHash := sha256.Sum256([]byte(inv.Token))
	if !bytes.Equal(storedInvHash, wantInvHash[:]) {
		t.Fatal("invite token_hash does not match SHA-256")
	}

	// Verify auth_flow state stored as SHA-256 hash only.
	wantStateHash := sha256.Sum256([]byte(started.State))
	var flowCount int
	if err := rawDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM auth_flows WHERE state_hash = ?", wantStateHash[:]).Scan(&flowCount); err != nil {
		t.Fatalf("read auth_flow: %v", err)
	}
	if flowCount != 1 {
		t.Fatalf("auth_flow count by state_hash = %d, want 1", flowCount)
	}

	// Ensure plaintext secrets never appear in formatted or slog output.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	logger.Info("audit", "session", admin.Session, "invite", inv, "start", started)

	formatted := fmt.Sprintf("%v %v %v %v", store, admin.Session, inv, started) + logBuf.String()
	for name, secret := range map[string]string{
		"session_token": admin.Session.Token,
		"invite_token":  inv.Token,
		"flow_state":    started.State,
	} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("%s leaked into formatted/slog output", name)
		}
	}
}

func TestUserIDFormatAndRestartPersistence(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	clock := newTestClock(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))

	store, err := users.Open(ctx, users.Config{DataDir: dataDir, Now: clock.Now})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	admin := bootstrapAdmin(t, store, "")
	userIDPattern := regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	if !userIDPattern.MatchString(admin.User.ID) || !users.ValidUserID(admin.User.ID) {
		t.Fatalf("generated user_id %q does not match [A-Za-z0-9_-]{1,64}", admin.User.ID)
	}

	inv, err := store.CreateInvite(ctx, users.CreateInviteInput{Role: users.RoleMember, Note: "beta"})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	allow, err := store.AddAllowlistEntry(ctx, users.AddAllowlistInput{
		ProviderID: "github",
		Subject:    "998877",
		Role:       users.RoleMember,
	})
	if err != nil {
		t.Fatalf("AddAllowlistEntry: %v", err)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify all state survives restart.
	reopened := openTestStore(t, users.Config{DataDir: dataDir, Now: clock.Now})

	req, err := reopened.BootstrapRequired(ctx)
	if err != nil || req {
		t.Fatalf("BootstrapRequired after restart = (%v, %v), want (false, nil)", req, err)
	}
	verified, err := reopened.VerifySession(ctx, admin.Session.Token)
	if err != nil {
		t.Fatalf("VerifySession after restart: %v", err)
	}
	if verified.User.ID != admin.User.ID || verified.User.Role != users.RoleAdmin {
		t.Fatalf("verified user = %+v, want admin %s", verified.User, admin.User.ID)
	}

	invites, err := reopened.ListInvites(ctx)
	if err != nil || len(invites) != 1 || invites[0].ID != inv.Invite.ID {
		t.Fatalf("ListInvites after restart = (%+v, %v)", invites, err)
	}
	entries, err := reopened.ListAllowlist(ctx)
	if err != nil || len(entries) != 1 || entries[0].ID != allow.ID {
		t.Fatalf("ListAllowlist after restart = (%+v, %v)", entries, err)
	}
}

func TestOpenConfigValidationAndValidUserID(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cases := []struct {
		name string
		cfg  users.Config
	}{
		{name: "empty dir", cfg: users.Config{}},
		{name: "dir is file", cfg: users.Config{DataDir: filePath}},
		{name: "path traversal filename", cfg: users.Config{DataDir: tmp, DBFilename: "../escape.db"}},
		{name: "negative session ttl", cfg: users.Config{DataDir: tmp, SessionTTL: -time.Second}},
		{name: "negative invite ttl", cfg: users.Config{DataDir: tmp, InviteTTL: -time.Second}},
		{name: "negative flow ttl", cfg: users.Config{DataDir: tmp, FlowTTL: -time.Second}},
		{name: "low password iterations", cfg: users.Config{DataDir: tmp, PasswordIterations: 500}},
		{name: "whitespace bootstrap code", cfg: users.Config{DataDir: tmp, BootstrapCode: " padded "}},
		{name: "nil provider", cfg: users.Config{DataDir: tmp, Providers: []users.Provider{nil}}},
		{
			name: "duplicate providers",
			cfg: users.Config{
				DataDir:   tmp,
				Providers: []users.Provider{newFakeProvider("github", "github"), newFakeProvider("github", "github")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := users.Open(ctx, tc.cfg)
			if err == nil {
				_ = s.Close()
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, users.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}

	if users.ValidUserID("") || users.ValidUserID("bad space") || users.ValidUserID("bad/slash") || users.ValidUserID(strings.Repeat("a", 65)) {
		t.Fatal("ValidUserID accepted invalid ID")
	}
	if !users.ValidUserID("usr_Abc-123_XYZ") || !users.ValidUserID(strings.Repeat("a", 64)) {
		t.Fatal("ValidUserID rejected valid ID")
	}
}
