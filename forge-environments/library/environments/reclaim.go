package environments

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

var errNotExpired = errors.New("environments: resource not expired")

// ReclaimFailure records one overdue resource whose automatic cleanup failed.
// Its handles remain preserved in the broker store so later passes can retry.
type ReclaimFailure struct {
	ResourceID string
	Vendor     string
	Err        error
}

// ReclaimReport summarizes one automatic expiration cleanup pass.
type ReclaimReport struct {
	// CheckedAt is the broker UTC timestamp used to evaluate deadlines.
	CheckedAt time.Time
	// Reclaimed lists IDs of overdue on-demand resources deleted by this pass.
	Reclaimed []string
	// AlreadyDeleted lists overdue IDs removed concurrently before this pass
	// acquired them. They are never reported in Reclaimed.
	AlreadyDeleted []string
	// Deferred lists overdue IDs skipped because another operation was in
	// progress (ErrConflict). They remain eligible on later passes.
	Deferred []string
	// Failures lists overdue resources whose cleanup failed; their handles
	// remain preserved for retry.
	Failures []ReclaimFailure
}

// Err returns a joined error covering all Failures in the report, or nil when
// every attempted cleanup succeeded or was concurrently handled.
func (r ReclaimReport) Err() error {
	if len(r.Failures) == 0 {
		return nil
	}

	errs := make([]error, 0, len(r.Failures))
	for _, f := range r.Failures {
		if f.Err == nil {
			continue
		}
		if f.ResourceID != "" {
			errs = append(errs, fmt.Errorf("reclaim %s: %w", f.ResourceID, f.Err))
			continue
		}
		errs = append(errs, f.Err)
	}

	return errors.Join(errs...)
}

func cloneReclaimReport(r ReclaimReport) ReclaimReport {
	r.Reclaimed = slices.Clone(r.Reclaimed)
	r.AlreadyDeleted = slices.Clone(r.AlreadyDeleted)
	r.Deferred = slices.Clone(r.Deferred)
	r.Failures = slices.Clone(r.Failures)

	return r
}

// ReclaimExpired deletes every on-demand resource whose deadline has arrived
// (now >= ExpiresAt), closing its tracked demo endpoints and releasing its
// vendor allocation regardless of whether the resource is running, stopped or
// failed. Stable resources and on-demand resources without a deadline are never
// selected. Transient failures are recorded in the returned report and joined
// into the returned error without stopping cleanup of other overdue resources.
func (b *Broker) ReclaimExpired(ctx context.Context) (ReclaimReport, error) {
	return b.reclaimExpired(ctx, ctx)
}

func (b *Broker) reclaimExpired(stopCtx, workCtx context.Context) (ReclaimReport, error) {
	now := b.now()
	report := ReclaimReport{CheckedAt: now}
	if err := stopCtx.Err(); err != nil {
		return report, err
	}

	resources, err := b.List(stopCtx)
	if err != nil {
		return report, err
	}

	for _, res := range resources {
		if !res.ExpiredAt(now) {
			continue
		}
		if err = stopCtx.Err(); err != nil {
			return report, err
		}
		if b.isClosed() {
			return report, ErrConflict
		}

		delErr := b.deleteResource(workCtx, res.ID, true)
		if stop, retErr := b.recordReclaimOutcome(&report, res, delErr); stop {
			return report, retErr
		}
	}

	return report, report.Err()
}

func (b *Broker) recordReclaimOutcome(report *ReclaimReport, res Resource, err error) (bool, error) {
	switch {
	case err == nil:
		report.Reclaimed = append(report.Reclaimed, res.ID)
	case errors.Is(err, ErrNotFound):
		report.AlreadyDeleted = append(report.AlreadyDeleted, res.ID)
	case errors.Is(err, errNotExpired):
		// Defensive guard: do not report or fail if deadline is no longer due.
	case errors.Is(err, ErrConflict):
		if b.isClosed() {
			return true, ErrConflict
		}
		report.Deferred = append(report.Deferred, res.ID)
	default:
		report.Failures = append(report.Failures, ReclaimFailure{
			ResourceID: res.ID,
			Vendor:     res.Vendor,
			Err:        err,
		})
	}

	return false, nil
}

func (b *Broker) isClosed() bool {
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()

	return closed
}

func (b *Broker) closeSignal() <-chan struct{} {
	return b.closedCh
}

type deadlineSub struct {
	broker   *Broker
	ch       chan struct{}
	earliest time.Time
}

func (s *deadlineSub) takeEarliest() time.Time {
	s.broker.mu.Lock()
	exp := s.earliest
	s.earliest = time.Time{}
	s.broker.mu.Unlock()

	return exp
}

func (b *Broker) subscribeDeadlines() (*deadlineSub, func()) {
	sub := &deadlineSub{
		broker: b,
		ch:     make(chan struct{}, 1),
	}
	b.mu.Lock()
	b.deadlineSubs[sub] = struct{}{}
	b.mu.Unlock()

	unsubscribe := func() {
		b.mu.Lock()
		delete(b.deadlineSubs, sub)
		b.mu.Unlock()
	}

	return sub, unsubscribe
}

func (b *Broker) notifyDeadline(exp time.Time) {
	b.mu.Lock()
	for sub := range b.deadlineSubs {
		if sub.earliest.IsZero() || exp.Before(sub.earliest) {
			sub.earliest = exp
		}
		select {
		case sub.ch <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
}
