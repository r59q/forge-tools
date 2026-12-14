package environments

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestFileStoreRestartRollbackAndPermissions(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	if _, err := OpenFileStore(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty dir, got %v", err)
	}

	s1, err := OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	err = s1.Update(ctx, func(snap *Snapshot) error {
		snap.Resources["0123456789abcdef0123456789abcdef"] = Record{
			Resource: Resource{
				ID:        "0123456789abcdef0123456789abcdef",
				Vendor:    "alpha",
				Segment:   SegmentOnDemand,
				State:     StateRunning,
				ExpiresAt: &deadline,
			},
			ProviderHandle: "alpha-vm-1",
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Reopen from disk to verify persistence across restarts.
	s2, err := OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	snap, err := s2.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := snap.Resources["0123456789abcdef0123456789abcdef"]
	if !ok || rec.ProviderHandle != "alpha-vm-1" || rec.Resource.ExpiresAt == nil || !rec.Resource.ExpiresAt.Equal(deadline) {
		t.Fatalf("unexpected persisted record: %+v", rec)
	}

	// Failed callback must roll back without modifying disk state.
	err = s2.Update(ctx, func(snap *Snapshot) error {
		delete(snap.Resources, "0123456789abcdef0123456789abcdef")
		return ErrInvalid
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}

	snap, err = s2.Read(ctx)
	if err != nil || len(snap.Resources) != 1 {
		t.Fatalf("rollback failed: %+v err=%v", snap, err)
	}

	info, err := os.Stat(filepath.Join(dir, fileStoreDataName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
}

func TestFileStoreConcurrentHandlesAndCancellation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	a, err := OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			store := a
			if idx%2 == 0 {
				store = b
			}
			key := newID()
			if updErr := store.Update(ctx, func(snap *Snapshot) error {
				snap.Resources[key] = Record{
					Resource: Resource{ID: key, Vendor: "alpha", Segment: SegmentOnDemand, State: StateRunning},
				}
				return nil
			}); updErr != nil {
				t.Error(updErr)
			}
		}(i)
	}
	wg.Wait()

	snap, err := a.Read(ctx)
	if err != nil || len(snap.Resources) != 16 {
		t.Fatalf("lost concurrent updates: count=%d err=%v", len(snap.Resources), err)
	}

	unlock, err := a.lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	waitCtx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if _, err = b.Read(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on locked store, got %v", err)
	}
}

func TestFileStoreCorruptDataNotOverwritten(t *testing.T) {
	for _, raw := range []string{`{"version":1`, `{"version":2,"snapshot":{"resources":{}}}`, `{"version":1,"snapshot":{}}`} {
		dir := t.TempDir()
		path := filepath.Join(dir, fileStoreDataName)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenFileStore(t.Context(), dir); err == nil {
			t.Fatalf("expected error for corrupt store %q", raw)
		}

		got, err := os.ReadFile(path)
		if err != nil || string(got) != raw {
			t.Fatalf("corrupt store file was modified: got=%q want=%q err=%v", got, raw, err)
		}
	}
}
