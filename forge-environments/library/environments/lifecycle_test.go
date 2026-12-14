package environments_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestSharedLifecycleAcrossSegments(t *testing.T) {
	for _, segment := range []environments.Segment{environments.SegmentStable, environments.SegmentOnDemand} {
		t.Run(string(segment), func(t *testing.T) {
			ctx := t.Context()
			clock := newClock(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
			store := &environments.MemoryStore{}
			provider := fakeprovider.New(fakeprovider.Config{Name: "alpha", Now: clock.Now})

			broker, err := environments.New(ctx, environments.Config{
				Store:     store,
				Providers: map[string]environments.Provider{"alpha": provider},
				Now:       clock.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer broker.Close()

			input := environments.CreateInput{
				Vendor:  "alpha",
				Segment: segment,
				Spec: environments.Spec{
					Name:    "build-vm",
					Image:   "ubuntu-24.04",
					Profile: "medium",
					Labels:  map[string]string{"team": "platform"},
				},
			}
			if segment == environments.SegmentOnDemand {
				exp := clock.Now().Add(2 * time.Hour)
				input.ExpiresAt = &exp
			}

			created, err := broker.Create(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if created.ID == "" || created.Vendor != "alpha" || created.Segment != segment || created.State != environments.StateRunning {
				t.Fatalf("unexpected created resource: %+v", created)
			}

			snap, err := store.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			handle := snap.Resources[created.ID].ProviderHandle
			if handle == "" {
				t.Fatal("expected provider handle to be recorded")
			}

			inspected, err := broker.Inspect(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if inspected.Resource.ID != created.ID || inspected.ProviderState != environments.StateRunning || inspected.Expired {
				t.Fatalf("unexpected inspection: %+v", inspected)
			}

			stopped, err := broker.Stop(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stopped.ID != created.ID || stopped.State != environments.StateStopped {
				t.Fatalf("unexpected stopped resource: %+v", stopped)
			}

			inspected, err = broker.Inspect(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if inspected.Resource.ID != created.ID || inspected.ProviderState != environments.StateStopped {
				t.Fatalf("unexpected stopped inspection: %+v", inspected)
			}

			restarted, err := broker.Restart(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if restarted.ID != created.ID || restarted.State != environments.StateRunning {
				t.Fatalf("unexpected restarted resource: %+v", restarted)
			}

			// Restart also works directly from running state.
			rebooted, err := broker.Restart(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if rebooted.ID != created.ID || rebooted.State != environments.StateRunning {
				t.Fatalf("unexpected rebooted resource: %+v", rebooted)
			}

			if err = broker.Delete(ctx, created.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = broker.Get(ctx, created.ID); !errors.Is(err, environments.ErrNotFound) {
				t.Fatalf("expected ErrNotFound after delete, got %v", err)
			}
			if provider.InstanceCount() != 0 {
				t.Fatalf("expected provider cleanup, got %d instances", provider.InstanceCount())
			}

			calls := provider.Calls()
			wantActions := []string{"create", "inspect", "stop", "inspect", "restart", "restart", "delete"}
			if len(calls) != len(wantActions) {
				t.Fatalf("calls = %+v, want %v", calls, wantActions)
			}
			for i, want := range wantActions {
				if calls[i].Action != want {
					t.Fatalf("call[%d].Action = %q, want %q", i, calls[i].Action, want)
				}
				if i == 0 {
					if calls[i].ResourceID != created.ID || calls[i].Segment != segment {
						t.Fatalf("create call lost identity/segment: %+v", calls[i])
					}
					continue
				}
				if calls[i].Handle != handle {
					t.Fatalf("call[%d].Handle = %q, want %q", i, calls[i].Handle, handle)
				}
			}
		})
	}
}

func TestMultiVendorRoutingAndIdentityRetention(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	store := &environments.MemoryStore{}
	vendorA := fakeprovider.New(fakeprovider.Config{Name: "vendor-a", Now: clock.Now})
	vendorB := fakeprovider.New(fakeprovider.Config{Name: "vendor-b", Now: clock.Now})

	broker, err := environments.New(ctx, environments.Config{
		Store: store,
		Providers: map[string]environments.Provider{
			"vendor-a": vendorA,
			"vendor-b": vendorB,
		},
		Now: clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	stableRes, err := broker.Create(ctx, environments.CreateInput{
		Vendor:  "vendor-a",
		Segment: environments.SegmentStable,
		Spec:    environments.Spec{Name: "stable-host"},
	})
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Second)
	onDemandRes, err := broker.Create(ctx, environments.CreateInput{
		Vendor:  "vendor-b",
		Segment: environments.SegmentOnDemand,
		Spec:    environments.Spec{Name: "ephemeral-vm"},
	})
	if err != nil {
		t.Fatal(err)
	}

	list, err := broker.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != stableRes.ID || list[1].ID != onDemandRes.ID {
		t.Fatalf("unexpected creation order: %+v", list)
	}

	if _, err = broker.Stop(ctx, stableRes.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Inspect(ctx, onDemandRes.ID); err != nil {
		t.Fatal(err)
	}
	if err = broker.Delete(ctx, onDemandRes.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Restart(ctx, stableRes.ID); err != nil {
		t.Fatal(err)
	}
	if err = broker.Delete(ctx, stableRes.ID); err != nil {
		t.Fatal(err)
	}

	for _, c := range vendorA.Calls() {
		if c.Handle != "" && c.Handle != "vendor-a-vm-1" {
			t.Fatalf("vendorA received foreign handle: %+v", c)
		}
	}
	for _, c := range vendorB.Calls() {
		if c.Handle != "" && c.Handle != "vendor-b-vm-1" {
			t.Fatalf("vendorB received foreign handle: %+v", c)
		}
	}
	if vendorA.InstanceCount() != 0 || vendorB.InstanceCount() != 0 {
		t.Fatalf("expected all vendor instances deleted: A=%d B=%d", vendorA.InstanceCount(), vendorB.InstanceCount())
	}
}

func TestRestartRecoveryPreservesHandlesAndRejectsCorruptRecords(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	store := &environments.MemoryStore{}
	provider := fakeprovider.New(fakeprovider.Config{Name: "alpha", Now: clock.Now})

	b1, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}

	running, err := b1.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	interrupted, err := b1.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	_ = b1.Close()

	// Simulate a crash mid-stop on the second resource.
	if err = store.Update(ctx, func(s *environments.Snapshot) error {
		r := s.Resources[interrupted.ID]
		r.Resource.State = environments.StateStopping
		s.Resources[interrupted.ID] = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	b2, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()

	gotRunning, err := b2.Get(ctx, running.ID)
	if err != nil || gotRunning.State != environments.StateRunning {
		t.Fatalf("running resource changed on recovery: %+v err=%v", gotRunning, err)
	}

	gotFailed, err := b2.Get(ctx, interrupted.ID)
	if err != nil || gotFailed.State != environments.StateFailed {
		t.Fatalf("interrupted resource should recover as failed: %+v err=%v", gotFailed, err)
	}

	// Cleanup must still receive the preserved provider handle.
	if err = b2.Delete(ctx, interrupted.ID); err != nil {
		t.Fatal(err)
	}
	if provider.InstanceCount() != 1 {
		t.Fatalf("expected recovered handle cleanup to leave 1 instance, got %d", provider.InstanceCount())
	}

	// Corrupt record: stable resource with an expiration must fail broker startup.
	corruptStore := &environments.MemoryStore{}
	badExp := clock.Now().Add(time.Hour)
	_ = corruptStore.Update(ctx, func(s *environments.Snapshot) error {
		s.Resources[running.ID] = environments.Record{
			Resource: environments.Resource{
				ID:        running.ID,
				Vendor:    "alpha",
				Segment:   environments.SegmentStable,
				State:     environments.StateRunning,
				ExpiresAt: &badExp,
			},
		}
		return nil
	})
	if _, err = environments.New(ctx, environments.Config{Store: corruptStore}); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict for corrupt stable expiration, got %v", err)
	}
}
