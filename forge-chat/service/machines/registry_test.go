package machines

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
)

func open(t *testing.T, dir string) *Registry {
	t.Helper()
	r, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func create(t *testing.T, r *Registry) *pb.MachineEnrollment {
	t.Helper()
	e, err := r.Create(t.Context(), "Build worker")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func checkState(t *testing.T, r *Registry, id, state string) {
	t.Helper()
	items, err := r.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range items {
		if m.MachineId == id && m.Name == "Build worker" && m.State == state {
			return
		}
	}
	t.Fatalf("expected a named machine in state %q", state)
}

func TestEnrollmentRetryAndExpiry(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir)
	ctx := t.Context()
	e := create(t, r)
	checkState(t, r, e.MachineId, "waiting")
	if ttl := time.Until(e.ExpiresAt.AsTime()); ttl < 9*time.Minute || ttl > 10*time.Minute {
		t.Fatalf("unexpected lifetime %v", ttl)
	}
	if err := r.Verify(ctx, e.MachineId, e.EnrollmentCode); !errors.Is(err, ErrCredential) {
		t.Fatal("enrollment authorized as a machine")
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "machines.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "UPDATE machines SET expires = unixepoch()"); err != nil {
		t.Fatal(err)
	}
	checkState(t, r, e.MachineId, "expired")
	if _, err := r.Exchange(ctx, e.EnrollmentCode); !errors.Is(err, ErrCredential) {
		t.Fatal("expired enrollment accepted")
	}
	for range 2 {
		next, err := r.Retry(ctx, e.MachineId)
		if err != nil || next.MachineId != e.MachineId || next.EnrollmentCode == e.EnrollmentCode {
			t.Fatal("retry failed to replace enrollment")
		}
		if _, err := r.Exchange(ctx, e.EnrollmentCode); !errors.Is(err, ErrCredential) {
			t.Fatal("superseded enrollment accepted")
		}
		e = next
	}
	checkState(t, r, e.MachineId, "waiting")
	if err := r.Revoke(ctx, e.MachineId); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Exchange(ctx, e.EnrollmentCode); !errors.Is(err, ErrCredential) {
		t.Fatal("revoked enrollment accepted")
	}
}

func TestConcurrentExchangeAndLostResponse(t *testing.T) {
	r := open(t, t.TempDir())
	e := create(t, r)
	ctx := t.Context()
	const attempts = 16
	start := make(chan struct{})
	type result struct {
		credential *pb.ExchangeMachineEnrollmentResponse
		err        error
	}
	results := make(chan result, attempts)
	for range attempts {
		go func() {
			<-start
			credential, err := r.Exchange(ctx, e.EnrollmentCode)
			results <- result{credential, err}
		}()
	}
	close(start)
	var issued []string
	for range attempts {
		got := <-results
		if got.err == nil && got.credential.MachineId == e.MachineId {
			issued = append(issued, got.credential.MachineToken)
		} else if !errors.Is(got.err, ErrCredential) {
			t.Fatal("unexpected exchange result")
		}
	}
	if len(issued) != 1 {
		t.Fatalf("%d successful exchanges", len(issued))
	}
	checkState(t, r, e.MachineId, "offline")
	retry, err := r.Retry(ctx, e.MachineId)
	if err != nil || retry.MachineId != e.MachineId {
		t.Fatal("failed to retry a lost exchange")
	}
	if err := r.Verify(ctx, e.MachineId, issued[0]); !errors.Is(err, ErrCredential) {
		t.Fatal("superseded token accepted")
	}
	if _, err := r.Exchange(ctx, retry.EnrollmentCode); err != nil {
		t.Fatal(err)
	}
}

func TestTransportAndPersistentRevocation(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir)
	ctx := t.Context()
	e := create(t, r)
	token, err := r.Exchange(ctx, e.EnrollmentCode)
	if err != nil {
		t.Fatal(err)
	}
	other := create(t, r)
	if _, err := r.Connect(ctx, other.MachineId, token.MachineToken); !errors.Is(err, ErrCredential) {
		t.Fatal("token authenticated a different ID")
	}
	connect := func() *Connection {
		t.Helper()
		c, err := r.Connect(ctx, e.MachineId, token.MachineToken)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := connect()
	second := connect()
	checkClosed(t, first)
	first.Close()
	checkState(t, r, e.MachineId, "connected")
	if _, err := r.Retry(ctx, e.MachineId); !errors.Is(err, ErrUnavailable) {
		t.Fatal("retry replaced an active credential")
	}
	second.Close()
	checkState(t, r, e.MachineId, "offline")
	active := connect()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	checkClosed(t, active)

	path := filepath.Join(dir, "machines.db")
	body, err := os.ReadFile(path)
	if err != nil || bytes.Contains(body, []byte(token.MachineToken)) || bytes.Contains(body, []byte(e.EnrollmentCode)) {
		t.Fatal("database must contain only digests")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("expected owner-only database")
	}
	r = open(t, dir)
	checkState(t, r, e.MachineId, "offline")
	if _, err := r.Exchange(ctx, e.EnrollmentCode); !errors.Is(err, ErrCredential) {
		t.Fatal("replayed enrollment after restart")
	}
	active = connect()
	if err := r.Revoke(ctx, e.MachineId); err != nil {
		t.Fatal(err)
	}
	checkClosed(t, active)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = open(t, dir)
	checkState(t, r, e.MachineId, "revoked")
	if _, err := r.Connect(ctx, e.MachineId, token.MachineToken); !errors.Is(err, ErrCredential) {
		t.Fatal("revoked machine reconnected")
	}
	if _, err := r.Retry(ctx, e.MachineId); !errors.Is(err, ErrUnavailable) {
		t.Fatal("retired machine re-enrolled")
	}
}

func checkClosed(t *testing.T, conn *Connection) {
	t.Helper()
	select {
	case <-conn.Done():
	default:
		t.Fatal("transport was not signaled")
	}
}

func TestDefaultMachineLifecycle(t *testing.T) {
	dir := t.TempDir()
	r := open(t, dir)
	ctx := t.Context()

	enabled, err := r.DefaultEnabled(ctx)
	if err != nil || enabled {
		t.Fatalf("fresh DefaultEnabled = %v, %v", enabled, err)
	}
	if err := r.Revoke(ctx, DefaultID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("disable before enable = %v", err)
	}
	if _, err := r.EnableDefault(ctx, "bad\nname"); !errors.Is(err, ErrName) {
		t.Fatalf("control char name = %v", err)
	}
	m, err := r.EnableDefault(ctx, "")
	if err != nil || m.MachineId != DefaultID || m.Name != DefaultName || m.State != "configured" {
		t.Fatalf("default name enable = %v, %v", m, err)
	}
	m, err = r.EnableDefault(ctx, "  Local box  ")
	if err != nil || m.Name != "Local box" {
		t.Fatalf("rename built-in = %v, %v", m, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open(t, dir)
	enabled, err = reopened.DefaultEnabled(ctx)
	if err != nil || !enabled {
		t.Fatalf("reopened DefaultEnabled = %v, %v", enabled, err)
	}
	items, err := reopened.List(ctx)
	if err != nil || len(items) != 1 || items[0].MachineId != DefaultID || items[0].Name != "Local box" {
		t.Fatalf("reopened List = %v, %v", items, err)
	}
	if err := reopened.Revoke(ctx, DefaultID); err != nil {
		t.Fatal(err)
	}
	enabled, err = reopened.DefaultEnabled(ctx)
	if err != nil || enabled {
		t.Fatalf("disabled DefaultEnabled = %v, %v", enabled, err)
	}
}
