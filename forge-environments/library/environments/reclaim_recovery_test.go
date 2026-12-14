package environments_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

func TestReclaimRecoveryAcrossBrokerRestartWithFileStore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	start := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
	provider := fakeprovider.New(fakeprovider.Config{Name: "alpha", Now: clock.Now})

	store1, err := environments.OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	b1, err := environments.New(ctx, environments.Config{
		Store:     store1,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Protected resources: stable and open-ended on-demand.
	stable, err := b1.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	openEnded, err := b1.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}

	dueSoon := start.Add(10 * time.Minute)
	dueLater := start.Add(30 * time.Minute)

	// Overdue running rental with an active demo.
	expRunning, err := b1.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &dueSoon,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b1.RequestDemo(ctx, expRunning.ID, environments.DemoInput{Port: 8080}); err != nil {
		t.Fatal(err)
	}

	// Overdue stopped rental.
	expStopped, err := b1.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &dueSoon,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b1.Stop(ctx, expStopped.ID); err != nil {
		t.Fatal(err)
	}

	// Overdue rental interrupted mid-stop with demo handle still present.
	expInterruptedStop, err := b1.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &dueSoon,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b1.RequestDemo(ctx, expInterruptedStop.ID, environments.DemoInput{Port: 8081}); err != nil {
		t.Fatal(err)
	}

	// Overdue rental interrupted mid-delete AFTER provider already deleted the VM.
	expInterruptedDelete, err := b1.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &dueSoon,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Future on-demand rental whose deadline survives the restart and fires later.
	expFuture, err := b1.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &dueLater,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b1.RequestDemo(ctx, expFuture.ID, environments.DemoInput{Port: 9090}); err != nil {
		t.Fatal(err)
	}

	if err = b1.Close(); err != nil {
		t.Fatal(err)
	}

	// Simulate crashes in persisted state before restart.
	var alreadyDeletedHandle string
	if err = store1.Update(ctx, func(s *environments.Snapshot) error {
		rStop := s.Resources[expInterruptedStop.ID]
		rStop.Resource.State = environments.StateStopping
		s.Resources[expInterruptedStop.ID] = rStop

		rDel := s.Resources[expInterruptedDelete.ID]
		rDel.Resource.State = environments.StateDeleting
		alreadyDeletedHandle = rDel.ProviderHandle
		s.Resources[expInterruptedDelete.ID] = rDel
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate provider having completed VM deletion before the broker crashed.
	if err = provider.Delete(ctx, alreadyDeletedHandle); err != nil {
		t.Fatal(err)
	}

	// Advance clock past dueSoon (15m elapsed; dueLater still has 15m left).
	clock.Advance(15 * time.Minute)

	// Reopen durable store and start a new broker + reclaimer.
	store2, err := environments.OpenFileStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := environments.New(ctx, environments.Config{
		Store:     store2,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()

	// Broker recovery must have transitioned interrupted states to failed while preserving deadlines.
	for _, id := range []string{expInterruptedStop.ID, expInterruptedDelete.ID} {
		got, err := b2.Get(ctx, id)
		if err != nil || got.State != environments.StateFailed || got.ExpiresAt == nil || !got.ExpiresAt.Equal(dueSoon) {
			t.Fatalf("unexpected recovered state for %s: %+v err=%v", id, got, err)
		}
	}

	passes := make(chan environments.ReclaimReport, 8)
	reclaimer, err := environments.NewReclaimer(b2, environments.ReclaimConfig{
		PollInterval: time.Hour,
		Wait:         clock.Wait,
		OnPass:       func(rep environments.ReclaimReport) { passes <- rep },
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()

	// Immediate startup sweep reclaims all 4 overdue resources.
	startupPass := receivePass(t, passes)
	if len(startupPass.Failures) != 0 {
		t.Fatalf("unexpected startup recovery failures: %+v", startupPass.Failures)
	}
	wantOverdue := []string{expRunning.ID, expStopped.ID, expInterruptedStop.ID, expInterruptedDelete.ID}
	if len(startupPass.Reclaimed) != len(wantOverdue) {
		t.Fatalf("reclaimed = %v, want all of %v", startupPass.Reclaimed, wantOverdue)
	}
	for _, id := range wantOverdue {
		if !slices.Contains(startupPass.Reclaimed, id) {
			t.Fatalf("overdue resource %s was not reclaimed on startup: %v", id, startupPass.Reclaimed)
		}
		if _, err = b2.Get(ctx, id); !errors.Is(err, environments.ErrNotFound) {
			t.Fatalf("overdue resource %s still in store: %v", id, err)
		}
	}

	// Future recovered resource remains alive until its surviving deadline arrives.
	clock.WaitForTarget(t, dueLater)
	if _, err = b2.RunWorkload(ctx, expFuture.ID, environments.WorkloadInput{Command: []string{"echo", "ok"}}); err != nil {
		t.Fatalf("recovered future resource should remain available: %v", err)
	}

	// Advance 15m to dueLater with no more requests: future resource is reclaimed automatically.
	clock.Advance(15 * time.Minute)
	laterPass := receivePass(t, passes)
	if !slices.Equal(laterPass.Reclaimed, []string{expFuture.ID}) || len(laterPass.Failures) != 0 {
		t.Fatalf("expected recovered future resource reclaimed at deadline, got %+v", laterPass)
	}

	// Only stable and open-ended resources remain in store and provider.
	remaining, err := b2.List(ctx)
	if err != nil || len(remaining) != 2 {
		t.Fatalf("unexpected remaining resources: %+v err=%v", remaining, err)
	}
	gotRemaining := []string{remaining[0].ID, remaining[1].ID}
	wantRemaining := []string{stable.ID, openEnded.ID}
	slices.Sort(gotRemaining)
	slices.Sort(wantRemaining)
	if !slices.Equal(gotRemaining, wantRemaining) {
		t.Fatalf("wrong remaining resources: %+v", remaining)
	}
	if provider.InstanceCount() != 2 {
		t.Fatalf("expected 2 remaining provider instances, got %d", provider.InstanceCount())
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatal(err)
	}
}

func TestReclaimerControlledShutdown(t *testing.T) {
	t.Run("config_validation_and_broker_close", func(t *testing.T) {
		ctx := t.Context()
		clock := newControllableClock(time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC))
		broker, err := environments.New(ctx, environments.Config{
			Store: &environments.MemoryStore{},
			Now:   clock.Now,
		})
		if err != nil {
			t.Fatal(err)
		}

		if _, err = environments.NewReclaimer(nil, environments.ReclaimConfig{}); !errors.Is(err, environments.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for nil broker, got %v", err)
		}
		if _, err = environments.NewReclaimer(broker, environments.ReclaimConfig{PollInterval: -time.Second}); !errors.Is(err, environments.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for negative PollInterval, got %v", err)
		}
		if _, err = environments.NewReclaimer(broker, environments.ReclaimConfig{RetryInterval: -time.Second}); !errors.Is(err, environments.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for negative RetryInterval, got %v", err)
		}
		if _, err = environments.NewReclaimer(broker, environments.ReclaimConfig{ShutdownTimeout: -time.Second}); !errors.Is(err, environments.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for negative ShutdownTimeout, got %v", err)
		}

		passes := make(chan environments.ReclaimReport, 4)
		reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
			Wait:   clock.Wait,
			OnPass: func(rep environments.ReclaimReport) { passes <- rep },
		})
		if err != nil {
			t.Fatal(err)
		}

		runDone := make(chan error, 1)
		go func() { runDone <- reclaimer.Run(ctx) }()
		receivePass(t, passes)
		clock.WaitForAnyWaiter(t)

		// Concurrent Run must fail with ErrConflict.
		if err = reclaimer.Run(ctx); !errors.Is(err, environments.ErrConflict) {
			t.Fatalf("expected ErrConflict on concurrent Run, got %v", err)
		}

		// Closing broker cleanly stops a waiting Reclaimer without deadlocking.
		if err = broker.Close(); err != nil {
			t.Fatal(err)
		}
		if err = <-runDone; err != nil {
			t.Fatalf("expected nil on broker close shutdown, got %v", err)
		}

		// Starting Run on a closed broker returns ErrConflict.
		if err = reclaimer.Run(ctx); !errors.Is(err, environments.ErrConflict) {
			t.Fatalf("expected ErrConflict running on closed broker, got %v", err)
		}
	})

	t.Run("immediate_cancel_stops_between_resources_and_preserves_handles", func(t *testing.T) {
		ctx := t.Context()
		start := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
		clock := newControllableClock(start)
		store := &environments.MemoryStore{}

		entered := make(chan struct{})
		var deleteCalls atomic.Int32
		provider := fakeprovider.New(fakeprovider.Config{
			Name: "alpha",
			Now:  clock.Now,
			OnDelete: func(callCtx context.Context, _ string) error {
				if deleteCalls.Add(1) == 1 {
					close(entered)
					<-callCtx.Done()
					return callCtx.Err()
				}
				return nil
			},
		})

		broker, err := environments.New(ctx, environments.Config{
			Store:     store,
			Providers: map[string]environments.Provider{"alpha": provider},
			Now:       clock.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer broker.Close()

		exp := start.Add(time.Minute)
		r1, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Second)
		r2, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)

		reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{Wait: clock.Wait})
		if err != nil {
			t.Fatal(err)
		}

		runCtx, cancelRun := context.WithCancel(ctx)
		runDone := make(chan error, 1)
		go func() { runDone <- reclaimer.Run(runCtx) }()

		<-entered
		cancelRun()
		if err = <-runDone; err != nil {
			t.Fatalf("expected clean shutdown, got %v", err)
		}

		if deleteCalls.Load() != 1 {
			t.Fatalf("second resource should not have started during shutdown, deleteCalls=%d", deleteCalls.Load())
		}
		// Interrupted r1 stays failed with handle preserved; untouched r2 stays running.
		g1, err := broker.Get(ctx, r1.ID)
		if err != nil || g1.State != environments.StateFailed {
			t.Fatalf("expected r1 preserved as failed, got %+v err=%v", g1, err)
		}
		g2, err := broker.Get(ctx, r2.ID)
		if err != nil || g2.State != environments.StateRunning {
			t.Fatalf("expected r2 untouched as running, got %+v err=%v", g2, err)
		}

		// Subsequent cleanup retries and finishes both cleanly.
		rep, err := reclaimer.ReclaimOnce(ctx)
		if err != nil || len(rep.Reclaimed) != 2 {
			t.Fatalf("retry after shutdown failed: %+v err=%v", rep, err)
		}
	})

	t.Run("graceful_drain_finishes_inflight_without_starting_next", func(t *testing.T) {
		ctx := t.Context()
		start := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
		clock := newControllableClock(start)
		store := &environments.MemoryStore{}

		entered := make(chan struct{})
		release := make(chan struct{})
		var deleteCalls atomic.Int32
		provider := fakeprovider.New(fakeprovider.Config{
			Name: "alpha",
			Now:  clock.Now,
			OnDelete: func(_ context.Context, _ string) error {
				if deleteCalls.Add(1) == 1 {
					close(entered)
					<-release
				}
				return nil
			},
		})

		broker, err := environments.New(ctx, environments.Config{
			Store:     store,
			Providers: map[string]environments.Provider{"alpha": provider},
			Now:       clock.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer broker.Close()

		exp := start.Add(time.Minute)
		r1, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Second)
		r2, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)

		reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
			ShutdownTimeout: 10 * time.Second,
			Wait:            clock.Wait,
		})
		if err != nil {
			t.Fatal(err)
		}

		runCtx, cancelRun := context.WithCancel(ctx)
		runDone := make(chan error, 1)
		go func() { runDone <- reclaimer.Run(runCtx) }()

		<-entered
		cancelRun()
		clock.WaitForTarget(t, clock.Now().Add(10*time.Second))

		// Allow in-flight deletion of r1 to finish before ShutdownTimeout expires.
		close(release)
		if err = <-runDone; err != nil {
			t.Fatalf("expected clean graceful shutdown, got %v", err)
		}

		if deleteCalls.Load() != 1 {
			t.Fatalf("expected only in-flight resource to finish, deleteCalls=%d", deleteCalls.Load())
		}
		if _, err = broker.Get(ctx, r1.ID); !errors.Is(err, environments.ErrNotFound) {
			t.Fatalf("in-flight r1 should have finished deletion, got %v", err)
		}
		if g2, err := broker.Get(ctx, r2.ID); err != nil || g2.State != environments.StateRunning {
			t.Fatalf("queued r2 should not have started during shutdown: %+v err=%v", g2, err)
		}
	})

	t.Run("graceful_drain_timeout_aborts_stuck_delete", func(t *testing.T) {
		ctx := t.Context()
		start := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
		clock := newControllableClock(start)
		store := &environments.MemoryStore{}

		entered := make(chan struct{})
		provider := fakeprovider.New(fakeprovider.Config{
			Name: "alpha",
			Now:  clock.Now,
			OnDelete: func(callCtx context.Context, _ string) error {
				close(entered)
				<-callCtx.Done()
				return callCtx.Err()
			},
		})

		broker, err := environments.New(ctx, environments.Config{
			Store:     store,
			Providers: map[string]environments.Provider{"alpha": provider},
			Now:       clock.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer broker.Close()

		exp := start.Add(time.Minute)
		r1, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)

		reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
			ShutdownTimeout: 5 * time.Second,
			Wait:            clock.Wait,
		})
		if err != nil {
			t.Fatal(err)
		}

		runCtx, cancelRun := context.WithCancel(ctx)
		runDone := make(chan error, 1)
		go func() { runDone <- reclaimer.Run(runCtx) }()

		<-entered
		cancelRun()
		clock.WaitForTarget(t, clock.Now().Add(5*time.Second))

		// Advance past ShutdownTimeout -> stuck deletion is canceled cleanly.
		clock.Advance(5 * time.Second)
		if err = <-runDone; err != nil {
			t.Fatalf("expected clean exit after drain timeout, got %v", err)
		}

		if g1, err := broker.Get(ctx, r1.ID); err != nil || g1.State != environments.StateFailed {
			t.Fatalf("stuck resource should be preserved as failed after timeout: %+v err=%v", g1, err)
		}
	})
}

type flakyReadStore struct {
	inner    environments.MemoryStore
	failRead atomic.Bool
	readErr  error
}

func (s *flakyReadStore) Read(ctx context.Context) (environments.Snapshot, error) {
	if s.failRead.Load() {
		return environments.Snapshot{}, s.readErr
	}

	return s.inner.Read(ctx)
}

func (s *flakyReadStore) Update(ctx context.Context, fn func(*environments.Snapshot) error) error {
	return s.inner.Update(ctx, fn)
}

func TestReclaimStoreReadFailureObservableAndRetryable(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 21, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
	errDisk := errors.New("temporary disk I/O error")
	store := &flakyReadStore{readErr: errDisk}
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

	exp := start.Add(time.Minute)
	res, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)

	store.failRead.Store(true)
	passes := make(chan environments.ReclaimReport, 8)
	errEvents := make(chan environments.ReclaimFailure, 8)
	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval:  time.Hour,
		RetryInterval: 15 * time.Second,
		Wait:          clock.Wait,
		OnPass:        func(rep environments.ReclaimReport) { passes <- rep },
		OnError:       func(f environments.ReclaimFailure) { errEvents <- f },
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()

	// Initial pass sees store read failure and reports it.
	receivePass(t, passes)
	ev := <-errEvents
	if ev.ResourceID != "" || !errors.Is(ev.Err, errDisk) {
		t.Fatalf("expected pass-level store error, got %+v", ev)
	}
	if !errors.Is(reclaimer.LastError(), errDisk) {
		t.Fatalf("LastError = %v, want %v", reclaimer.LastError(), errDisk)
	}

	// Recover store and advance RetryInterval -> overdue resource is reclaimed.
	clock.WaitForTarget(t, clock.Now().Add(15*time.Second))
	store.failRead.Store(false)
	clock.Advance(15 * time.Second)

	rep := receivePass(t, passes)
	if !slices.Equal(rep.Reclaimed, []string{res.ID}) || reclaimer.LastError() != nil {
		t.Fatalf("expected recovery after store error cleared: rep=%+v lastErr=%v", rep, reclaimer.LastError())
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatal(err)
	}
}

func TestBrokerRecoveryRejectsZeroExpiresAt(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}
	zero := time.Time{}
	id := "0123456789abcdef0123456789abcdef"
	if err := store.Update(ctx, func(s *environments.Snapshot) error {
		s.Resources[id] = environments.Record{
			Resource: environments.Resource{
				ID:        id,
				Vendor:    "alpha",
				Segment:   environments.SegmentOnDemand,
				State:     environments.StateRunning,
				ExpiresAt: &zero,
			},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := environments.New(ctx, environments.Config{Store: store}); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict for zero ExpiresAt, got %v", err)
	}
}
