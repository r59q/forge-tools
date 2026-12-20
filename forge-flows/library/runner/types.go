// Package runner provides event-driven scheduling and execution for
// forge-flows blueprints against the stage contracts in package stage.
//
// Callers register reusable blueprints and supply stage handlers for trigger,
// sandbox, prompt and create_pr operations without coupling orchestration to
// forge integrations. Each matching event starts an isolated run, follows the
// graph in topological order, inherits upstream outputs and trigger evidence
// by default, holds successors while a stage is waiting for completion, and
// deduplicates repeated deliveries and completion signals within the runner's
// retained run lifetime.
package runner

import (
	"errors"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// DefaultMaxCompletedRuns is the default number of finished runs retained in
// memory for inspection and repeated-delivery deduplication. Active runs are
// never evicted.
const DefaultMaxCompletedRuns = 1000

var (
	// ErrInvalid reports a malformed runner input, configuration or filter pattern.
	ErrInvalid = errors.New("runner: invalid input")
	// ErrUnsupported reports a valid blueprint shape that this runner does not execute yet.
	ErrUnsupported = errors.New("runner: unsupported blueprint shape")
	// ErrMissingHandler reports that a blueprint requires a stage handler that was not supplied.
	ErrMissingHandler = errors.New("runner: missing stage handler")
	// ErrDuplicateBlueprint reports that a blueprint with the same ID is already registered.
	ErrDuplicateBlueprint = errors.New("runner: duplicate blueprint id")
	// ErrBlueprintNotFound reports that a blueprint ID is not registered on the runner.
	ErrBlueprintNotFound = errors.New("runner: blueprint not found")
	// ErrPending is returned by a stage handler to leave the stage waiting for an
	// external completion or failure signal while holding downstream successors.
	ErrPending = errors.New("runner: stage pending completion")
	// ErrRunNotFound reports that a run ID is unknown or no longer retained.
	ErrRunNotFound = errors.New("runner: run not found")
	// ErrStageNotFound reports that a stage node ID does not belong to the run.
	ErrStageNotFound = errors.New("runner: stage not found")
	// ErrStageNotWaiting reports a completion or failure signal for a stage that is not waiting.
	ErrStageNotWaiting = errors.New("runner: stage is not waiting for completion")
	// ErrRunActive reports an operation that requires a finished run.
	ErrRunActive = errors.New("runner: run is still active")
)

type pendingError struct {
	reason string
}

func (e pendingError) Error() string {
	if e.reason == "" {
		return ErrPending.Error()
	}

	return ErrPending.Error() + ": " + e.reason
}

func (e pendingError) Unwrap() error {
	return ErrPending
}

// Pending returns an error wrapping ErrPending with an optional reason shown
// on the waiting stage while it holds downstream successors.
func Pending(reason string) error {
	return pendingError{reason: strings.TrimSpace(reason)}
}

func waitingReason(err error) string {
	var pe pendingError
	if errors.As(err, &pe) {
		return pe.reason
	}

	msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrPending.Error()))
	return strings.TrimSpace(strings.TrimPrefix(msg, ":"))
}

// Handlers supplies stage implementations invoked by Runner while executing
// blueprints. Only handlers for node kinds present in registered blueprints
// are required.
type Handlers struct {
	// Trigger resolves and enriches matching trigger events.
	Trigger stage.TriggerStage
	// Sandbox provisions and releases isolated compute sandboxes.
	Sandbox stage.SandboxStage
	// Prompt executes prepared agent prompts inside a sandbox.
	Prompt stage.PromptStage
	// CreatePR opens pull requests for completed fixes.
	CreatePR stage.CreatePRStage
}

// Options configures optional Runner behavior. Zero values use defaults.
type Options struct {
	// Observer optionally receives run and stage lifecycle events as they happen.
	// It is always invoked without holding runner or run locks.
	Observer Observer
	// Clock supplies timestamps for runs and stages. Defaults to time.Now().UTC().
	Clock func() time.Time
	// IDGenerator generates run IDs for matching deliveries.
	// Defaults to sequential "run-1", "run-2", ... IDs per Runner instance.
	IDGenerator func(blueprintID, eventID string) string
	// MaxCompletedRuns bounds how many finished runs remain in memory for
	// inspection and repeated-delivery deduplication. Active runs are never
	// evicted. Zero uses DefaultMaxCompletedRuns; negative values retain all
	// completed runs until Forget or ClearCompleted is called.
	MaxCompletedRuns int
}

// RunStatus describes the overall lifecycle state of a flow run.
type RunStatus string

// Run lifecycle states.
const (
	// RunRunning means the run is actively executing one or more stages.
	RunRunning RunStatus = "running"
	// RunWaiting means at least one stage is waiting for an external completion
	// signal and holding its successors.
	RunWaiting RunStatus = "waiting"
	// RunSucceeded means every stage in the flow completed successfully.
	RunSucceeded RunStatus = "succeeded"
	// RunFailed means a stage failed and downstream stages were prevented.
	RunFailed RunStatus = "failed"
	// RunCancelled means the run was cancelled and downstream stages were prevented.
	RunCancelled RunStatus = "cancelled"
)

// Terminal reports whether s is a finished run state.
func (s RunStatus) Terminal() bool {
	return s == RunSucceeded || s == RunFailed || s == RunCancelled
}

// StageStatus describes the lifecycle state of one stage in a flow run.
type StageStatus string

// Stage lifecycle states.
const (
	// StagePending means the stage has not started because upstream stages are incomplete.
	StagePending StageStatus = "pending"
	// StageRunning means the stage handler is currently executing.
	StageRunning StageStatus = "running"
	// StageWaiting means the stage started and is awaiting an external completion signal.
	StageWaiting StageStatus = "waiting"
	// StageSucceeded means the stage completed and emitted its typed output.
	StageSucceeded StageStatus = "succeeded"
	// StageFailed means the stage failed and stopped downstream progress.
	StageFailed StageStatus = "failed"
	// StageCancelled means the stage was cancelled while running or waiting.
	StageCancelled StageStatus = "cancelled"
	// StageSkipped means the stage did not run because the run failed or was cancelled.
	StageSkipped StageStatus = "skipped"
)

// Terminal reports whether s is a finished stage state.
func (s StageStatus) Terminal() bool {
	return s == StageSucceeded || s == StageFailed || s == StageCancelled || s == StageSkipped
}

// EventKind classifies lifecycle events emitted to an Observer.
type EventKind string

// Lifecycle event kinds.
const (
	// EventRunStarted fires when a matching event starts a new run.
	EventRunStarted EventKind = "run.started"
	// EventRunFinished fires when a run reaches a terminal settled state.
	EventRunFinished EventKind = "run.finished"
	// EventStageStarted fires just before invoking a stage handler.
	EventStageStarted EventKind = "stage.started"
	// EventStageWaiting fires when a stage returns ErrPending and holds successors.
	EventStageWaiting EventKind = "stage.waiting"
	// EventStageSucceeded fires when a stage completes and emits a valid output.
	EventStageSucceeded EventKind = "stage.succeeded"
	// EventStageFailed fires when a stage fails.
	EventStageFailed EventKind = "stage.failed"
	// EventStageCancelled fires when a stage is cancelled.
	EventStageCancelled EventKind = "stage.cancelled"
	// EventStageSkipped fires when a downstream stage is skipped after failure or cancellation.
	EventStageSkipped EventKind = "stage.skipped"
	// EventSandboxReleased fires after SandboxStage.Release is called for a provisioned sandbox.
	EventSandboxReleased EventKind = "sandbox.released"
)

// Event describes one lifecycle transition observed during a flow run.
type Event struct {
	// Kind identifies the lifecycle transition.
	Kind EventKind `json:"kind"`
	// Run identifies the flow run.
	Run stage.Run `json:"run"`
	// RunStatus is the run status when the event occurred.
	RunStatus RunStatus `json:"run_status"`
	// NodeID identifies the stage for stage and sandbox events.
	NodeID string `json:"node_id,omitempty"`
	// NodeKind is the blueprint stage kind for stage and sandbox events.
	NodeKind blueprint.NodeKind `json:"node_kind,omitempty"`
	// StageStatus is the stage status for stage events.
	StageStatus StageStatus `json:"stage_status,omitempty"`
	// Message carries an optional waiting reason, failure error or release error.
	Message string `json:"message,omitempty"`
	// At is the timestamp when the transition occurred.
	At time.Time `json:"at,omitzero"`
}

// Observer receives run and stage lifecycle events as they happen.
type Observer interface {
	Observe(event Event)
}

// ObserverFunc adapts a function to the Observer interface.
type ObserverFunc func(event Event)

// Observe calls f(event).
func (f ObserverFunc) Observe(event Event) {
	if f != nil {
		f(event)
	}
}

// StageSnapshot is an immutable point-in-time view of one stage in a run.
type StageSnapshot struct {
	// NodeID is the blueprint node ID.
	NodeID string `json:"node_id"`
	// Name is the optional display name from the blueprint node.
	Name string `json:"name,omitempty"`
	// Kind is the blueprint stage kind.
	Kind blueprint.NodeKind `json:"kind"`
	// Status is the current lifecycle state of the stage.
	Status StageStatus `json:"status"`
	// StartedAt is when the stage began executing, if started.
	StartedAt time.Time `json:"started_at,omitzero"`
	// FinishedAt is when the stage reached a terminal state, if finished.
	FinishedAt time.Time `json:"finished_at,omitzero"`
	// WaitingReason records the optional reason while Status is StageWaiting.
	WaitingReason string `json:"waiting_reason,omitempty"`
	// Error records the failure or cancellation message, if any.
	Error string `json:"error,omitempty"`
	// Output holds the stage's typed output when Status is StageSucceeded.
	Output *stage.PortValue `json:"output,omitempty"`
	// Released reports whether a sandbox provisioned by this stage was released.
	Released bool `json:"released,omitempty"`
	// ReleaseError records any error returned by SandboxStage.Release.
	ReleaseError string `json:"release_error,omitempty"`
}

// RunSnapshot is an immutable point-in-time view of one flow execution.
type RunSnapshot struct {
	// Run carries the shared stage.Run identity.
	Run stage.Run `json:"run"`
	// Status is the current lifecycle state of the run.
	Status RunStatus `json:"status"`
	// EventID is the triggering event ID used for delivery deduplication.
	EventID string `json:"event_id"`
	// TriggerNodeID is the blueprint trigger node ID that started this run.
	TriggerNodeID string `json:"trigger_node_id"`
	// AffectedStage identifies the failed or cancelled stage when Status is
	// RunFailed or RunCancelled.
	AffectedStage string `json:"affected_stage,omitempty"`
	// Error records the failure or cancellation reason, if any.
	Error string `json:"error,omitempty"`
	// Stages lists every stage in deterministic topological order.
	Stages []StageSnapshot `json:"stages"`
	// CleanupErrors lists any errors returned while releasing sandboxes.
	CleanupErrors []string `json:"cleanup_errors,omitempty"`
	// FinishedAt is when the run reached a terminal settled state, if finished.
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// Stage returns the snapshot for nodeID, if present in the run.
func (r RunSnapshot) Stage(nodeID string) (StageSnapshot, bool) {
	for _, st := range r.Stages {
		if st.NodeID == nodeID {
			return st, true
		}
	}

	return StageSnapshot{}, false
}

// Trigger returns the resolved TriggerContext emitted by the trigger stage, if succeeded.
func (r RunSnapshot) Trigger() (*stage.TriggerContext, bool) {
	st, ok := r.Stage(r.TriggerNodeID)
	if !ok || st.Output == nil || st.Output.Trigger == nil {
		return nil, false
	}

	return cloneTriggerContextPtr(st.Output.Trigger), true
}

// Proposal returns the first ProposalRef emitted by a succeeded create_pr stage, if any.
func (r RunSnapshot) Proposal() (*stage.ProposalRef, bool) {
	for _, st := range r.Stages {
		if st.Kind == blueprint.KindCreatePR && st.Output != nil && st.Output.Proposal != nil {
			return cloneProposalRefPtr(st.Output.Proposal), true
		}
	}

	return nil, false
}

// DeliveryResult describes the outcome of delivering an event to one matching flow.
type DeliveryResult struct {
	// BlueprintID is the ID of the matched blueprint.
	BlueprintID string `json:"blueprint_id"`
	// RunID is the ID of the started or existing deduplicated run.
	RunID string `json:"run_id"`
	// Duplicate reports that (BlueprintID, EventID) was already delivered within
	// the retained run lifetime, so no new run was started.
	Duplicate bool `json:"duplicate,omitempty"`
	// Snapshot is the inspectable run state after handling this delivery.
	Snapshot RunSnapshot `json:"snapshot"`
}

// TransitionResult describes the outcome of a completion, failure or cancellation signal.
type TransitionResult struct {
	// Applied reports whether the signal transitioned stage or run state.
	Applied bool `json:"applied"`
	// Duplicate reports that the signal repeated an already-recorded state transition.
	Duplicate bool `json:"duplicate,omitempty"`
	// Snapshot is the inspectable run state after handling this signal.
	Snapshot RunSnapshot `json:"snapshot"`
}
