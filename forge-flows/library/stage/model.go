// Package stage defines the minimum public contracts shared between a
// forge-flows runner and independent stage implementations.
//
// Callers use these types to pass run identity, trigger context, inherited
// evidence, sandbox references, completed fix results and pull request
// references without importing a concrete runner or forge-tool provider.
package stage

import (
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

// ErrInvalid reports a malformed or incomplete stage contract value.
var ErrInvalid = errors.New("stage: invalid contract value")

// Run identifies one execution of a blueprint.
// Live run identity is supplied at runtime and never stored in blueprint files.
type Run struct {
	// ID uniquely identifies this execution.
	ID string `json:"id"`
	// BlueprintID is the ID of the blueprint being executed.
	BlueprintID string `json:"blueprint_id"`
	// BlueprintVersion is the blueprint schema version, such as blueprint.Version.
	BlueprintVersion string `json:"blueprint_version,omitempty"`
	// Attempt is the 1-based execution attempt number. Zero means unspecified.
	Attempt int `json:"attempt,omitempty"`
	// StartedAt is when the run began, if known.
	StartedAt time.Time `json:"started_at,omitzero"`
}

// EvidenceKind classifies one piece of evidence passed between stages.
type EvidenceKind string

// Known evidence kinds aligned with forge-evidence and workflow stage outputs.
const (
	// EvidenceLog is command, job or pipeline log output.
	EvidenceLog EvidenceKind = "log"
	// EvidenceTestResult is test execution output such as a JUnit report.
	EvidenceTestResult EvidenceKind = "test-result"
	// EvidenceScreenshot is a captured image.
	EvidenceScreenshot EvidenceKind = "screenshot"
	// EvidenceDocument is a written analysis or report.
	EvidenceDocument EvidenceKind = "document"
	// EvidenceWorkspace is a workspace artifact such as a compiled binary or patch.
	EvidenceWorkspace EvidenceKind = "workspace"
)

// Evidence is one read-only artifact or observation produced by a trigger or
// upstream stage and inherited by downstream stages.
type Evidence struct {
	// ID optionally identifies this evidence item (such as a forge-evidence entry or job ID).
	ID string `json:"id,omitempty"`
	// Kind classifies the evidence.
	Kind EvidenceKind `json:"kind"`
	// Title is a concise human-readable description of the evidence.
	Title string `json:"title"`
	// SourceNode is the blueprint node ID that produced this evidence, if any.
	SourceNode string `json:"source_node,omitempty"`
	// SourcePort is the output port name that emitted this evidence, if any.
	SourcePort string `json:"source_port,omitempty"`
	// Commit is the commit SHA the evidence relates to, if known.
	Commit string `json:"commit,omitempty"`
	// Path is a repository or workspace path associated with the evidence, if any.
	Path string `json:"path,omitempty"`
	// Summary holds a bounded inline excerpt (such as a failure log tail).
	Summary string `json:"summary,omitempty"`
	// URI locates the full artifact or forge page without embedding credentials.
	URI string `json:"uri,omitempty"`
	// Truncated reports whether inline Summary text was truncated.
	Truncated bool `json:"truncated,omitempty"`
}

// TriggerContext is the normalized event and read-only forge context emitted
// by a trigger stage and inherited by downstream stages.
type TriggerContext struct {
	// EventID is the forge-reactor event ID.
	EventID string `json:"event_id"`
	// EventType is the dotted event type (for example "forge.pipeline.completed").
	EventType string `json:"event_type"`
	// Origin records how the event entered forge-reactor (webhook, poll, published).
	Origin string `json:"origin,omitempty"`
	// Connection is the logical forge-connector connection ID, never a secret.
	Connection string `json:"connection,omitempty"`
	// Repository is the owner/name path of the repository.
	Repository string `json:"repository"`
	// Branch is the branch name associated with the event, if any.
	Branch string `json:"branch,omitempty"`
	// DefaultBranch reports whether Branch is the repository's default branch.
	DefaultBranch bool `json:"default_branch,omitempty"`
	// Commit is the commit SHA associated with the event, if known.
	Commit string `json:"commit,omitempty"`
	// Subject identifies what changed in the repository (such as refs/heads/main).
	Subject string `json:"subject,omitempty"`
	// OccurredAt is when the forge reported the event, if known.
	OccurredAt time.Time `json:"occurred_at,omitzero"`
	// Pipeline carries pipeline status and job summaries for pipeline triggers.
	Pipeline *PipelineContext `json:"pipeline,omitempty"`
	// Evidence carries read-only evidence gathered at trigger time (such as failed job logs).
	Evidence []Evidence `json:"evidence,omitempty"`
}

// PipelineContext summarizes a triggering pipeline run and its jobs,
// aligned with forge-actions.
type PipelineContext struct {
	// ID is the native pipeline run ID.
	ID string `json:"id"`
	// Name is the workflow or pipeline display name.
	Name string `json:"name,omitempty"`
	// Phase is the lifecycle phase (such as "finished").
	Phase string `json:"phase,omitempty"`
	// Result is the pipeline outcome (such as "failure").
	Result string `json:"result,omitempty"`
	// WebURL opens the pipeline run on the forge.
	WebURL string `json:"web_url,omitempty"`
	// Jobs lists the pipeline's jobs and their outcomes.
	Jobs []JobSummary `json:"jobs,omitempty"`
}

// JobSummary describes one job within a triggering pipeline run.
type JobSummary struct {
	// ID is the native job ID.
	ID string `json:"id"`
	// Name is the job display name.
	Name string `json:"name"`
	// Stage is the native stage grouping, when available.
	Stage string `json:"stage,omitempty"`
	// Phase is the lifecycle phase.
	Phase string `json:"phase,omitempty"`
	// Result is the job outcome (such as "success" or "failure").
	Result string `json:"result,omitempty"`
	// WebURL opens the job on the forge.
	WebURL string `json:"web_url,omitempty"`
}

// SandboxRef identifies a provisioned sandbox handed from a sandbox stage to
// downstream stages. It carries no provider tokens or bearer access URLs.
type SandboxRef struct {
	// ID is the forge-environments resource ID.
	ID string `json:"id"`
	// Vendor names the forge-environments provider that owns the sandbox.
	Vendor string `json:"vendor,omitempty"`
	// Segment is the lifecycle segment ("on_demand" or "stable").
	Segment string `json:"segment,omitempty"`
	// WorkDir is the repository checkout path inside the sandbox.
	WorkDir string `json:"work_dir,omitempty"`
	// Repository is the owner/name repository checked out in the sandbox.
	Repository string `json:"repository,omitempty"`
	// BaseBranch is the branch checked out before edits.
	BaseBranch string `json:"base_branch,omitempty"`
	// BaseCommit is the commit SHA checked out before edits.
	BaseCommit string `json:"base_commit,omitempty"`
	// ExpiresAt is the sandbox expiration deadline for on-demand resources, if set.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Labels holds non-secret metadata labels.
	Labels map[string]string `json:"labels,omitempty"`
}

// FixResult describes the completed fix produced by a prompt stage after the
// root agent and any awaited sub-agents finish.
type FixResult struct {
	// AgentID is the forge-agents root agent ID, if known.
	AgentID string `json:"agent_id,omitempty"`
	// SessionID is the underlying agent CLI session ID, if known.
	SessionID string `json:"session_id,omitempty"`
	// SandboxID is the ID of the sandbox in which the fix was produced.
	SandboxID string `json:"sandbox_id"`
	// Summary explains the root cause and the fix applied.
	Summary string `json:"summary"`
	// Branch is the head branch containing the fix commits.
	Branch string `json:"branch"`
	// BaseCommit is the base commit the fix started from, if known.
	BaseCommit string `json:"base_commit,omitempty"`
	// HeadCommit is the commit SHA containing the completed fix.
	HeadCommit string `json:"head_commit"`
	// ChangedFiles lists repository-relative file paths modified by the fix.
	ChangedFiles []string `json:"changed_files,omitempty"`
	// SubagentCount records how many sub-agents ran during this stage.
	SubagentCount int `json:"subagent_count,omitempty"`
	// Evidence holds verification evidence produced during the fix (such as test results).
	Evidence []Evidence `json:"evidence,omitempty"`
}

// ProposalRef identifies a pull request or merge request created by a
// create_pr stage, aligned with forge-changes.
type ProposalRef struct {
	// Connection is the forge-connector connection ID (source in forge-changes).
	Connection string `json:"connection,omitempty"`
	// Repository is the target owner/name repository path.
	Repository string `json:"repository"`
	// Number is the repository-scoped pull request number (or GitLab iid).
	Number int64 `json:"number"`
	// Title is the created pull request title.
	Title string `json:"title,omitempty"`
	// SourceBranch is the proposed head branch.
	SourceBranch string `json:"source_branch,omitempty"`
	// TargetBranch is the destination branch.
	TargetBranch string `json:"target_branch,omitempty"`
	// HeadCommit is the proposed head commit SHA, if known.
	HeadCommit string `json:"head_commit,omitempty"`
	// Draft reports whether the pull request was created as a draft.
	Draft bool `json:"draft,omitempty"`
	// State is the proposal state (for example "open").
	State string `json:"state,omitempty"`
	// WebURL opens the pull request on the forge.
	WebURL string `json:"web_url,omitempty"`
}

// PortValue carries one typed payload across a named blueprint port.
// Exactly one payload field matching Kind must be set.
type PortValue struct {
	// Kind identifies the payload type carried by this port value.
	Kind blueprint.PortKind `json:"kind"`
	// Trigger holds a blueprint.PortKindTrigger payload.
	Trigger *TriggerContext `json:"trigger,omitempty"`
	// Sandbox holds a blueprint.PortKindSandbox payload.
	Sandbox *SandboxRef `json:"sandbox,omitempty"`
	// Fix holds a blueprint.PortKindFix payload.
	Fix *FixResult `json:"fix,omitempty"`
	// Proposal holds a blueprint.PortKindProposal payload.
	Proposal *ProposalRef `json:"proposal,omitempty"`
	// Evidence holds a blueprint.PortKindLog or blueprint.PortKindEvidence payload.
	Evidence *Evidence `json:"evidence,omitempty"`
}
