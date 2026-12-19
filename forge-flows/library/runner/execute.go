package runner

import (
	"context"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func (r *Runner) advance(ctx context.Context, rs *runState) {
	for {
		nodeID, events, needFinalize := r.claimNextStage(ctx, rs)
		r.emitAll(events)

		if needFinalize {
			r.finalize(ctx, rs)
			return
		}
		if nodeID == "" {
			return
		}

		output, err := r.invokeStage(ctx, rs, nodeID)
		outcomeEvents, finalizeNow := r.recordStageOutcome(rs, nodeID, output, err)
		r.emitAll(outcomeEvents)

		if finalizeNow {
			r.finalize(ctx, rs)
			return
		}
	}
}

func (r *Runner) claimNextStage(ctx context.Context, rs *runState) (nodeID string, events []Event, needFinalize bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if rs.status.Terminal() {
		if rs.inFlight == 0 && !rs.cleanupStarted {
			rs.cleanupStarted = true
			return "", nil, true
		}
		return "", nil, false
	}

	nextID, hasWaiting := nextReadyStageLocked(rs)
	if nextID == "" {
		return r.handleNoReadyStageLocked(rs, hasWaiting)
	}

	if err := ctx.Err(); err != nil {
		events, needFinalize = haltOnStageErrorLocked(rs, rs.stages[nextID], err, false, r.now())
		return "", events, needFinalize
	}

	now := r.now()
	st := rs.stages[nextID]
	st.status = StageRunning
	st.startedAt = now
	rs.status = RunRunning
	rs.inFlight++

	ev := Event{
		Kind:        EventStageStarted,
		Run:         rs.run,
		RunStatus:   RunRunning,
		NodeID:      nextID,
		NodeKind:    st.node.Kind,
		StageStatus: StageRunning,
		At:          now,
	}

	return nextID, []Event{ev}, false
}

func nextReadyStageLocked(rs *runState) (readyID string, hasWaiting bool) {
	for _, id := range rs.plan.order {
		st := rs.stages[id]
		if st.status == StageWaiting {
			hasWaiting = true
			continue
		}
		if st.status != StagePending {
			continue
		}
		if readyID == "" && allUpstreamSucceededLocked(rs, id) {
			readyID = id
		}
	}

	return readyID, hasWaiting
}

func allUpstreamSucceededLocked(rs *runState, nodeID string) bool {
	for _, conn := range rs.plan.incoming[nodeID] {
		if rs.stages[conn.From.Node].status != StageSucceeded {
			return false
		}
	}

	return true
}

func (r *Runner) handleNoReadyStageLocked(rs *runState, hasWaiting bool) (string, []Event, bool) {
	if rs.inFlight > 0 {
		return "", nil, false
	}
	if hasWaiting {
		rs.status = RunWaiting
		return "", nil, false
	}

	rs.status = RunSucceeded
	rs.cancelActiveLocked()
	if !rs.cleanupStarted {
		rs.cleanupStarted = true
		return "", nil, true
	}

	return "", nil, false
}

func (r *Runner) recordStageOutcome(
	rs *runState,
	nodeID string,
	output stage.PortValue,
	cause error,
) ([]Event, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	rs.inFlight--
	st := rs.stages[nodeID]
	now := r.now()

	if rs.status.Terminal() {
		return recordTerminalStageOutcomeLocked(rs, st, output, cause, now)
	}
	if cause == nil {
		return recordStageSuccessLocked(rs, st, output, now), false
	}
	if errors.Is(cause, ErrPending) {
		return recordStageWaitingLocked(rs, st, cause, now), false
	}

	return haltOnStageErrorLocked(rs, st, cause, false, now)
}

func recordTerminalStageOutcomeLocked(
	rs *runState,
	st *stageState,
	output stage.PortValue,
	cause error,
	now time.Time,
) ([]Event, bool) {
	if cause == nil && st.node.Kind == blueprint.KindSandbox && output.Sandbox != nil {
		rs.sandboxes = append(rs.sandboxes, &provisionedSandbox{
			nodeID: st.node.ID,
			ref:    cloneSandboxRef(*output.Sandbox),
		})
	}

	stageStatus := StageCancelled
	evKind := EventStageCancelled
	msg := rs.err
	if rs.status == RunFailed && cause != nil && !errors.Is(cause, ErrPending) && !errors.Is(cause, context.Canceled) {
		stageStatus = StageFailed
		evKind = EventStageFailed
		msg = cause.Error()
	}

	st.status = stageStatus
	st.err = msg
	st.finishedAt = now

	events := []Event{{
		Kind:        evKind,
		Run:         rs.run,
		RunStatus:   rs.status,
		NodeID:      st.node.ID,
		NodeKind:    st.node.Kind,
		StageStatus: stageStatus,
		Message:     msg,
		At:          now,
	}}

	needFinalize := false
	if rs.inFlight == 0 && !rs.cleanupStarted {
		rs.cleanupStarted = true
		needFinalize = true
	}

	return events, needFinalize
}

func recordStageSuccessLocked(
	rs *runState,
	st *stageState,
	output stage.PortValue,
	now time.Time,
) []Event {
	cloned := clonePortValue(output)
	st.output = &cloned
	st.status = StageSucceeded
	st.finishedAt = now

	if st.node.Kind == blueprint.KindSandbox && cloned.Sandbox != nil {
		rs.sandboxes = append(rs.sandboxes, &provisionedSandbox{
			nodeID: st.node.ID,
			ref:    cloneSandboxRef(*cloned.Sandbox),
		})
	}

	return []Event{{
		Kind:        EventStageSucceeded,
		Run:         rs.run,
		RunStatus:   RunRunning,
		NodeID:      st.node.ID,
		NodeKind:    st.node.Kind,
		StageStatus: StageSucceeded,
		At:          now,
	}}
}

func recordStageWaitingLocked(
	rs *runState,
	st *stageState,
	cause error,
	now time.Time,
) []Event {
	reason := waitingReason(cause)
	st.status = StageWaiting
	st.waitingReason = reason

	readyID, _ := nextReadyStageLocked(rs)
	if rs.inFlight == 0 && readyID == "" {
		rs.status = RunWaiting
	}

	return []Event{{
		Kind:        EventStageWaiting,
		Run:         rs.run,
		RunStatus:   rs.status,
		NodeID:      st.node.ID,
		NodeKind:    st.node.Kind,
		StageStatus: StageWaiting,
		Message:     reason,
		At:          now,
	}}
}

func haltOnStageErrorLocked(
	rs *runState,
	st *stageState,
	cause error,
	forceFailed bool,
	now time.Time,
) ([]Event, bool) {
	msg := cause.Error()
	runStatus := RunFailed
	stageStatus := StageFailed
	evKind := EventStageFailed
	if !forceFailed && errors.Is(cause, context.Canceled) {
		runStatus = RunCancelled
		stageStatus = StageCancelled
		evKind = EventStageCancelled
	}

	st.status = stageStatus
	st.waitingReason = ""
	st.err = msg
	st.finishedAt = now

	rs.status = runStatus
	rs.affectedStage = st.node.ID
	rs.err = msg
	rs.cancelActiveLocked()

	events := []Event{{
		Kind:        evKind,
		Run:         rs.run,
		RunStatus:   runStatus,
		NodeID:      st.node.ID,
		NodeKind:    st.node.Kind,
		StageStatus: stageStatus,
		Message:     msg,
		At:          now,
	}}
	events = append(events, haltRemainingStagesLocked(rs, msg, now)...)

	needFinalize := false
	if rs.inFlight == 0 && !rs.cleanupStarted {
		rs.cleanupStarted = true
		needFinalize = true
	}

	return events, needFinalize
}
