// Package blueprint defines reusable, credential-free workflow graphs for
// forge-flows, along with YAML/JSON serialization, validation and graph
// inspection.
//
// A blueprint connects typed node ports into an acyclic graph describing how
// a filtered forge event leads to a sandbox, an agent prompt and a pull
// request. Live run state, tokens and secrets stay out of blueprint files.
package blueprint

// Version is the blueprint format version this package reads and writes.
const Version = "v1"

// Capability identifies a capability owned by an existing forge-tool.
// Blueprints reference capabilities by name so dependencies stay one-way.
type Capability string

// Capabilities owned by existing forge-tools.
const (
	// CapabilityEvents is event delivery and filtering owned by forge-reactor.
	CapabilityEvents Capability = "forge-reactor.events"
	// CapabilityPipelineLogs is pipeline job and log reads owned by forge-actions.
	CapabilityPipelineLogs Capability = "forge-actions.pipeline-logs"
	// CapabilitySandbox is compute sandbox provisioning owned by forge-environments.
	CapabilitySandbox Capability = "forge-environments.sandbox"
	// CapabilityAgentPrompt is headless agent execution owned by forge-agents.
	CapabilityAgentPrompt Capability = "forge-agents.prompt"
	// CapabilityPullRequest is proposal creation owned by forge-changes.
	CapabilityPullRequest Capability = "forge-changes.pull-request"
	// CapabilityEvidence is structured evidence storage owned by forge-evidence.
	CapabilityEvidence Capability = "forge-evidence.entries"
)

// NodeKind identifies the stage type of a node in a blueprint.
type NodeKind string

// Supported node kinds.
const (
	// KindTrigger starts a flow when a matching forge event arrives.
	KindTrigger NodeKind = "trigger"
	// KindSandbox provisions an isolated compute sandbox for a flow run.
	KindSandbox NodeKind = "sandbox"
	// KindPrompt runs a prepared agent prompt inside a sandbox.
	KindPrompt NodeKind = "prompt"
	// KindCreatePR proposes the completed fix as a pull request.
	KindCreatePR NodeKind = "create_pr"
	// KindCustom represents an extensible stage (such as a future script or
	// join node) with explicitly declared typed ports.
	KindCustom NodeKind = "custom"
)

// PortKind classifies the typed value carried across a node port.
type PortKind string

// Supported port kinds.
const (
	// PortKindTrigger carries normalized trigger context and collected event evidence.
	PortKindTrigger PortKind = "trigger"
	// PortKindSandbox carries a reference to a provisioned sandbox.
	PortKindSandbox PortKind = "sandbox"
	// PortKindFix carries a completed fix result from a prompt stage.
	PortKindFix PortKind = "fix"
	// PortKindProposal carries a created pull request reference.
	PortKindProposal PortKind = "proposal"
	// PortKindLog carries a log stream or snapshot (for example, from a script stage).
	PortKindLog PortKind = "log"
	// PortKindEvidence carries workspace or verification evidence (such as a binary or report).
	PortKindEvidence PortKind = "evidence"
)

// Canonical port names used by built-in stage kinds.
const (
	PortTrigger  = "trigger"
	PortContext  = "context"
	PortSandbox  = "sandbox"
	PortFix      = "fix"
	PortProposal = "proposal"
)

// Blueprint is a reusable, credential-free flow definition.
// It contains no live run identity, status, tokens or secrets.
type Blueprint struct {
	// Version is the schema version, always Version.
	Version string `yaml:"version" json:"version"`
	// ID uniquely identifies this reusable blueprint.
	ID string `yaml:"id" json:"id"`
	// Name is the human-readable title.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	// Description explains the blueprint's purpose.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Nodes are the stages in the workflow graph.
	Nodes []Node `yaml:"nodes" json:"nodes"`
	// Connections wire node output ports to downstream input ports.
	Connections []Connection `yaml:"connections,omitempty" json:"connections,omitempty"`
}

// Position stores optional 2D editor canvas coordinates for a node.
type Position struct {
	// X is the horizontal coordinate in pixels. Must not be negative.
	X int `yaml:"x" json:"x"`
	// Y is the vertical coordinate in pixels. Must not be negative.
	Y int `yaml:"y" json:"y"`
}

// Node is one stage in a blueprint graph.
type Node struct {
	// ID uniquely identifies the node within the blueprint.
	ID string `yaml:"id" json:"id"`
	// Name is an optional display label.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	// Kind selects the stage semantics and default port contract.
	Kind NodeKind `yaml:"kind" json:"kind"`
	// Position stores optional editor layout coordinates for this node.
	Position *Position `yaml:"position,omitempty" json:"position,omitempty"`
	// Inputs declares explicit input ports. When omitted on built-in stages,
	// the stage's canonical input ports apply.
	Inputs []Port `yaml:"inputs,omitempty" json:"inputs,omitempty"`
	// Outputs declares explicit output ports. When omitted on built-in stages,
	// the stage's canonical output ports apply.
	Outputs []Port `yaml:"outputs,omitempty" json:"outputs,omitempty"`
	// Trigger configures a KindTrigger node.
	Trigger *TriggerConfig `yaml:"trigger,omitempty" json:"trigger,omitempty"`
	// Sandbox configures a KindSandbox node.
	Sandbox *SandboxConfig `yaml:"sandbox,omitempty" json:"sandbox,omitempty"`
	// Prompt configures a KindPrompt node.
	Prompt *PromptConfig `yaml:"prompt,omitempty" json:"prompt,omitempty"`
	// CreatePR configures a KindCreatePR node.
	CreatePR *CreatePRConfig `yaml:"create_pr,omitempty" json:"create_pr,omitempty"`
	// Custom configures a KindCustom node.
	Custom *CustomConfig `yaml:"custom,omitempty" json:"custom,omitempty"`
}

// Port is a named, typed input or output slot on a node.
// Distinct port names allow a node to declare multiple inputs of the same
// PortKind or expose multiple outputs of different kinds.
type Port struct {
	// Name uniquely identifies the port among inputs or among outputs on its node.
	Name string `yaml:"name" json:"name"`
	// Kind is the payload type carried by this port.
	Kind PortKind `yaml:"kind" json:"kind"`
	// Required marks an input port that must be connected for the blueprint to
	// be valid. It must be false on output ports.
	Required bool `yaml:"required,omitempty" json:"required,omitempty"`
	// Description explains what the port expects or produces.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// Connection links one node's output port to another node's input port.
type Connection struct {
	// ID optionally identifies this connection. When set, it must be unique in
	// the blueprint.
	ID string `yaml:"id,omitempty" json:"id,omitempty"`
	// From names the producing node and output port.
	From Endpoint `yaml:"from" json:"from"`
	// To names the consuming node and input port.
	To Endpoint `yaml:"to" json:"to"`
}

// Endpoint identifies a port on a node.
type Endpoint struct {
	// Node is the ID of a node in Blueprint.Nodes.
	Node string `yaml:"node" json:"node"`
	// Port is the name of an input or output port on Node.
	Port string `yaml:"port" json:"port"`
}

// TriggerConfig configures an event trigger stage backed by forge-reactor and
// optional read-only context collection from forge-actions.
type TriggerConfig struct {
	// Event is the dotted forge-reactor event type (such as "forge.pipeline.completed").
	Event string `yaml:"event" json:"event"`
	// Filter narrows which incoming events start the flow.
	Filter EventFilter `yaml:"filter,omitempty" json:"filter,omitzero"`
	// Collect selects read-only forge context retrieved when the trigger fires.
	Collect TriggerCollect `yaml:"collect,omitempty" json:"collect,omitzero"`
}

// EventFilter restricts which events match a trigger. Empty fields match any value.
type EventFilter struct {
	// Repositories restricts matches to owner/name paths or globs.
	Repositories []string `yaml:"repositories,omitempty" json:"repositories,omitempty"`
	// Branches restricts matches to branch names or globs. Cannot be combined
	// with DefaultBranchOnly.
	Branches []string `yaml:"branches,omitempty" json:"branches,omitempty"`
	// DefaultBranchOnly restricts matches to the repository's default branch.
	DefaultBranchOnly bool `yaml:"default_branch_only,omitempty" json:"default_branch_only,omitempty"`
	// Pipelines restricts matches to named pipelines or workflow definitions.
	Pipelines []string `yaml:"pipelines,omitempty" json:"pipelines,omitempty"`
	// Results restricts matches to forge-actions outcomes
	// (success, failure, cancelled, skipped, neutral).
	Results []string `yaml:"results,omitempty" json:"results,omitempty"`
	// Origins restricts matches to forge-reactor origins (webhook, poll, published).
	Origins []string `yaml:"origins,omitempty" json:"origins,omitempty"`
}

// TriggerCollect selects read-only context gathered from forge-actions when a
// trigger fires.
type TriggerCollect struct {
	// PipelineLogs includes failed job logs in the trigger context.
	PipelineLogs bool `yaml:"pipeline_logs,omitempty" json:"pipeline_logs,omitempty"`
	// JobsOverview includes pipeline job statuses and metadata in the trigger context.
	JobsOverview bool `yaml:"jobs_overview,omitempty" json:"jobs_overview,omitempty"`
}

// SandboxConfig configures a compute sandbox stage backed by forge-environments.
// Reusable sandbox settings never include credentials, tokens or live handles.
type SandboxConfig struct {
	// Vendor selects a registered forge-environments provider. Empty uses the runner default.
	Vendor string `yaml:"vendor,omitempty" json:"vendor,omitempty"`
	// Segment is the lifecycle policy: "on_demand" (default) or "stable".
	Segment string `yaml:"segment,omitempty" json:"segment,omitempty"`
	// Image is the container or VM image to run.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Profile selects a provider compute size or template.
	Profile string `yaml:"profile,omitempty" json:"profile,omitempty"`
	// Region pins the provider region when set.
	Region string `yaml:"region,omitempty" json:"region,omitempty"`
	// Checkout clones the triggering repository and commit into the sandbox workspace.
	Checkout bool `yaml:"checkout,omitempty" json:"checkout,omitempty"`
	// TTLMinutes sets an on-demand sandbox lifetime in minutes. Zero uses the
	// runner default; forbidden when Segment is "stable".
	TTLMinutes int `yaml:"ttl_minutes,omitempty" json:"ttl_minutes,omitempty"`
	// Labels attaches non-secret metadata labels to the provisioned sandbox.
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// PromptConfig configures an agent prompt stage backed by forge-agents.
type PromptConfig struct {
	// Prompt is the prepared instruction given to the agent.
	Prompt string `yaml:"prompt" json:"prompt"`
	// Client optionally selects the agent CLI (for example: codex, claude, gemini, agy).
	Client string `yaml:"client,omitempty" json:"client,omitempty"`
	// Model optionally selects the model for Client.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// Effort optionally selects the reasoning effort level.
	Effort string `yaml:"effort,omitempty" json:"effort,omitempty"`
	// PolicyMode sets the forge-agents permission mode: "read_only", "edit" or "full".
	PolicyMode string `yaml:"policy_mode,omitempty" json:"policy_mode,omitempty"`
	// InheritTriggerContext controls whether trigger context and evidence from
	// upstream triggers are supplied to the agent. Defaults to true when nil.
	InheritTriggerContext *bool `yaml:"inherit_trigger_context,omitempty" json:"inherit_trigger_context,omitempty"`
	// WaitForSubagents controls whether downstream stages wait for the root
	// agent and all spawned sub-agents to finish. Defaults to true when nil.
	WaitForSubagents *bool `yaml:"wait_for_subagents,omitempty" json:"wait_for_subagents,omitempty"`
	// TimeoutMinutes bounds execution time in minutes. Zero uses the runner default.
	TimeoutMinutes int `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	// MaxSubagents limits child agents spawned during this stage. Zero uses the runner default.
	MaxSubagents int `yaml:"max_subagents,omitempty" json:"max_subagents,omitempty"`
}

// InheritsTriggerContext reports whether trigger context is inherited by default.
func (c PromptConfig) InheritsTriggerContext() bool {
	return c.InheritTriggerContext == nil || *c.InheritTriggerContext
}

// WaitsForSubagents reports whether the stage waits for spawned sub-agents before completing.
func (c PromptConfig) WaitsForSubagents() bool {
	return c.WaitForSubagents == nil || *c.WaitForSubagents
}

// CreatePRConfig configures a pull request stage backed by forge-changes.
type CreatePRConfig struct {
	// Title is the pull request title or template. Empty defaults to the fix summary.
	Title string `yaml:"title,omitempty" json:"title,omitempty"`
	// Description is the pull request body or template.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// BranchPrefix prefixes the generated head branch name.
	BranchPrefix string `yaml:"branch_prefix,omitempty" json:"branch_prefix,omitempty"`
	// TargetBranch overrides the target branch. Empty targets the trigger branch.
	TargetBranch string `yaml:"target_branch,omitempty" json:"target_branch,omitempty"`
	// Draft opens the pull request as a draft when true.
	Draft bool `yaml:"draft,omitempty" json:"draft,omitempty"`
	// IncludeEvidence appends a summary of inherited and fix evidence to the PR body.
	IncludeEvidence bool `yaml:"include_evidence,omitempty" json:"include_evidence,omitempty"`
}

// CustomConfig configures a KindCustom node whose runtime behavior is defined
// outside the built-in stages (for example, future script or join stages).
type CustomConfig struct {
	// Type names the custom stage behavior, such as "script" or "join".
	Type string `yaml:"type" json:"type"`
	// Capability optionally names a forge-tool capability used by this node.
	Capability Capability `yaml:"capability,omitempty" json:"capability,omitempty"`
}
