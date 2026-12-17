package subscribers

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/store"
)

func openRegistry(t *testing.T, dir, legacy string) *Registry {
	t.Helper()
	r, err := Open(t.Context(), dir, strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func issue(t *testing.T, r *Registry, id string) (string, time.Time) {
	t.Helper()
	before := time.Now().Truncate(time.Second)
	invite, expires, err := r.Issue(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if expires.Before(before.Add(10*time.Minute)) || expires.After(time.Now().Add(10*time.Minute)) {
		t.Fatal("expected a ten-minute invite")
	}
	checkSecret(t, invite)
	return invite, expires
}

func checkSecret(t *testing.T, secret string) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(b) != 32 {
		t.Fatal("expected a URL-safe 256-bit credential")
	}
}

func verify(t *testing.T, r *Registry, token, want string) {
	t.Helper()
	id, ok := r.Verify(t.Context(), token)
	if id != want || ok != (want != "") {
		t.Fatal("unexpected subscriber verification result")
	}
}

func rejectedInvite(t *testing.T, r *Registry, invite string) {
	t.Helper()
	if token, err := r.Redeem(t.Context(), invite); !errors.Is(err, ErrInvite) || token != "" {
		t.Fatal("invalid invite redeemed")
	}
}

func checkPrivate(t *testing.T, dir string, secrets ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatal("registry files must be private")
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range secrets {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("registry stored plaintext")
			}
		}
	}
}

func TestEnrollmentAcrossRestarts(t *testing.T) {
	const legacyToken = "legacy fixture"
	legacy := fmt.Sprintf(`{"existing":"%X"}`, sha256.Sum256([]byte(legacyToken)))
	dir := t.TempDir()
	r := openRegistry(t, dir, legacy)
	issueConflict := func(r *Registry, id string) {
		t.Helper()
		if invite, _, err := r.Issue(t.Context(), id); !errors.Is(err, ErrConflict) || invite != "" {
			t.Fatal("reserved subject accepted")
		}
	}
	issueConflict(r, "existing")
	if invite, _, err := r.Issue(t.Context(), "bad/id"); !errors.Is(err, ErrInvalidID) || invite != "" {
		t.Fatal("invalid ID accepted")
	}
	invite, expires := issue(t, r, "new")
	issueConflict(r, "new")
	verify(t, r, invite, "")
	checkPrivate(t, dir, invite, legacyToken)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openRegistry(t, dir, legacy)
	var persisted int64
	if err := r.db.QueryRowContext(t.Context(), "SELECT expires FROM subscribers WHERE id = 'new'").Scan(&persisted); err != nil || persisted != expires.Unix() {
		t.Fatal("restart changed invite expiration")
	}
	token, err := r.Redeem(t.Context(), invite)
	if err != nil || token == invite {
		t.Fatal("expected a separate subscriber token")
	}
	checkSecret(t, token)
	checkEnrolled := func(r *Registry) {
		verify(t, r, legacyToken, "existing")
		verify(t, r, token, "new")
		verify(t, r, invite, "")
		issueConflict(r, "new")
		for _, invalid := range []string{invite, token, legacyToken, "unknown"} {
			rejectedInvite(t, r, invalid)
		}
		checkPrivate(t, dir, invite, token, legacyToken)
	}
	checkEnrolled(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openRegistry(t, dir, legacy)
	checkEnrolled(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// Neither a legacy ID nor a legacy digest may shadow the enrolled account.
	for _, mapping := range []string{
		fmt.Sprintf(`{"new":"%x"}`, sha256.Sum256([]byte(legacyToken))),
		fmt.Sprintf(`{"other":"%x"}`, sha256.Sum256([]byte(token))),
	} {
		if _, err := Open(t.Context(), dir, strings.NewReader(mapping)); !errors.Is(err, ErrConflict) {
			t.Fatal("conflicting legacy configuration accepted")
		}
	}
	verify(t, openRegistry(t, dir, legacy), token, "new")
}

func TestExpiredInviteCanBeReissued(t *testing.T) {
	dir := t.TempDir()
	r := openRegistry(t, dir, "{}")
	old, _ := issue(t, r, "alice")
	issue(t, r, "retired")
	if _, err := r.db.ExecContext(t.Context(), "UPDATE subscribers SET expires = unixepoch()"); err != nil {
		t.Fatal(err)
	}
	rejectedInvite(t, r, old)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	const legacyToken = "legacy fixture"
	r = openRegistry(t, dir, fmt.Sprintf(`{"retired":"%x"}`, sha256.Sum256([]byte(legacyToken))))
	verify(t, r, legacyToken, "retired")
	rejectedInvite(t, r, old)
	fresh, _ := issue(t, r, "alice")
	if fresh == old {
		t.Fatal("expired invite reused")
	}
	rejectedInvite(t, r, old)
	token, err := r.Redeem(t.Context(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	verify(t, r, token, "alice")
}

func TestRacingRedemptions(t *testing.T) {
	r := openRegistry(t, t.TempDir(), "{}")
	invite, _ := issue(t, r, "alice")
	type result struct {
		token string
		err   error
	}
	const attempts = 16
	results := make(chan result, attempts)
	start := make(chan struct{})
	for range attempts {
		go func() {
			<-start
			token, err := r.Redeem(t.Context(), invite)
			results <- result{token, err}
		}()
	}
	close(start)
	successes := 0
	for range attempts {
		reply := <-results
		if reply.err == nil {
			successes++
			verify(t, r, reply.token, "alice")
		} else if !errors.Is(reply.err, ErrInvite) || reply.token != "" {
			t.Fatal("unexpected result for a losing redemption")
		}
	}
	if successes != 1 {
		t.Fatalf("%d successful redemptions, want one", successes)
	}
}

func TestDirectEnrollmentAcrossRestarts(t *testing.T) {
	const legacyToken = "legacy fixture"
	legacy := fmt.Sprintf(`{"existing":"%x"}`, sha256.Sum256([]byte(legacyToken)))
	dir := t.TempDir()
	r := openRegistry(t, dir, legacy)

	for _, bad := range []string{"bad/id", "has space", strings.Repeat("a", 65)} {
		if id, token, err := r.Enroll(t.Context(), bad); !errors.Is(err, ErrInvalidID) || id != "" || token != "" {
			t.Fatalf("Enroll(%q) = %q, %q, %v; want ErrInvalidID", bad, id, token, err)
		}
	}
	if id, token, err := r.Enroll(t.Context(), "existing"); !errors.Is(err, ErrConflict) || id != "" || token != "" {
		t.Fatal("legacy ID accepted for direct enrollment")
	}

	pendingInvite, _ := issue(t, r, "pending")
	if id, token, err := r.Enroll(t.Context(), "pending"); !errors.Is(err, ErrConflict) || id != "" || token != "" {
		t.Fatal("unexpired pending ID accepted for direct enrollment")
	}

	explicitID, explicitToken, err := r.Enroll(t.Context(), "Operator_1-acct")
	if err != nil || explicitID != "Operator_1-acct" {
		t.Fatalf("explicit Enroll failed: %q, %v", explicitID, err)
	}
	checkSecret(t, explicitToken)
	verify(t, r, explicitToken, explicitID)

	autoID1, autoToken1, err := r.Enroll(t.Context(), "")
	if err != nil || !store.ValidID(autoID1) {
		t.Fatalf("auto Enroll 1 failed: %q, %v", autoID1, err)
	}
	checkSecret(t, autoToken1)
	autoID2, autoToken2, err := r.Enroll(t.Context(), "")
	if err != nil || !store.ValidID(autoID2) || autoID2 == autoID1 || autoToken2 == autoToken1 {
		t.Fatalf("auto Enroll 2 failed or collided: %q", autoID2)
	}
	checkSecret(t, autoToken2)

	// Confirm enrolled rows have expires IS NULL and cannot be re-enrolled or invited.
	for _, id := range []string{explicitID, autoID1, autoID2} {
		var expires sql.NullInt64
		if err := r.db.QueryRowContext(t.Context(), "SELECT expires FROM subscribers WHERE id = ?", id).Scan(&expires); err != nil || expires.Valid {
			t.Fatalf("expected NULL expires for %q, got %v (%v)", id, expires, err)
		}
		if gotID, token, err := r.Enroll(t.Context(), id); !errors.Is(err, ErrConflict) || gotID != "" || token != "" {
			t.Fatalf("re-enrolling %q should fail with ErrConflict", id)
		}
		if invite, _, err := r.Issue(t.Context(), id); !errors.Is(err, ErrConflict) || invite != "" {
			t.Fatalf("issuing invite for enrolled %q should fail with ErrConflict", id)
		}
	}

	// Expire the pending invite and confirm direct enrollment can reclaim its ID.
	if _, err := r.db.ExecContext(t.Context(), "UPDATE subscribers SET expires = unixepoch() WHERE id = 'pending'"); err != nil {
		t.Fatal(err)
	}
	reclaimedID, reclaimedToken, err := r.Enroll(t.Context(), "pending")
	if err != nil || reclaimedID != "pending" {
		t.Fatalf("reclaiming expired pending ID failed: %q, %v", reclaimedID, err)
	}
	checkSecret(t, reclaimedToken)
	rejectedInvite(t, r, pendingInvite)

	checkEnrolled := func(r *Registry) {
		t.Helper()
		verify(t, r, legacyToken, "existing")
		verify(t, r, explicitToken, explicitID)
		verify(t, r, autoToken1, autoID1)
		verify(t, r, autoToken2, autoID2)
		verify(t, r, reclaimedToken, "pending")
		verify(t, r, pendingInvite, "")
		checkPrivate(t, dir, legacyToken, explicitToken, autoToken1, autoToken2, reclaimedToken, pendingInvite)
	}
	checkEnrolled(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	r = openRegistry(t, dir, legacy)
	checkEnrolled(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	// Startup must fail if legacy config overlaps a directly enrolled ID or digest.
	for _, mapping := range []string{
		fmt.Sprintf(`{%q:"%x"}`, explicitID, sha256.Sum256([]byte(legacyToken))),
		fmt.Sprintf(`{"other":"%x"}`, sha256.Sum256([]byte(autoToken1))),
	} {
		if _, err := Open(t.Context(), dir, strings.NewReader(mapping)); !errors.Is(err, ErrConflict) {
			t.Fatal("conflicting legacy configuration accepted")
		}
	}
}

func TestDirectEnrollmentReadOnlyLegacyAndRaces(t *testing.T) {
	const legacyToken = "legacy fixture"
	legacy := fmt.Sprintf(`{"alice":"%x"}`, sha256.Sum256([]byte(legacyToken)))
	ro, err := ReadLegacy(strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ro.Enroll(t.Context(), "bad/id"); !errors.Is(err, ErrInvalidID) {
		t.Fatal("expected ErrInvalidID on read-only registry")
	}
	if _, _, err := ro.Enroll(t.Context(), "alice"); !errors.Is(err, ErrConflict) {
		t.Fatal("expected ErrConflict for legacy ID on read-only registry")
	}
	if _, _, err := ro.Enroll(t.Context(), "fresh"); !errors.Is(err, ErrStorage) {
		t.Fatal("expected ErrStorage for new ID on read-only registry")
	}
	if _, _, err := ro.Enroll(t.Context(), ""); !errors.Is(err, ErrStorage) {
		t.Fatal("expected ErrStorage for auto ID on read-only registry")
	}

	r := openRegistry(t, t.TempDir(), "{}")
	type result struct {
		id, token string
		err       error
	}
	const attempts = 16
	results := make(chan result, attempts)
	start := make(chan struct{})
	for range attempts {
		go func() {
			<-start
			id, token, err := r.Enroll(t.Context(), "race-id")
			results <- result{id, token, err}
		}()
	}
	close(start)
	successes := 0
	for range attempts {
		reply := <-results
		if reply.err == nil {
			successes++
			if reply.id != "race-id" {
				t.Fatalf("unexpected enrolled ID %q", reply.id)
			}
			verify(t, r, reply.token, "race-id")
		} else if !errors.Is(reply.err, ErrConflict) || reply.id != "" || reply.token != "" {
			t.Fatalf("unexpected losing race result: %+v", reply)
		}
	}
	if successes != 1 {
		t.Fatalf("%d successful enrollments, want one", successes)
	}
}
