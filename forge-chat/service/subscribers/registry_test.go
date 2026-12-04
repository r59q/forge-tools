package subscribers

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
