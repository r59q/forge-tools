package environments

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultPollInterval bounds how long Reclaimer waits between scans when no
	// earlier resource deadline or retry is due.
	DefaultPollInterval = time.Minute
	// DefaultRetryInterval is the delay before retrying failed or conflicting
	// resource cleanups.
	DefaultRetryInterval = 30 * time.Second
)

type wakeReason int

const (
	wakeStopped wakeReason = iota
	wakeTimer
	wakeEvent
)

// ReclaimConfig configures a long-running Reclaimer.
type ReclaimConfig struct {
	// PollInterval bounds how long Run waits when no earlier deadline or retry
	// is scheduled. Zero uses DefaultPollInterval. Negative values are invalid.
	PollInterval time.Duration
	// RetryInterval is how long Run waits before retrying failed or conflicting
	// cleanups. Zero uses DefaultRetryInterval. Negative values are invalid.
	RetryInterval time.Duration
	// ShutdownTimeout bounds how long an in-flight resource deletion may finish
	// after Run's context is canceled. Zero cancels in-flight deletions
	// immediately. In both cases no new resource deletions start after
	// cancellation. Negative values are invalid.
	ShutdownTimeout time.Duration
	// Wait pauses until d elapses or ctx is canceled. Defaults to time.NewTimer.
	// Supply a controllable implementation for deterministic tests.
	Wait func(ctx context.Context, d time.Duration) error
	// OnPass, if set, is invoked after each completed cleanup pass.
	OnPass func(ReclaimReport)
	// OnError, if set, is invoked for each resource cleanup failure and for
	// pass-level store read failures (with empty ResourceID).
	OnError func(ReclaimFailure)
}

// Reclaimer automatically reclaims expired on-demand resources for a Broker.
// It is designed for long-running services with immediate startup recovery,
// deadline-aware wakeups, retry on transient failures and controlled shutdown.
type Reclaimer struct {
	broker          *Broker
	pollInterval    time.Duration
	retryInterval   time.Duration
	shutdownTimeout time.Duration
	waitFn          func(context.Context, time.Duration) error
	onPass          func(ReclaimReport)
	onError         func(ReclaimFailure)

	mu         sync.Mutex
	running    bool
	hasReport  bool
	lastReport ReclaimReport
	lastErr    error
}

// NewReclaimer validates cfg and returns a Reclaimer attached to broker.
func NewReclaimer(broker *Broker, cfg ReclaimConfig) (*Reclaimer, error) {
	if broker == nil {
		return nil, fmt.Errorf("%w: broker is required", ErrInvalid)
	}
	if cfg.PollInterval < 0 || cfg.RetryInterval < 0 || cfg.ShutdownTimeout < 0 {
		return nil, fmt.Errorf("%w: reclaim intervals cannot be negative", ErrInvalid)
	}

	pollInterval := cfg.PollInterval
	if pollInterval == 0 {
		pollInterval = DefaultPollInterval
	}

	retryInterval := cfg.RetryInterval
	if retryInterval == 0 {
		retryInterval = DefaultRetryInterval
	}

	waitFn := cfg.Wait
	if waitFn == nil {
		waitFn = defaultWait
	}

	return &Reclaimer{
		broker:          broker,
		pollInterval:    pollInterval,
		retryInterval:   retryInterval,
		shutdownTimeout: cfg.ShutdownTimeout,
		waitFn:          waitFn,
		onPass:          cfg.OnPass,
		onError:         cfg.OnError,
	}, nil
}

// ReclaimOnce runs one synchronous expiration cleanup pass, updates the latest
// status snapshot and triggers configured observers.
func (r *Reclaimer) ReclaimOnce(ctx context.Context) (ReclaimReport, error) {
	report, err := r.broker.ReclaimExpired(ctx)
	r.recordPass(report, err)

	return cloneReclaimReport(report), err
}

// LastReport returns a copy of the most recent completed pass report, or false
// if no pass has completed yet.
func (r *Reclaimer) LastReport() (ReclaimReport, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.hasReport {
		return ReclaimReport{}, false
	}

	return cloneReclaimReport(r.lastReport), true
}

// LastError returns the most recent pass error, or nil when the last pass had
// no failures.
func (r *Reclaimer) LastError() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.lastErr
}

// Run performs an immediate recovery sweep and then reclaims expired on-demand
// resources as deadlines arrive until ctx is canceled or the broker is closed.
// It returns nil after controlled shutdown completes, or ErrConflict if Run is
// already active or the broker is already closed.
func (r *Reclaimer) Run(ctx context.Context) error {
	if err := r.beginRun(); err != nil {
		return err
	}
	defer r.endRun()

	if ctx.Err() != nil {
		return nil
	}

	sub, unsubscribe := r.broker.subscribeDeadlines()
	defer unsubscribe()
	closed := r.broker.closeSignal()

	// Immediate startup sweep catches rentals that became overdue while stopped.
	report, err := r.runPass(ctx)
	retryAt, attempted := r.nextRetryState(report, err)

	for {
		if ctx.Err() != nil || r.broker.isClosed() {
			return nil
		}

		sub.takeEarliest()
		drainSignal(sub.ch)
		target, planErr := r.planNextTarget(ctx, retryAt, attempted)
		if planErr != nil {
			return nil
		}

		if delay := target.Sub(r.broker.now()); delay > 0 {
			reason := r.waitForNext(ctx, target, delay, sub, closed)
			if reason == wakeStopped {
				return nil
			}
			if reason == wakeEvent {
				continue
			}
		}

		report, err = r.runPass(ctx)
		retryAt, attempted = r.nextRetryState(report, err)
	}
}

func (r *Reclaimer) beginRun() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || r.broker.isClosed() {
		return ErrConflict
	}

	r.running = true
	return nil
}

func (r *Reclaimer) endRun() {
	r.mu.Lock()
	r.running = false
	r.mu.Unlock()
}

func (r *Reclaimer) runPass(runCtx context.Context) (ReclaimReport, error) {
	if r.shutdownTimeout <= 0 {
		report, err := r.broker.reclaimExpired(runCtx, runCtx)
		r.recordPass(report, err)
		return report, err
	}

	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(runCtx))
	graceCtx, cancelGrace := context.WithCancel(context.WithoutCancel(runCtx))
	passDone := make(chan struct{})
	watcherDone := make(chan struct{})

	go func() {
		defer close(watcherDone)
		select {
		case <-passDone:
			return
		case <-runCtx.Done():
		}

		if r.waitFn(graceCtx, r.shutdownTimeout) == nil {
			cancelWork()
		}
	}()

	report, err := r.broker.reclaimExpired(runCtx, workCtx)
	close(passDone)
	cancelGrace()
	<-watcherDone
	cancelWork()

	r.recordPass(report, err)
	return report, err
}

func (r *Reclaimer) recordPass(report ReclaimReport, err error) {
	snap := cloneReclaimReport(report)
	if len(snap.Failures) == 0 && r.isShutdownErr(err) {
		err = nil
	}

	r.mu.Lock()
	r.hasReport = true
	r.lastReport = snap
	r.lastErr = err
	r.mu.Unlock()

	if r.onError != nil {
		for _, f := range snap.Failures {
			r.onError(f)
		}
		if len(snap.Failures) == 0 && err != nil {
			r.onError(ReclaimFailure{Err: err})
		}
	}
	if r.onPass != nil {
		r.onPass(cloneReclaimReport(snap))
	}
}

func (r *Reclaimer) isShutdownErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	return errors.Is(err, ErrConflict) && r.broker.isClosed()
}

func (r *Reclaimer) nextRetryState(report ReclaimReport, err error) (time.Time, map[string]bool) {
	if err == nil && len(report.Failures) == 0 && len(report.Deferred) == 0 {
		return time.Time{}, nil
	}

	attempted := make(map[string]bool, len(report.Failures)+len(report.Deferred))
	for _, f := range report.Failures {
		if f.ResourceID != "" {
			attempted[f.ResourceID] = true
		}
	}
	for _, id := range report.Deferred {
		attempted[id] = true
	}

	return r.broker.now().Add(r.retryInterval), attempted
}

func (r *Reclaimer) planNextTarget(ctx context.Context, retryAt time.Time, attempted map[string]bool) (time.Time, error) {
	now := r.broker.now()
	target := now.Add(r.pollInterval)
	if !retryAt.IsZero() {
		if !now.Before(retryAt) {
			return now, nil
		}
		if retryAt.Before(target) {
			target = retryAt
		}
	}

	resources, err := r.broker.List(ctx)
	if err != nil {
		if ctx.Err() != nil || r.broker.isClosed() {
			return time.Time{}, err
		}
		r.recordPlanError(err)
		if retryTarget := now.Add(r.retryInterval); retryTarget.Before(target) {
			target = retryTarget
		}
		return target, nil
	}

	for _, res := range resources {
		if res.Segment != SegmentOnDemand || res.ExpiresAt == nil {
			continue
		}
		if res.ExpiredAt(now) {
			if !attempted[res.ID] {
				return now, nil
			}
			continue
		}
		if res.ExpiresAt.Before(target) {
			target = *res.ExpiresAt
		}
	}

	return target, nil
}

func (r *Reclaimer) recordPlanError(err error) {
	r.mu.Lock()
	r.lastErr = err
	r.mu.Unlock()

	if r.onError != nil {
		r.onError(ReclaimFailure{Err: err})
	}
}

func (r *Reclaimer) waitForNext(
	ctx context.Context,
	target time.Time,
	delay time.Duration,
	sub *deadlineSub,
	closed <-chan struct{},
) wakeReason {
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan struct{})
	stopped := make(chan struct{})
	var mu sync.Mutex
	wokeByEvent := false

	go func() {
		defer close(stopped)
		for {
			select {
			case <-sub.ch:
				if exp := sub.takeEarliest(); !exp.IsZero() && exp.Before(target) {
					mu.Lock()
					wokeByEvent = true
					mu.Unlock()
					cancel()
					return
				}
			case <-closed:
				cancel()
				return
			case <-done:
				return
			}
		}
	}()

	err := r.waitFn(waitCtx, delay)
	close(done)
	<-stopped

	if ctx.Err() != nil || r.broker.isClosed() {
		return wakeStopped
	}

	mu.Lock()
	event := wokeByEvent
	mu.Unlock()
	if event && err != nil {
		return wakeEvent
	}

	return wakeTimer
}

func drainSignal(ch <-chan struct{}) {
	select {
	case <-ch:
	default:
	}
}

func defaultWait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
