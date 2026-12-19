package runner

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type provisionedSandbox struct {
	nodeID   string
	ref      stage.SandboxRef
	released bool
}

type stageState struct {
	node          blueprint.Node
	status        StageStatus
	startedAt     time.Time
	finishedAt    time.Time
	waitingReason string
	err           string
	output        *stage.PortValue
	released      bool
	releaseErr    string
}

type runState struct {
	id    string
	run   stage.Run
	plan  *flowPlan
	event stage.TriggerContext
	done  chan struct{}

	mu             sync.Mutex
	status         RunStatus
	affectedStage  string
	err            string
	stages         map[string]*stageState
	sandboxes      []*provisionedSandbox
	cleanupErrors  []string
	inFlight       int
	cancelled      bool
	nextCancelID   int
	activeCancels  map[int]context.CancelFunc
	cleanupStarted bool
	doneClosed     bool
	finishedAt     time.Time
}

func newRunState(run stage.Run, plan *flowPlan, event stage.TriggerContext) *runState {
	stages := make(map[string]*stageState, len(plan.order))
	for _, id := range plan.order {
		stages[id] = &stageState{
			node:   plan.nodes[id],
			status: StagePending,
		}
	}

	return &runState{
		id:            run.ID,
		run:           run,
		plan:          plan,
		event:         event,
		done:          make(chan struct{}),
		status:        RunRunning,
		stages:        stages,
		activeCancels: make(map[int]context.CancelFunc),
	}
}

func (rs *runState) isSettled() bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	return rs.status.Terminal() && rs.doneClosed
}

func (rs *runState) registerCancel(cancel context.CancelFunc) (id int, alreadyCancelled bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if rs.cancelled || rs.status.Terminal() {
		return 0, true
	}

	rs.nextCancelID++
	id = rs.nextCancelID
	rs.activeCancels[id] = cancel
	return id, false
}

func (rs *runState) unregisterCancel(id int) {
	if id == 0 {
		return
	}

	rs.mu.Lock()
	defer rs.mu.Unlock()

	delete(rs.activeCancels, id)
}

func (rs *runState) cancelActiveLocked() {
	rs.cancelled = true
	for id, cancel := range rs.activeCancels {
		cancel()
		delete(rs.activeCancels, id)
	}
}

func (rs *runState) snapshot() RunSnapshot {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	stageSnaps := make([]StageSnapshot, len(rs.plan.order))
	for i, id := range rs.plan.order {
		st := rs.stages[id]
		stageSnaps[i] = StageSnapshot{
			NodeID:        st.node.ID,
			Name:          st.node.Name,
			Kind:          st.node.Kind,
			Status:        st.status,
			StartedAt:     st.startedAt,
			FinishedAt:    st.finishedAt,
			WaitingReason: st.waitingReason,
			Error:         st.err,
			Output:        clonePortValuePtr(st.output),
			Released:      st.released,
			ReleaseError:  st.releaseErr,
		}
	}

	return RunSnapshot{
		Run:           rs.run,
		Status:        rs.status,
		EventID:       rs.event.EventID,
		TriggerNodeID: rs.plan.triggerID,
		AffectedStage: rs.affectedStage,
		Error:         rs.err,
		Stages:        stageSnaps,
		CleanupErrors: slices.Clone(rs.cleanupErrors),
		FinishedAt:    rs.finishedAt,
	}
}

func (r *Runner) finalize(ctx context.Context, rs *runState) {
	releaseCtx := context.WithoutCancel(ctx)

	rs.mu.Lock()
	toRelease := make([]*provisionedSandbox, 0, len(rs.sandboxes))
	for i := len(rs.sandboxes) - 1; i >= 0; i-- {
		if !rs.sandboxes[i].released {
			toRelease = append(toRelease, rs.sandboxes[i])
		}
	}
	rs.mu.Unlock()

	for _, sbx := range toRelease {
		r.releaseSandbox(releaseCtx, rs, sbx)
	}

	rs.mu.Lock()
	now := r.now()
	rs.finishedAt = now
	rs.cancelActiveLocked()
	rs.doneClosed = true
	close(rs.done)
	finishEvent := Event{
		Kind:      EventRunFinished,
		Run:       rs.run,
		RunStatus: rs.status,
		NodeID:    rs.affectedStage,
		Message:   rs.err,
		At:        now,
	}
	rs.mu.Unlock()

	r.recordCompleted(rs.id)
	r.emit(finishEvent)
}

func (r *Runner) releaseSandbox(ctx context.Context, rs *runState, sbx *provisionedSandbox) {
	if r.handlers.Sandbox == nil {
		return
	}

	relErr := r.handlers.Sandbox.Release(ctx, rs.run, cloneSandboxRef(sbx.ref))
	now := r.now()

	rs.mu.Lock()
	sbx.released = true
	st := rs.stages[sbx.nodeID]
	st.released = true
	msg := ""
	if relErr != nil {
		msg = relErr.Error()
		st.releaseErr = msg
		rs.cleanupErrors = append(rs.cleanupErrors, fmt.Sprintf("%s: %s", sbx.nodeID, msg))
	}
	ev := Event{
		Kind:        EventSandboxReleased,
		Run:         rs.run,
		RunStatus:   rs.status,
		NodeID:      sbx.nodeID,
		NodeKind:    blueprint.KindSandbox,
		StageStatus: st.status,
		Message:     msg,
		At:          now,
	}
	rs.mu.Unlock()

	r.emit(ev)
}
