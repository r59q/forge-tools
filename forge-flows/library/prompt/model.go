// Package prompt implements stage.PromptStage for forge-flows using
// forge-agents to run a prepared prompt inside a supplied sandbox workspace
// and wait for the full agent tree (including input waits, child sessions and
// automatic parent continuation) before verifying and returning a FixResult.
//
// Agent execution, permissions, credentials and child delegation stay inside
// forge-agents. Pull request creation stays separate in create_pr.
package prompt

import (
	"context"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const (
	// DefaultTimeout bounds how long a prompt stage waits for the full agent
	// tree when blueprint.PromptConfig.TimeoutMinutes is zero.
	DefaultTimeout = 30 * time.Minute
	// DefaultPollInterval is the interval between fallback tree-state polls
	// while watching a running agent tree.
	DefaultPollInterval = 50 * time.Millisecond
	// DefaultStopTimeout bounds Stop calls made to halt an agent subtree on
	// cancellation, timeout or startup failure.
	DefaultStopTimeout = 15 * time.Second
	// DefaultMaxPromptBytes caps the rendered prompt sent to forge-agents,
	// leaving headroom below agent.DefaultMaxEventBytes (256 KiB).
	DefaultMaxPromptBytes = 192 << 10
	// DefaultBranchPrefix prefixes local fix branches created when an agent
	// edits or commits on detached HEAD or on the base branch.
	DefaultBranchPrefix = "forge-flows/fix/"
)

var (
	// ErrInvalid reports malformed options, stage requests, blueprint settings
	// or sandbox handles.
	ErrInvalid = errors.New("prompt: invalid argument")
	// ErrAgentFailed reports that the agent tree finished without a successful
	// whole-task outcome (for example, an idle agent with an error result, a
	// failed agent, a reached budget limit or uncontinued child work).
	ErrAgentFailed = errors.New("prompt: agent tree failed")
	// ErrTimeout reports that the stage timeout, turn timeout or agent tree
	// time budget expired before the agent tree completed.
	ErrTimeout = errors.New("prompt: agent tree timed out")
	// ErrCancelled reports that the stage or agent tree was cancelled or stopped.
	ErrCancelled = errors.New("prompt: agent tree cancelled")
	// ErrFixInvalid reports that the agent tree succeeded but did not leave a
	// valid fix tied to the supplied sandbox workspace and base revision.
	ErrFixInvalid = errors.New("prompt: invalid workspace fix")
)

// AgentManager is the narrow forge-agents contract used by the prompt stage.
// *agent.Manager satisfies this interface directly.
type AgentManager interface {
	Create(ctx context.Context, spec agent.Spec) (agent.Agent, error)
	Send(ctx context.Context, id, text string) (agent.Agent, error)
	Get(ctx context.Context, id string) (agent.Agent, error)
	List(ctx context.Context, f agent.Filter) ([]agent.Agent, error)
	Transcript(ctx context.Context, id string, after int64, limit int) ([]transcript.Event, error)
	Watch(ctx context.Context, id string, after int64, send func(transcript.Event) error) error
	Stop(ctx context.Context, id string) (agent.Agent, error)
}

var _ AgentManager = (*agent.Manager)(nil)

// WorkloadBroker is the narrow forge-environments contract used by
// WorkloadGitInspector to inspect and capture fixes inside remote sandboxes.
// *environments.Broker satisfies this interface directly.
type WorkloadBroker interface {
	RunWorkload(ctx context.Context, id string, in environments.WorkloadInput) (environments.WorkloadResult, error)
}

var _ WorkloadBroker = (*environments.Broker)(nil)

// FixInspection describes the verified fix produced inside a sandbox workspace.
type FixInspection struct {
	// Branch is the local branch containing the fix commits.
	Branch string
	// BaseCommit is the verified base commit SHA the fix starts from.
	BaseCommit string
	// HeadCommit is the verified head commit SHA containing the fix.
	HeadCommit string
	// ChangedFiles lists repository-relative paths changed from BaseCommit to HeadCommit.
	ChangedFiles []string
	// Evidence holds optional workspace verification evidence (such as a diff summary).
	Evidence []stage.Evidence
}

// FixInspector inspects the sandbox workspace after the agent tree succeeds
// and produces a verified FixInspection tied to the request's sandbox and base
// revision.
type FixInspector interface {
	Inspect(ctx context.Context, req stage.PromptRequest, root agent.Agent) (FixInspection, error)
}

// FixInspectorFunc adapts a function to the FixInspector interface.
type FixInspectorFunc func(ctx context.Context, req stage.PromptRequest, root agent.Agent) (FixInspection, error)

// Inspect invokes f.
func (f FixInspectorFunc) Inspect(ctx context.Context, req stage.PromptRequest, root agent.Agent) (FixInspection, error) {
	return f(ctx, req, root)
}

// Binding connects a stage.PromptRequest's sandbox handle to the forge-agents
// manager, root workspace specification and fix inspector for that sandbox.
type Binding struct {
	// Agents manages the root agent and its delegated tree inside the sandbox. Required.
	Agents AgentManager
	// Workspace overrides the root agent's workspace.Spec. When zero, Stage
	// binds workspace.Spec{Kind: workspace.KindPath, Path: req.Sandbox.WorkDir}.
	Workspace workspace.Spec
	// Inspector verifies the workspace fix after the agent tree succeeds.
	// When nil, Stage falls back to Options.Inspector or LocalGitInspector.
	Inspector FixInspector
}

// SandboxBinder resolves the forge-agents runtime bound to a provisioned sandbox.
type SandboxBinder interface {
	Bind(ctx context.Context, req stage.PromptRequest) (Binding, error)
}

// BinderFunc adapts a function to the SandboxBinder interface.
type BinderFunc func(ctx context.Context, req stage.PromptRequest) (Binding, error)

// Bind invokes f.
func (f BinderFunc) Bind(ctx context.Context, req stage.PromptRequest) (Binding, error) {
	return f(ctx, req)
}

// ExecutionState describes the lifecycle state of one prompt stage execution.
type ExecutionState string

// Prompt stage execution states.
const (
	// StatePending means the agent tree is still active (running, waiting for
	// input, running sub-agents or waiting for parent continuation).
	StatePending ExecutionState = "pending"
	// StateSucceeded means the whole agent tree finished successfully and the
	// workspace fix passed verification.
	StateSucceeded ExecutionState = "succeeded"
	// StateFailed means the agent tree failed or produced an invalid fix.
	StateFailed ExecutionState = "failed"
	// StateTimedOut means a stage, turn or tree timeout expired.
	StateTimedOut ExecutionState = "timed_out"
	// StateCancelled means the stage or agent tree was cancelled or stopped.
	StateCancelled ExecutionState = "cancelled"
)

// Terminal reports whether s is a final execution state.
func (s ExecutionState) Terminal() bool {
	return s == StateSucceeded || s == StateFailed || s == StateTimedOut || s == StateCancelled
}

// Status reports a point-in-time evaluation of a prompt execution.
type Status struct {
	// State is the current lifecycle state of the execution.
	State ExecutionState
	// Reason describes why the execution is pending or how it settled.
	Reason string
	// AgentID is the forge-agents root agent ID.
	AgentID string
	// SessionID is the underlying agent CLI session ID, when known.
	SessionID string
	// TreeSize is the total number of agents observed in the root's tree.
	TreeSize int
	// SubagentCount is the number of descendant agents in the root's tree.
	SubagentCount int
	// Fix holds the verified fix result when State is StateSucceeded.
	Fix *stage.FixResult
	// Err holds the typed failure, timeout or cancellation error for
	// non-successful terminal states.
	Err error
	// Duplicate reports that the execution had already settled before this
	// evaluation, so the returned terminal outcome is a cached repeat.
	Duplicate bool
}

// Options configures a prompt Stage. Zero values use safe defaults.
type Options struct {
	// Agents supplies a single forge-agents manager used when Binder is nil.
	// Either Agents or Binder is required.
	Agents AgentManager
	// Binder resolves a sandbox-scoped AgentManager, Workspace and FixInspector
	// per request. Required when sandboxes run separate forge-agents instances.
	Binder SandboxBinder
	// Inspector verifies the completed fix in the sandbox workspace when
	// Binding.Inspector is nil. Defaults to NewLocalGitInspector().
	Inspector FixInspector
	// DefaultClient selects the forge-agents client when PromptConfig.Client is empty.
	DefaultClient string
	// DefaultModel selects the model when PromptConfig.Model is empty.
	DefaultModel string
	// DefaultEffort selects the reasoning effort when PromptConfig.Effort is empty.
	DefaultEffort string
	// DefaultPolicyMode selects the forge-agents permission mode when
	// PromptConfig.PolicyMode is empty. Empty uses adapter.ModeReadOnly.
	DefaultPolicyMode string
	// PolicyAsk sets adapter.Policy.Ask on created root agents.
	// Defaults to false so clients that decide permissions up front work headlessly.
	PolicyAsk bool
	// AllowedModels optionally configures the descendant client/model allowlist
	// passed to forge-agents. Empty lets forge-agents default to the root's own pair.
	AllowedModels []agent.Model
	// CredentialSource selects the forge-agents credential source for root agents.
	CredentialSource credential.Source
	// TurnTimeout optionally caps each individual forge-agents turn.
	// Zero inherits the manager's configured Bounds.TurnTimeout.
	TurnTimeout time.Duration
	// DefaultTimeout bounds overall execution time when PromptConfig.TimeoutMinutes
	// is zero. Zero uses DefaultTimeout; negative values disable the stage timeout.
	DefaultTimeout time.Duration
	// PollInterval sets the fallback tree polling interval while waiting.
	// Zero uses DefaultPollInterval.
	PollInterval time.Duration
	// StopTimeout bounds Stop calls when halting an agent subtree.
	// Zero uses DefaultStopTimeout.
	StopTimeout time.Duration
	// MaxPromptBytes caps the rendered prompt size. Zero uses DefaultMaxPromptBytes.
	MaxPromptBytes int
	// BranchPrefix prefixes local fix branches created by built-in Git inspectors.
	// Zero uses DefaultBranchPrefix.
	BranchPrefix string
	// Now returns the current UTC time for deterministic tests.
	Now func() time.Time
	// Wait pauses between polls for deterministic tests.
	Wait func(ctx context.Context, d time.Duration) error
}
