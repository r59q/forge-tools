package runner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// CompleteStage delivers the typed output for a stage currently in StageWaiting
// and advances downstream stages once. Repeated signals for an already
// succeeded stage are idempotent no-ops with Duplicate=true and never re-invoke
// successors. Signals arriving after a run failed or was cancelled are ignored
// without advancing downstream stages.
func (r *Runner) CompleteStage(
	ctx context.Context,
	runID string,
	nodeID string,
	output stage.PortValue,
) (TransitionResult, error) {
	rs, ok := r.lookupRun(runID)
	if !ok {
		return TransitionResult{}, fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}

	applied, duplicate, events, err := r.applyStageCompletion(rs, nodeID, output)
	if err != nil {
		return TransitionResult{}, err
	}

	r.emitAll(events)
	if applied {
		r.advance(ctx, rs)
	}

	return TransitionResult{
		Applied:   applied,
		Duplicate: duplicate,
		Snapshot:  rs.snapshot(),
	}, nil
}

func (r *Runner) applyStageCompletion(
	rs *runState,
	nodeID string,
	output stage.PortValue,
) (applied, duplicate bool, events []Event, err error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	st, ok := rs.stages[nodeID]
	if !ok {
		return false, false, nil, fmt.Errorf("%w: %q", ErrStageNotFound, nodeID)
	}

	if st.status == StageSucceeded {
		return false, true, nil, nil
	}
	if rs.status.Terminal() {
		return false, false, nil, nil
	}
	if st.status != StageWaiting {
		return false, false, nil, fmt.Errorf("%w: stage %q is %s", ErrStageNotWaiting, nodeID, st.status)
	}

	if err := validateStageOutput(st.node.Kind, output); err != nil {
		return false, false, nil, err
	}

	now := r.now()
	cloned := clonePortValue(output)
	st.output = &cloned
	st.waitingReason = ""
	st.status = StageSucceeded
	st.finishedAt = now
	rs.status = RunRunning

	if st.node.Kind == blueprint.KindSandbox && cloned.Sandbox != nil {
		rs.sandboxes = append(rs.sandboxes, &provisionedSandbox{
			nodeID: nodeID,
			ref:    cloneSandboxRef(*cloned.Sandbox),
		})
	}

	ev := Event{
		Kind:        EventStageSucceeded,
		Run:         rs.run,
		RunStatus:   RunRunning,
		NodeID:      nodeID,
		NodeKind:    st.node.Kind,
		StageStatus: StageSucceeded,
		At:          now,
	}

	return true, false, []Event{ev}, nil
}

// FailStage reports an external failure for a stage currently in StageWaiting,
// identifies the affected stage, prevents downstream stages from running and
// releases provisioned sandboxes. Repeated failure signals are idempotent.
func (r *Runner) FailStage(
	ctx context.Context,
	runID string,
	nodeID string,
	cause error,
) (TransitionResult, error) {
	if cause == nil {
		return TransitionResult{}, fmt.Errorf("%w: failure cause is required", ErrInvalid)
	}

	rs, ok := r.lookupRun(runID)
	if !ok {
		return TransitionResult{}, fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}

	applied, duplicate, needFinalize, events, err := r.applyStageFailure(rs, nodeID, cause)
	if err != nil {
		return TransitionResult{}, err
	}

	r.emitAll(events)
	if needFinalize {
		r.finalize(ctx, rs)
	}

	return TransitionResult{
		Applied:   applied,
		Duplicate: duplicate,
		Snapshot:  rs.snapshot(),
	}, nil
}

func (r *Runner) applyStageFailure(
	rs *runState,
	nodeID string,
	cause error,
) (applied, duplicate, needFinalize bool, events []Event, err error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	st, ok := rs.stages[nodeID]
	if !ok {
		return false, false, false, nil, fmt.Errorf("%w: %q", ErrStageNotFound, nodeID)
	}

	if st.status == StageFailed {
		return false, true, false, nil, nil
	}
	if rs.status.Terminal() {
		return false, false, false, nil, nil
	}
	if st.status != StageWaiting {
		return false, false, false, nil, fmt.Errorf("%w: stage %q is %s", ErrStageNotWaiting, nodeID, st.status)
	}

	events, needFinalize = haltOnStageErrorLocked(rs, st, cause, true, r.now())
	return true, false, needFinalize, events, nil
}

// Cancel cancels an active run, propagates context cancellation to any
// in-flight stage, skips downstream stages, identifies the affected stage and
// releases provisioned sandboxes once in-flight handlers return. Repeated
// cancellations are idempotent.
func (r *Runner) Cancel(ctx context.Context, runID string, reason string) (TransitionResult, error) {
	rs, ok := r.lookupRun(runID)
	if !ok {
		return TransitionResult{}, fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}

	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "run cancelled"
	}

	applied, duplicate, needFinalize, events := r.applyRunCancel(rs, msg)
	r.emitAll(events)
	if needFinalize {
		r.finalize(ctx, rs)
	}

	return TransitionResult{
		Applied:   applied,
		Duplicate: duplicate,
		Snapshot:  rs.snapshot(),
	}, nil
}

func (r *Runner) applyRunCancel(
	rs *runState,
	msg string,
) (applied, duplicate, needFinalize bool, events []Event) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if rs.status == RunCancelled {
		return false, true, false, nil
	}
	if rs.status.Terminal() {
		return false, false, false, nil
	}

	now := r.now()
	rs.status = RunCancelled
	rs.err = msg
	rs.affectedStage = findAffectedStageLocked(rs)
	rs.cancelActiveLocked()

	events = haltRemainingStagesLocked(rs, msg, now)
	if rs.inFlight == 0 && !rs.cleanupStarted {
		rs.cleanupStarted = true
		needFinalize = true
	}

	return true, false, needFinalize, events
}

func findAffectedStageLocked(rs *runState) string {
	for _, want := range []StageStatus{StageRunning, StageWaiting, StagePending} {
		for _, id := range rs.plan.order {
			if rs.stages[id].status == want {
				return id
			}
		}
	}

	return ""
}

func haltRemainingStagesLocked(rs *runState, reason string, now time.Time) []Event {
	var events []Event
	for _, id := range rs.plan.order {
		st := rs.stages[id]
		switch st.status {
		case StageWaiting:
			st.status = StageCancelled
			st.waitingReason = ""
			st.err = reason
			st.finishedAt = now
			events = append(events, Event{
				Kind:        EventStageCancelled,
				Run:         rs.run,
				RunStatus:   rs.status,
				NodeID:      id,
				NodeKind:    st.node.Kind,
				StageStatus: StageCancelled,
				Message:     reason,
				At:          now,
			})
		case StagePending:
			st.status = StageSkipped
			st.finishedAt = now
			events = append(events, Event{
				Kind:        EventStageSkipped,
				Run:         rs.run,
				RunStatus:   rs.status,
				NodeID:      id,
				NodeKind:    st.node.Kind,
				StageStatus: StageSkipped,
				At:          now,
			})
		}
	}

	return events
}

func validateStageOutput(kind blueprint.NodeKind, output stage.PortValue) error {
	wantKind, ok := canonicalOutputKind(kind)
	if !ok {
		return fmt.Errorf("%w: unsupported stage kind %q", ErrUnsupported, kind)
	}
	if output.Kind != wantKind {
		return fmt.Errorf("%w: stage kind %q requires port value kind %q, got %q", stage.ErrInvalid, kind, wantKind, output.Kind)
	}

	return output.Validate()
}
