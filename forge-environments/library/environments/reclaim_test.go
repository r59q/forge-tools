package environments_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

type clockWaiter struct {
	target time.Time
	ready  chan struct{}
}

type controllableClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []*clockWaiter
	notify  chan struct{}
}

func newControllableClock(start time.Time) *controllableClock {
	return &controllableClock{
		now:    start.UTC(),
		notify: make(chan struct{}, 32),
	}
}

func (c *controllableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *controllableClock) Wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}

	c.mu.Lock()
	w := &clockWaiter{
		target: c.now.Add(d),
		ready:  make(chan struct{}),
	}
	c.waiters = append(c.waiters, w)
	c.mu.Unlock()

	select {
	case c.notify <- struct{}{}:
	default:
	}

	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		c.removeWaiter(w)
		return ctx.Err()
	}
}

func (c *controllableClock) removeWaiter(target *clockWaiter) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i, w := range c.waiters {
		if w == target {
			c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
			return
		}
	}
}

func (c *controllableClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	remaining := c.waiters[:0]
	var toWake []*clockWaiter
	for _, w := range c.waiters {
		if !c.now.Before(w.target) {
			toWake = append(toWake, w)
			continue
		}
		remaining = append(remaining, w)
	}
	c.waiters = remaining
	c.mu.Unlock()

	for _, w := range toWake {
		close(w.ready)
	}
}

func (c *controllableClock) WaitForTarget(t *testing.T, want time.Time) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()

	for {
		c.mu.Lock()
		for _, w := range c.waiters {
			if w.target.Equal(want) {
				c.mu.Unlock()
				return
			}
		}
		c.mu.Unlock()

		select {
		case <-c.notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for scheduled target %v", want)
		}
	}
}

func (c *controllableClock) WaitForAnyWaiter(t *testing.T) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()

	for {
		c.mu.Lock()
		count := len(c.waiters)
		c.mu.Unlock()
		if count > 0 {
			return
		}

		select {
		case <-c.notify:
		case <-deadline.C:
			t.Fatal("timed out waiting for active clock waiter")
		}
	}
}

func receivePass(t *testing.T, ch <-chan environments.ReclaimReport) environments.ReclaimReport {
	t.Helper()
	select {
	case rep := <-ch:
		return rep
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reclaim pass")
		return environments.ReclaimReport{}
	}
}

func TestReclaimDeadlineBoundariesPolicyAndStoppedVM(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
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

	passes := make(chan environments.ReclaimReport, 16)
	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval:  time.Hour,
		RetryInterval: time.Minute,
		Wait:          clock.Wait,
		OnPass:        func(rep environments.ReclaimReport) { passes <- rep },
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()

	// Initial recovery pass runs immediately with no resources.
	initPass := receivePass(t, passes)
	if len(initPass.Reclaimed) != 0 || len(initPass.Failures) != 0 {
		t.Fatalf("unexpected initial pass: %+v", initPass)
	}
	clock.WaitForAnyWaiter(t)

	// Stable resource with active demo must never be selected.
	stable, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, stable.ID, environments.DemoInput{Port: 8001}); err != nil {
		t.Fatal(err)
	}

	// On-demand resource with omitted expiration must never be selected.
	openEnded, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, openEnded.ID, environments.DemoInput{Port: 8002}); err != nil {
		t.Fatal(err)
	}

	// On-demand resource with deadline and two active demos.
	deadline := start.Add(30 * time.Minute)
	expRunning, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, expRunning.ID, environments.DemoInput{Port: 8080, Name: "web"}); err != nil {
		t.Fatal(err)
	}
	earlyDemoExp := start.Add(15 * time.Minute)
	if _, err = broker.RequestDemo(ctx, expRunning.ID, environments.DemoInput{Port: 8443, Protocol: "https", ExpiresAt: &earlyDemoExp}); err != nil {
		t.Fatal(err)
	}

	// Second on-demand resource with the same deadline, stopped before due.
	expStopped, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Stop(ctx, expStopped.ID); err != nil {
		t.Fatal(err)
	}

	// Reclaimer must wake up on creation and schedule the exact deadline.
	clock.WaitForTarget(t, deadline)

	// 1ns before deadline: resources remain available and are NOT reclaimed.
	clock.Advance(30*time.Minute - time.Nanosecond)
	if _, err = broker.RunWorkload(ctx, expRunning.ID, environments.WorkloadInput{Command: []string{"echo", "alive"}}); err != nil {
		t.Fatalf("resource should remain usable 1ns before deadline: %v", err)
	}
	insp, err := broker.Inspect(ctx, expRunning.ID)
	if err != nil || insp.Expired || len(insp.Demos) != 2 {
		t.Fatalf("unexpected inspection 1ns before deadline: %+v err=%v", insp, err)
	}
	repBefore, err := broker.ReclaimExpired(ctx)
	if err != nil || len(repBefore.Reclaimed) != 0 {
		t.Fatalf("expected 0 reclaimed 1ns before deadline, got %+v err=%v", repBefore, err)
	}

	// Advance 1ns to exact deadline with NO further requests arriving.
	clock.Advance(time.Nanosecond)
	duePass := receivePass(t, passes)
	if len(duePass.Failures) != 0 {
		t.Fatalf("unexpected cleanup failures: %+v", duePass.Failures)
	}
	wantReclaimed := []string{expRunning.ID, expStopped.ID}
	slices.Sort(wantReclaimed)
	gotReclaimed := slices.Clone(duePass.Reclaimed)
	slices.Sort(gotReclaimed)
	if !slices.Equal(gotReclaimed, wantReclaimed) {
		t.Fatalf("reclaimed = %v, want %v", duePass.Reclaimed, wantReclaimed)
	}

	// Both expired rentals and their demos are released on the provider and forgotten.
	for _, id := range wantReclaimed {
		if _, err = broker.Get(ctx, id); !errors.Is(err, environments.ErrNotFound) {
			t.Fatalf("expected %s to be deleted, got %v", id, err)
		}
	}
	if provider.InstanceCount() != 2 {
		t.Fatalf("expected only stable and open-ended instances remaining, got %d", provider.InstanceCount())
	}
	if provider.HasInstance("alpha-vm-3") || provider.HasInstance("alpha-vm-4") {
		t.Fatalf("expired provider handles were not released")
	}
	if provider.DemoCount("alpha-vm-3") != 0 {
		t.Fatalf("expired resource demos were not closed")
	}

	// Advance a full year: stable and open-ended on-demand remain untouched and usable.
	clock.Advance(365 * 24 * time.Hour)
	latePass := receivePass(t, passes)
	if len(latePass.Reclaimed) != 0 || len(latePass.Failures) != 0 {
		t.Fatalf("expected no cleanup of stable/open-ended resources, got %+v", latePass)
	}
	for _, id := range []string{stable.ID, openEnded.ID} {
		if _, err = broker.RunWorkload(ctx, id, environments.WorkloadInput{Command: []string{"uname"}}); err != nil {
			t.Fatalf("protected resource %s became unusable: %v", id, err)
		}
		demos, err := broker.ListDemos(ctx, id)
		if err != nil || len(demos) != 1 {
			t.Fatalf("protected resource %s lost demo: %+v err=%v", id, demos, err)
		}
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}
}

func TestReclaimRestartedResourceRetainsOriginalDeadline(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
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

	passes := make(chan environments.ReclaimReport, 8)
	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval: 2 * time.Hour,
		Wait:         clock.Wait,
		OnPass:       func(rep environments.ReclaimReport) { passes <- rep },
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()
	receivePass(t, passes)
	clock.WaitForAnyWaiter(t)

	deadline := start.Add(time.Hour)
	res, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 3000}); err != nil {
		t.Fatal(err)
	}
	clock.WaitForTarget(t, deadline)

	// Stop at +10m, restart at +20m, open a fresh demo.
	clock.Advance(10 * time.Minute)
	if _, err = broker.Stop(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * time.Minute)
	restarted, err := broker.Restart(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.ExpiresAt == nil || !restarted.ExpiresAt.Equal(deadline) {
		t.Fatalf("restart changed deadline: got %v want %v", restarted.ExpiresAt, deadline)
	}
	if _, err = broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 4000}); err != nil {
		t.Fatal(err)
	}

	// Available right up to 1ns before original deadline.
	clock.Advance(40*time.Minute - time.Nanosecond)
	if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); err != nil {
		t.Fatalf("restarted resource failed before deadline: %v", err)
	}

	// Reclaimed automatically at exact original deadline along with its new demo.
	clock.Advance(time.Nanosecond)
	rep := receivePass(t, passes)
	if !slices.Equal(rep.Reclaimed, []string{res.ID}) {
		t.Fatalf("expected restarted resource reclaimed, got %+v", rep)
	}
	if provider.InstanceCount() != 0 {
		t.Fatalf("expected provider instance deleted, got %d", provider.InstanceCount())
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatal(err)
	}
}

func TestReclaimTransientFailuresObservableAndRetryable(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
	store := &environments.MemoryStore{}

	errDemo503 := errors.New("demo gateway 503")
	errVM503 := errors.New("compute api 503")

	var failCloseDemo atomic.Bool
	var failDeleteVM atomic.Bool
	failCloseDemo.Store(true)
	failDeleteVM.Store(true)

	var mu sync.Mutex
	var closedDemoHandles []string
	var deletedVMHandles []string

	flaky := fakeprovider.New(fakeprovider.Config{
		Name: "flaky",
		Now:  clock.Now,
		OnCloseDemo: func(_ context.Context, _, demoHandle string) error {
			if failCloseDemo.Load() {
				return errDemo503
			}
			mu.Lock()
			closedDemoHandles = append(closedDemoHandles, demoHandle)
			mu.Unlock()
			return nil
		},
		OnDelete: func(_ context.Context, handle string) error {
			if failDeleteVM.Load() {
				return errVM503
			}
			mu.Lock()
			deletedVMHandles = append(deletedVMHandles, handle)
			mu.Unlock()
			return nil
		},
	})
	healthy := fakeprovider.New(fakeprovider.Config{Name: "healthy", Now: clock.Now})

	broker, err := environments.New(ctx, environments.Config{
		Store: store,
		Providers: map[string]environments.Provider{
			"flaky":   flaky,
			"healthy": healthy,
		},
		Now: clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	passes := make(chan environments.ReclaimReport, 8)
	errEvents := make(chan environments.ReclaimFailure, 8)
	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval:  time.Hour,
		RetryInterval: 30 * time.Second,
		Wait:          clock.Wait,
		OnPass:        func(rep environments.ReclaimReport) { passes <- rep },
		OnError:       func(f environments.ReclaimFailure) { errEvents <- f },
	})
	if err != nil {
		t.Fatal(err)
	}

	deadline := start.Add(5 * time.Minute)
	rFlaky, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "flaky",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, rFlaky.ID, environments.DemoInput{Port: 8080}); err != nil {
		t.Fatal(err)
	}
	rHealthy, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "healthy",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()
	receivePass(t, passes)
	clock.WaitForTarget(t, deadline)

	// Pass 1 at deadline: healthy succeeds while flaky fails on CloseDemo.
	clock.Advance(5 * time.Minute)
	p1 := receivePass(t, passes)
	if !slices.Equal(p1.Reclaimed, []string{rHealthy.ID}) {
		t.Fatalf("healthy resource should reclaim despite flaky failure: %+v", p1)
	}
	if len(p1.Failures) != 1 || p1.Failures[0].ResourceID != rFlaky.ID || !errors.Is(p1.Failures[0].Err, errDemo503) {
		t.Fatalf("expected observable demo cleanup failure, got %+v", p1.Failures)
	}
	ev1 := <-errEvents
	if ev1.ResourceID != rFlaky.ID || ev1.Vendor != "flaky" || !errors.Is(ev1.Err, errDemo503) {
		t.Fatalf("unexpected OnError event 1: %+v", ev1)
	}
	if !errors.Is(reclaimer.LastError(), errDemo503) {
		t.Fatalf("LastError = %v, want %v", reclaimer.LastError(), errDemo503)
	}
	if got, err := broker.Get(ctx, rFlaky.ID); err != nil || got.State != environments.StateFailed {
		t.Fatalf("failed resource should stay preserved as failed: %+v err=%v", got, err)
	}

	// Pass 2 after RetryInterval: demo closes, VM delete fails transiently.
	clock.WaitForTarget(t, deadline.Add(30*time.Second))
	failCloseDemo.Store(false)
	clock.Advance(30 * time.Second)

	p2 := receivePass(t, passes)
	if len(p2.Reclaimed) != 0 || len(p2.Failures) != 1 || !errors.Is(p2.Failures[0].Err, errVM503) {
		t.Fatalf("expected VM delete failure on pass 2, got %+v", p2)
	}
	ev2 := <-errEvents
	if !errors.Is(ev2.Err, errVM503) {
		t.Fatalf("unexpected OnError event 2: %+v", ev2)
	}

	// Pass 3 after another RetryInterval: VM delete succeeds, demo is not closed twice.
	clock.WaitForTarget(t, deadline.Add(time.Minute))
	failDeleteVM.Store(false)
	clock.Advance(30 * time.Second)

	p3 := receivePass(t, passes)
	if !slices.Equal(p3.Reclaimed, []string{rFlaky.ID}) || len(p3.Failures) != 0 {
		t.Fatalf("expected retry success on pass 3, got %+v", p3)
	}
	if reclaimer.LastError() != nil {
		t.Fatalf("expected LastError cleared after clean pass, got %v", reclaimer.LastError())
	}
	lastRep, ok := reclaimer.LastReport()
	if !ok || !slices.Equal(lastRep.Reclaimed, []string{rFlaky.ID}) {
		t.Fatalf("unexpected LastReport: %+v ok=%v", lastRep, ok)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(closedDemoHandles) != 1 || len(deletedVMHandles) != 1 {
		t.Fatalf("expected exactly one demo close and one VM delete, demos=%v vms=%v", closedDemoHandles, deletedVMHandles)
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatal(err)
	}
}

func TestReclaimRepeatedAndConcurrentManualDeletionSafety(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	clock := newControllableClock(start)
	store := &environments.MemoryStore{}

	var (
		gateMu      sync.Mutex
		blockHandle string
		entered     chan struct{}
		release     chan struct{}
		deleteCount = map[string]int{}
	)

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		Now:  clock.Now,
		OnDelete: func(_ context.Context, handle string) error {
			gateMu.Lock()
			deleteCount[handle]++
			shouldBlock := handle == blockHandle
			ent := entered
			rel := release
			gateMu.Unlock()

			if shouldBlock {
				close(ent)
				<-rel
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

	// Protected unrelated resources that must never be deleted.
	stable, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	laterExp := start.Add(2 * time.Hour)
	futureOnDemand, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &laterExp,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Repeated cleanup does not double-report or touch unrelated resources.
	exp1 := start.Add(time.Minute)
	r1, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &exp1,
	})
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)

	first, err := broker.ReclaimExpired(ctx)
	if err != nil || !slices.Equal(first.Reclaimed, []string{r1.ID}) {
		t.Fatalf("first reclaim = %+v err=%v", first, err)
	}
	second, err := broker.ReclaimExpired(ctx)
	if err != nil || len(second.Reclaimed) != 0 || len(second.Failures) != 0 {
		t.Fatalf("repeated reclaim reported false work: %+v err=%v", second, err)
	}

	// 2. Manual Delete wins lock -> ReclaimExpired defers without false success.
	exp2 := clock.Now().Add(time.Minute)
	r2, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &exp2,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := store.Read(ctx)
	h2 := snap.Resources[r2.ID].ProviderHandle
	clock.Advance(time.Minute)

	gateMu.Lock()
	blockHandle = h2
	entered = make(chan struct{})
	release = make(chan struct{})
	gateMu.Unlock()

	manualDone := make(chan error, 1)
	go func() { manualDone <- broker.Delete(ctx, r2.ID) }()
	<-entered

	reclaimDuringManual, err := broker.ReclaimExpired(ctx)
	if err != nil || len(reclaimDuringManual.Reclaimed) != 0 || !slices.Equal(reclaimDuringManual.Deferred, []string{r2.ID}) {
		t.Fatalf("expected deferred reclaim during manual delete, got %+v err=%v", reclaimDuringManual, err)
	}

	close(release)
	if err = <-manualDone; err != nil {
		t.Fatalf("manual delete failed: %v", err)
	}
	reclaimAfterManual, err := broker.ReclaimExpired(ctx)
	if err != nil || len(reclaimAfterManual.Reclaimed) != 0 {
		t.Fatalf("expected no reclaim after manual delete, got %+v err=%v", reclaimAfterManual, err)
	}

	// 3. ReclaimExpired wins lock -> manual Delete gets ErrConflict then ErrNotFound.
	exp3 := clock.Now().Add(time.Minute)
	r3, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &exp3,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, _ = store.Read(ctx)
	h3 := snap.Resources[r3.ID].ProviderHandle
	clock.Advance(time.Minute)

	gateMu.Lock()
	blockHandle = h3
	entered = make(chan struct{})
	release = make(chan struct{})
	gateMu.Unlock()

	reclaimDone := make(chan environments.ReclaimReport, 1)
	go func() {
		rep, _ := broker.ReclaimExpired(ctx)
		reclaimDone <- rep
	}()
	<-entered

	if err = broker.Delete(ctx, r3.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict for manual delete during reclaim, got %v", err)
	}

	close(release)
	reclaimWinner := <-reclaimDone
	if !slices.Equal(reclaimWinner.Reclaimed, []string{r3.ID}) {
		t.Fatalf("expected reclaim winner, got %+v", reclaimWinner)
	}
	if err = broker.Delete(ctx, r3.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for manual delete after reclaim, got %v", err)
	}

	// 4. Unsynchronized concurrent race: exactly one caller claims deletion.
	gateMu.Lock()
	blockHandle = ""
	gateMu.Unlock()

	exp4 := clock.Now().Add(time.Minute)
	r4, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &exp4,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, _ = store.Read(ctx)
	h4 := snap.Resources[r4.ID].ProviderHandle
	clock.Advance(time.Minute)

	var successes atomic.Int32
	var wg sync.WaitGroup
	startRace := make(chan struct{})
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startRace
			if idx%2 == 0 {
				if delErr := broker.Delete(ctx, r4.ID); delErr == nil {
					successes.Add(1)
				}
				return
			}
			rep, recErr := broker.ReclaimExpired(ctx)
			if recErr == nil && slices.Contains(rep.Reclaimed, r4.ID) {
				successes.Add(1)
			}
		}(i)
	}
	close(startRace)
	wg.Wait()

	if successes.Load() != 1 {
		t.Fatalf("expected exactly 1 deletion success across concurrent callers, got %d", successes.Load())
	}

	gateMu.Lock()
	for _, h := range []string{h2, h3, h4} {
		if deleteCount[h] != 1 {
			t.Fatalf("provider.Delete count for %s = %d, want 1", h, deleteCount[h])
		}
	}
	gateMu.Unlock()

	// Unrelated resources must still exist and remain untouched.
	for _, id := range []string{stable.ID, futureOnDemand.ID} {
		if got, err := broker.Get(ctx, id); err != nil || got.State != environments.StateRunning {
			t.Fatalf("unrelated resource %s was affected: %+v err=%v", id, got, err)
		}
	}
}

func TestReclaimDeferredConflictAndPartialFailedCreateRetry(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC)
	clock := newControllableClock(start)
	store := &environments.MemoryStore{}

	workEntered := make(chan struct{})
	workRelease := make(chan struct{})
	errBoot := errors.New("cloud-init failed")
	failNextCreate := false

	var deletedHandles []string
	var delMu sync.Mutex
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		Now:  clock.Now,
		OnCreate: func(_ context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
			if failNextCreate {
				return environments.Instance{Handle: "alpha-partial-1"}, errBoot
			}
			return environments.Instance{Handle: "alpha-busy-1", State: environments.StateRunning}, nil
		},
		OnRunWorkload: func(_ context.Context, _ string, _ environments.WorkloadInput) (environments.WorkloadResult, error) {
			close(workEntered)
			<-workRelease
			return environments.WorkloadResult{ExitCode: 0}, nil
		},
		OnDelete: func(_ context.Context, handle string) error {
			delMu.Lock()
			deletedHandles = append(deletedHandles, handle)
			delMu.Unlock()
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

	passes := make(chan environments.ReclaimReport, 8)
	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval:  time.Hour,
		RetryInterval: 20 * time.Second,
		Wait:          clock.Wait,
		OnPass:        func(rep environments.ReclaimReport) { passes <- rep },
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- reclaimer.Run(runCtx) }()
	receivePass(t, passes)
	clock.WaitForAnyWaiter(t)

	deadline := start.Add(5 * time.Minute)
	busyRes, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Partial failed create with deadline retains handle for automatic cleanup.
	failNextCreate = true
	if _, err = broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	}); !errors.Is(err, errBoot) {
		t.Fatalf("expected errBoot, got %v", err)
	}
	clock.WaitForTarget(t, deadline)

	// Start an in-flight workload before the deadline arrives.
	var releaseOnce sync.Once
	releaseWork := func() { releaseOnce.Do(func() { close(workRelease) }) }
	defer releaseWork()

	workDone := make(chan error, 1)
	go func() {
		_, runErr := broker.RunWorkload(ctx, busyRes.ID, environments.WorkloadInput{Command: []string{"sleep"}})
		workDone <- runErr
	}()
	<-workEntered

	// At deadline: partial failed create is reclaimed, busy resource is deferred without false success.
	clock.Advance(5 * time.Minute)
	p1 := receivePass(t, passes)
	if len(p1.Reclaimed) != 1 || !slices.Equal(p1.Deferred, []string{busyRes.ID}) || len(p1.Failures) != 0 {
		t.Fatalf("unexpected pass with active workload: %+v", p1)
	}

	// Finish workload and advance RetryInterval -> busy resource is reclaimed on retry.
	releaseWork()
	if err = <-workDone; err != nil {
		t.Fatalf("in-flight workload failed: %v", err)
	}
	clock.WaitForTarget(t, deadline.Add(20*time.Second))
	clock.Advance(20 * time.Second)

	p2 := receivePass(t, passes)
	if !slices.Equal(p2.Reclaimed, []string{busyRes.ID}) || len(p2.Failures) != 0 {
		t.Fatalf("expected deferred resource reclaimed on retry, got %+v", p2)
	}

	delMu.Lock()
	defer delMu.Unlock()
	if !slices.Contains(deletedHandles, "alpha-partial-1") || !slices.Contains(deletedHandles, "alpha-busy-1") {
		t.Fatalf("missing deleted handles: %v", deletedHandles)
	}

	cancelRun()
	if err = <-runDone; err != nil {
		t.Fatal(err)
	}
}
