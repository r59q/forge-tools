package prompt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// Execution tracks one running prompt stage execution and its forge-agents tree.
// It is safe for concurrent Poll, Wait and Cancel calls and guarantees that
// workspace fix verification runs at most once even under duplicate notifications.
type Execution struct {
	stage            *Stage
	req              stage.PromptRequest
	binding          Binding
	rootID           string
	baseCommit       string
	waitForSubagents bool
	deadline         time.Time

	evalMu                 sync.Mutex
	settled                bool
	finalStatus            Status
	sawWaitingChildrenTurn int
}

// AgentID returns the forge-agents root agent ID for this execution.
func (e *Execution) AgentID() string {
	return e.rootID
}

// Sandbox returns the sandbox handle this execution is bound to.
func (e *Execution) Sandbox() stage.SandboxRef {
	return e.req.Sandbox
}

// Cancel stops the root agent and all of its descendants and settles the
// execution as StateCancelled. Repeated calls are idempotent.
func (e *Execution) Cancel(ctx context.Context) error {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()

	if e.settled {
		return nil
	}

	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	err := fmt.Errorf("%w: %w (cancelled by caller)", ErrCancelled, context.Canceled)
	e.settleLocked(Status{
		State:   StateCancelled,
		Reason:  "cancelled by caller",
		AgentID: e.rootID,
		Err:     err,
	})

	return nil
}

// Poll evaluates the current state of the whole agent tree without blocking.
// While the root or any awaited descendant is running, waiting for input,
// waiting for children or awaiting parent continuation, Poll returns
// StatePending. Once settled, subsequent Poll calls return the cached terminal
// Status with Duplicate=true without re-inspecting the workspace.
func (e *Execution) Poll(ctx context.Context) (Status, error) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()

	if e.settled {
		return cloneStatus(e.finalStatus, true), nil
	}

	if !e.deadline.IsZero() && !e.stage.now().Before(e.deadline) {
		return e.timeoutLocked(ctx, "stage timeout expired"), nil
	}
	if err := ctx.Err(); err != nil {
		return e.handleContextDoneLocked(ctx, err), nil
	}

	root, err := e.binding.Agents.Get(ctx, e.rootID)
	if err != nil {
		if errors.Is(err, agent.ErrNotFound) {
			cause := fmt.Errorf("%w: %w (root agent %q deleted)", ErrCancelled, context.Canceled, e.rootID)
			return e.settleLocked(Status{
				State:   StateCancelled,
				Reason:  "root agent deleted",
				AgentID: e.rootID,
				Err:     cause,
			}), nil
		}
		if ctx.Err() != nil {
			return e.handleContextDoneLocked(ctx, ctx.Err()), nil
		}
		return Status{}, fmt.Errorf("prompt: get root agent %q: %w", e.rootID, err)
	}

	tree, err := e.binding.Agents.List(ctx, agent.Filter{Root: e.rootID})
	if err != nil {
		if ctx.Err() != nil {
			return e.handleContextDoneLocked(ctx, ctx.Err()), nil
		}
		return Status{}, fmt.Errorf("prompt: list agent tree for %q: %w", e.rootID, err)
	}

	return e.evaluateLocked(ctx, root, tree)
}

// Wait watches the agent tree until it reaches a terminal outcome, returning
// the verified FixResult on success or a typed error (ErrAgentFailed,
// ErrTimeout, ErrCancelled or ErrFixInvalid) otherwise. Cancelling ctx stops
// the entire agent tree before returning.
func (e *Execution) Wait(ctx context.Context) (stage.FixResult, error) {
	watchCtx, cancelWatch := context.WithCancel(ctx)
	wake := make(chan struct{}, 1)
	watchDone := make(chan struct{})

	go func() {
		defer close(watchDone)
		_ = e.binding.Agents.Watch(watchCtx, e.rootID, 0, func(ev transcript.Event) error {
			if isLifecycleEvent(ev.Kind) {
				notifyWake(wake)
			}
			return nil
		})
		notifyWake(wake)
	}()

	defer func() {
		cancelWatch()
		<-watchDone
	}()

	for {
		st, err := e.Poll(ctx)
		if err != nil {
			return stage.FixResult{}, err
		}
		if st.State.Terminal() {
			if st.State == StateSucceeded && st.Fix != nil {
				return *st.Fix, nil
			}
			return stage.FixResult{}, st.Err
		}

		if err := e.waitStep(ctx, wake); err != nil {
			st, pollErr := e.Poll(ctx)
			if pollErr == nil && st.State.Terminal() {
				if st.State == StateSucceeded && st.Fix != nil {
					return *st.Fix, nil
				}
				return stage.FixResult{}, st.Err
			}
			return stage.FixResult{}, classifyContextErr(err, "waiting for agent tree")
		}
	}
}

func (e *Execution) waitStep(ctx context.Context, wake <-chan struct{}) error {
	delay := e.stage.pollInterval
	if !e.deadline.IsZero() {
		until := e.deadline.Sub(e.stage.now())
		if until <= 0 {
			return nil
		}
		if until < delay {
			delay = until
		}
	}

	stepCtx, cancelStep := context.WithCancel(ctx)
	defer cancelStep()

	var waitErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		waitErr = e.stage.wait(stepCtx, delay)
	}()

	select {
	case <-wake:
		cancelStep()
		<-done
		return nil
	case <-done:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return waitErr
	case <-ctx.Done():
		cancelStep()
		<-done
		return ctx.Err()
	}
}

func (e *Execution) settleRootFailedLocked(ctx context.Context, base Status, root agent.Agent) Status {
	detail := describeFailure(root, "agent tree failed")
	if root.ResultStatus == transcript.StatusTimeout || isTreeTimeoutMessage(root.Error) || isTreeTimeoutMessage(root.Result) {
		return e.settleTimedOutLocked(ctx, base, detail)
	}
	return e.settleFailedLocked(ctx, base, detail)
}

func (e *Execution) settleFailedLocked(ctx context.Context, base Status, reason string) Status {
	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	base.State = StateFailed
	base.Reason = reason
	base.Err = fmt.Errorf("%w: %s", ErrAgentFailed, reason)
	return e.settleLocked(base)
}

func (e *Execution) settleTimedOutLocked(ctx context.Context, base Status, reason string) Status {
	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	base.State = StateTimedOut
	base.Reason = reason
	base.Err = fmt.Errorf("%w: %s", ErrTimeout, reason)
	return e.settleLocked(base)
}

func (e *Execution) settleCancelledLocked(ctx context.Context, base Status, reason string) Status {
	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	base.State = StateCancelled
	base.Reason = reason
	base.Err = fmt.Errorf("%w: %w (%s)", ErrCancelled, context.Canceled, reason)
	return e.settleLocked(base)
}

func (e *Execution) timeoutLocked(ctx context.Context, reason string) Status {
	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	return e.settleLocked(Status{
		State:   StateTimedOut,
		Reason:  reason,
		AgentID: e.rootID,
		Err:     fmt.Errorf("%w: %w (%s)", ErrTimeout, context.DeadlineExceeded, reason),
	})
}

func (e *Execution) handleContextDoneLocked(ctx context.Context, err error) Status {
	e.stage.stopTree(ctx, e.binding.Agents, e.rootID)
	if errors.Is(err, context.DeadlineExceeded) {
		return e.settleLocked(Status{
			State:   StateTimedOut,
			Reason:  "context deadline exceeded",
			AgentID: e.rootID,
			Err:     classifyContextErr(err, "waiting for agent tree"),
		})
	}
	return e.settleLocked(Status{
		State:   StateCancelled,
		Reason:  "context cancelled",
		AgentID: e.rootID,
		Err:     classifyContextErr(err, "waiting for agent tree"),
	})
}

func (e *Execution) settleLocked(st Status) Status {
	e.settled = true
	e.finalStatus = cloneStatus(st, false)
	return cloneStatus(e.finalStatus, false)
}

func notifyWake(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

func cloneStatus(st Status, duplicate bool) Status {
	out := st
	out.Duplicate = duplicate
	if st.Fix != nil {
		cp := *st.Fix
		cp.ChangedFiles = slices.Clone(st.Fix.ChangedFiles)
		cp.Evidence = slices.Clone(st.Fix.Evidence)
		out.Fix = &cp
	}
	return out
}
