package environments

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryStoreIsolationAndRollback(t *testing.T) {
	s := &MemoryStore{}
	ctx := t.Context()
	wantExp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	exp := wantExp

	var retained *Snapshot
	err := s.Update(ctx, func(snap *Snapshot) error {
		snap.Resources["one"] = Record{
			Resource: Resource{
				ID:        "one",
				Spec:      Spec{Labels: map[string]string{"env": "dev"}},
				ExpiresAt: &exp,
			},
			ProviderHandle: "vm-1",
			Demos: map[string]DemoRecord{
				"demo": {
					Endpoint:       DemoEndpoint{ID: "demo", ResourceID: "one", URL: "http://10.0.0.1:8080/d"},
					ProviderHandle: "demo-1",
				},
			},
		}
		retained = snap
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mutating the callback snapshot after commit must not affect stored state.
	retained.Resources["one"].Resource.Spec.Labels["env"] = "mutated"
	*retained.Resources["one"].Resource.ExpiresAt = exp.Add(time.Hour)
	delete(retained.Resources["one"].Demos, "demo")
	delete(retained.Resources, "one")

	snap, err := s.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := snap.Resources["one"]
	if !ok || got.Resource.Spec.Labels["env"] != "dev" || !got.Resource.ExpiresAt.Equal(wantExp) || len(got.Demos) != 1 {
		t.Fatalf("callback mutation leaked into store: %+v", got)
	}

	// Mutating the Read snapshot must not affect stored state.
	got.Resource.Spec.Labels["env"] = "read-mutated"
	delete(snap.Resources, "one")

	err = s.Update(ctx, func(snap *Snapshot) error {
		delete(snap.Resources, "one")
		return ErrInvalid
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}

	snap, err = s.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Resources) != 1 || snap.Resources["one"].Resource.Spec.Labels["env"] != "dev" {
		t.Fatalf("read isolation or rollback failed: %+v", snap)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.Read(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Read, got %v", err)
	}
	if err = s.Update(canceled, func(*Snapshot) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Update, got %v", err)
	}
}
