package environments_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

type failingStore struct {
	inner       environments.MemoryStore
	mu          sync.Mutex
	failRunning bool
}

func (s *failingStore) Read(ctx context.Context) (environments.Snapshot, error) {
	return s.inner.Read(ctx)
}

func (s *failingStore) Update(ctx context.Context, fn func(*environments.Snapshot) error) error {
	s.mu.Lock()
	failRunning := s.failRunning
	s.mu.Unlock()

	return s.inner.Update(ctx, func(snap *environments.Snapshot) error {
		if err := fn(snap); err != nil {
			return err
		}
		if failRunning {
			for _, r := range snap.Resources {
				if r.Resource.State == environments.StateRunning {
					return errors.New("store rejected running transition")
				}
			}
		}
		return nil
	})
}

func TestCreateFailureRetainsPartialHandleForCleanup(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}
	errBoot := errors.New("cloud-init timed out")

	var deletedHandles []string
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnCreate: func(_ context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
			// VM was allocated before provisioning failed.
			return environments.Instance{Handle: "alpha-leaked-42", Address: "10.0.9.42"}, errBoot
		},
		OnDelete: func(_ context.Context, handle string) error {
			deletedHandles = append(deletedHandles, handle)
			return nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	res, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if !errors.Is(err, errBoot) {
		t.Fatalf("expected wrapped boot error, got %v", err)
	}
	if res.ID != "" {
		t.Fatalf("expected zero Resource on failed create, got %+v", res)
	}

	all, err := broker.List(ctx)
	if err != nil || len(all) != 1 || all[0].State != environments.StateFailed {
		t.Fatalf("expected one failed record, got %+v err=%v", all, err)
	}
	failedID := all[0].ID

	snap, err := store.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Resources[failedID].ProviderHandle != "alpha-leaked-42" {
		t.Fatalf("lost provider handle on create failure: %+v", snap.Resources[failedID])
	}

	// Failed resource must reject stop, restart, workload and demo.
	if _, err = broker.Stop(ctx, failedID); !errors.Is(err, environments.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on stop failed, got %v", err)
	}
	if _, err = broker.Restart(ctx, failedID); !errors.Is(err, environments.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on restart failed, got %v", err)
	}
	if _, err = broker.RunWorkload(ctx, failedID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("expected ErrInactive on failed workload, got %v", err)
	}

	// Delete must pass the retained handle to the provider and then remove the record.
	if err = broker.Delete(ctx, failedID); err != nil {
		t.Fatal(err)
	}
	if len(deletedHandles) != 1 || deletedHandles[0] != "alpha-leaked-42" {
		t.Fatalf("cleanup did not pass retained handle: %v", deletedHandles)
	}
	if _, err = broker.Get(ctx, failedID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("expected record removed after cleanup, got %v", err)
	}
}

func TestCreateFailureWithoutHandleAndInvalidProviderResults(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}
	errQuota := errors.New("quota exceeded")

	mode := "fail-empty"
	deleteCalls := 0
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnCreate: func(_ context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
			switch mode {
			case "fail-empty":
				return environments.Instance{}, errQuota
			case "empty-handle":
				return environments.Instance{State: environments.StateRunning}, nil
			default:
				return environments.Instance{Handle: "alpha-bad-state", State: environments.StateFailed}, nil
			}
		},
		OnDelete: func(_ context.Context, handle string) error {
			deleteCalls++
			if handle != "alpha-bad-state" {
				return errors.New("unexpected handle")
			}
			return nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	// 1. Failure before allocation -> Delete forgets record without calling provider.Delete.
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable}); !errors.Is(err, errQuota) {
		t.Fatalf("expected errQuota, got %v", err)
	}
	all, _ := broker.List(ctx)
	if len(all) != 1 || all[0].State != environments.StateFailed {
		t.Fatalf("expected 1 failed record, got %+v", all)
	}
	if err = broker.Delete(ctx, all[0].ID); err != nil {
		t.Fatal(err)
	}
	if deleteCalls != 0 {
		t.Fatalf("provider.Delete should not be called without handle, got %d", deleteCalls)
	}

	// 2. Provider returns nil error with empty handle -> ErrProvider, no false success.
	mode = "empty-handle"
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("expected ErrProvider for empty handle, got %v", err)
	}
	all, _ = broker.List(ctx)
	if len(all) != 1 || all[0].State != environments.StateFailed {
		t.Fatalf("expected failed record for empty handle, got %+v", all)
	}
	if err = broker.Delete(ctx, all[0].ID); err != nil {
		t.Fatal(err)
	}

	// 3. Provider returns non-running state with nil error -> ErrProvider, retains handle for cleanup.
	mode = "bad-state"
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("expected ErrProvider for non-running create state, got %v", err)
	}
	all, _ = broker.List(ctx)
	if err = broker.Delete(ctx, all[0].ID); err != nil {
		t.Fatal(err)
	}
	if deleteCalls != 1 {
		t.Fatalf("expected 1 provider delete for retained bad-state handle, got %d", deleteCalls)
	}
}

func TestStoreFailureOnReadyPreservesHandleForCleanup(t *testing.T) {
	ctx := t.Context()
	store := &failingStore{failRunning: true}
	provider := fakeprovider.New(fakeprovider.Config{Name: "alpha"})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable}); err == nil {
		t.Fatal("expected store persistence failure on running transition")
	}

	all, err := broker.List(ctx)
	if err != nil || len(all) != 1 || all[0].State != environments.StateFailed {
		t.Fatalf("expected failed fallback record, got %+v err=%v", all, err)
	}

	store.mu.Lock()
	store.failRunning = false
	store.mu.Unlock()

	if err = broker.Delete(ctx, all[0].ID); err != nil {
		t.Fatal(err)
	}
	if provider.InstanceCount() != 0 {
		t.Fatalf("provider instance was leaked after store failure")
	}
}

func TestStopRestartDeleteAndDemoFailuresPreserveHandles(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}
	errTransient := errors.New("vendor api 503")

	failStop := true
	failRestart := true
	failDelete := true
	failOpenDemo := true
	failCloseDemo := true

	var closedDemos []string
	var deletedVMs []string
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnStop: func(_ context.Context, _ string) error {
			if failStop {
				return errTransient
			}
			return nil
		},
		OnRestart: func(_ context.Context, handle string) (environments.Instance, error) {
			if failRestart {
				return environments.Instance{}, errTransient
			}
			return environments.Instance{Handle: handle, State: environments.StateRunning}, nil
		},
		OnDelete: func(_ context.Context, handle string) error {
			if failDelete {
				return errTransient
			}
			deletedVMs = append(deletedVMs, handle)
			return nil
		},
		OnOpenDemo: func(_ context.Context, _ string, _ environments.DemoRequest) (environments.DemoAllocation, error) {
			if failOpenDemo {
				return environments.DemoAllocation{Handle: "partial-demo-1"}, errTransient
			}
			return environments.DemoAllocation{Handle: "demo-ok", URL: "https://demo.example/ok"}, nil
		},
		OnCloseDemo: func(_ context.Context, _, demoHandle string) error {
			if failCloseDemo {
				return errTransient
			}
			closedDemos = append(closedDemos, demoHandle)
			return nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	// 1. Partial OpenDemo failure preserves demo handle; Delete retries demo cleanup and VM cleanup.
	r1, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, r1.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, errTransient) {
		t.Fatalf("expected errTransient from OpenDemo, got %v", err)
	}
	// Failed demo should not appear as an active demo.
	demos, err := broker.ListDemos(ctx, r1.ID)
	if err != nil || len(demos) != 0 {
		t.Fatalf("expected 0 active demos after failed open, got %+v err=%v", demos, err)
	}

	// First Delete fails on CloseDemo and preserves both handles.
	if err = broker.Delete(ctx, r1.ID); !errors.Is(err, errTransient) {
		t.Fatalf("expected errTransient from Delete demo cleanup, got %v", err)
	}
	got, err := broker.Get(ctx, r1.ID)
	if err != nil || got.State != environments.StateFailed {
		t.Fatalf("expected StateFailed after failed demo cleanup, got %+v err=%v", got, err)
	}

	// Second Delete closes demo, fails on VM Delete, still preserves VM handle.
	failCloseDemo = false
	if err = broker.Delete(ctx, r1.ID); !errors.Is(err, errTransient) {
		t.Fatalf("expected errTransient from VM Delete, got %v", err)
	}
	if len(closedDemos) != 1 || closedDemos[0] != "partial-demo-1" {
		t.Fatalf("partial demo handle was not cleaned up: %v", closedDemos)
	}
	if got, err = broker.Get(ctx, r1.ID); err != nil || got.State != environments.StateFailed {
		t.Fatalf("record should remain failed until VM delete succeeds: %+v err=%v", got, err)
	}

	// Third Delete succeeds and removes record.
	failDelete = false
	if err = broker.Delete(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	if len(deletedVMs) != 1 || deletedVMs[0] != "alpha-vm-1" {
		t.Fatalf("VM handle was not passed on retry delete: %v", deletedVMs)
	}

	// 2. Stop failure marks failed without losing handle.
	r2, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Stop(ctx, r2.ID); !errors.Is(err, errTransient) {
		t.Fatalf("expected errTransient on Stop, got %v", err)
	}
	if got, err = broker.Get(ctx, r2.ID); err != nil || got.State != environments.StateFailed {
		t.Fatalf("expected StateFailed after Stop failure: %+v err=%v", got, err)
	}
	if err = broker.Delete(ctx, r2.ID); err != nil {
		t.Fatal(err)
	}

	// 3. Restart failure marks failed without losing handle.
	r3, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Restart(ctx, r3.ID); !errors.Is(err, errTransient) {
		t.Fatalf("expected errTransient on Restart, got %v", err)
	}
	if got, err = broker.Get(ctx, r3.ID); err != nil || got.State != environments.StateFailed {
		t.Fatalf("expected StateFailed after Restart failure: %+v err=%v", got, err)
	}
	if err = broker.Delete(ctx, r3.ID); err != nil {
		t.Fatal(err)
	}
	if len(deletedVMs) != 3 {
		t.Fatalf("expected all 3 failed resources cleaned up by handle, got %v", deletedVMs)
	}
}

func TestCanceledCreateStillPersistsReturnedHandle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	store := &environments.MemoryStore{}

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnCreate: func(callCtx context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
			cancel()
			return environments.Instance{Handle: "alpha-canceled-1"}, callCtx.Err()
		},
	})

	broker, err := environments.New(t.Context(), environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	snap, err := store.Read(t.Context())
	if err != nil || len(snap.Resources) != 1 {
		t.Fatalf("expected persisted failed record despite canceled context: %+v err=%v", snap, err)
	}
	for _, r := range snap.Resources {
		if r.Resource.State != environments.StateFailed || r.ProviderHandle != "alpha-canceled-1" {
			t.Fatalf("lost handle on canceled create: %+v", r)
		}
	}
}
