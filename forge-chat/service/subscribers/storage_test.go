package subscribers

import (
	"crypto/sha256"
	"errors"
	"testing"
)

func TestFailedWritesPreservePendingInvite(t *testing.T) {
	dir := t.TempDir()
	r := openRegistry(t, dir, "{}")
	invite, _ := issue(t, r, "pending")

	// Force SQLite to reject the commit after the row has been changed.
	_, err := r.db.ExecContext(t.Context(), `PRAGMA foreign_keys = ON;
		CREATE TABLE parent (id INTEGER PRIMARY KEY);
		CREATE TABLE child (id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER fail_update AFTER UPDATE ON subscribers BEGIN INSERT INTO child VALUES (1); END;
		CREATE TRIGGER fail_insert AFTER INSERT ON subscribers BEGIN INSERT INTO child VALUES (1); END;`)
	if err != nil {
		t.Fatal(err)
	}
	if token, err := r.Redeem(t.Context(), invite); token != "" || !errors.Is(err, ErrStorage) {
		t.Fatal("failed redemption did not withhold token")
	}
	if secret, expires, err := r.Issue(t.Context(), "another"); secret != "" || !expires.IsZero() || !errors.Is(err, ErrStorage) {
		t.Fatal("failed issuance did not withhold invite")
	}
	if id, token, err := r.Enroll(t.Context(), "direct"); id != "" || token != "" || !errors.Is(err, ErrStorage) {
		t.Fatal("failed explicit enrollment did not withhold token")
	}
	if id, token, err := r.Enroll(t.Context(), ""); id != "" || token != "" || !errors.Is(err, ErrStorage) {
		t.Fatal("failed generated enrollment did not withhold token")
	}

	checkPending := func(r *Registry) {
		t.Helper()
		verify(t, r, invite, "")
		var id string
		digest := sha256.Sum256([]byte(invite))
		err := r.db.QueryRowContext(t.Context(), "SELECT id FROM subscribers WHERE digest = ? AND expires IS NOT NULL", digest[:]).Scan(&id)
		if err != nil || id != "pending" {
			t.Fatal("failed redemption changed pending record")
		}
		var count int
		if err := r.db.QueryRowContext(t.Context(), "SELECT count(*) FROM subscribers").Scan(&count); err != nil || count != 1 {
			t.Fatal("failed issuance changed registry")
		}
	}
	checkPending(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openRegistry(t, dir, "{}")
	checkPending(r)
	if _, err := r.db.ExecContext(t.Context(), "DROP TRIGGER fail_update; DROP TRIGGER fail_insert"); err != nil {
		t.Fatal(err)
	}
	token, err := r.Redeem(t.Context(), invite)
	if err != nil {
		t.Fatal(err)
	}
	verify(t, r, token, "pending")
	issue(t, r, "another")
}
