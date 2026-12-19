package stage

import (
	"context"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

// TriggerRequest supplies inputs to resolve and enrich a trigger stage.
type TriggerRequest struct {
	// Run identifies the flow execution.
	Run Run
	// NodeID is the blueprint node ID of the trigger stage.
	NodeID string
	// Config holds the reusable trigger configuration from the blueprint.
	Config blueprint.TriggerConfig
	// Event is the initial trigger event before optional read-only enrichment.
	Event TriggerContext
}

// TriggerStage resolves a trigger event and optionally gathers read-only forge
// context (such as pipeline logs and job summaries via forge-actions).
type TriggerStage interface {
	Resolve(ctx context.Context, req TriggerRequest) (TriggerContext, error)
}

// SandboxRequest supplies inputs to provision a sandbox for a flow run.
type SandboxRequest struct {
	// Run identifies the flow execution.
	Run Run
	// NodeID is the blueprint node ID of the sandbox stage.
	NodeID string
	// Config holds the reusable sandbox configuration from the blueprint.
	Config blueprint.SandboxConfig
	// Trigger is the triggering event context.
	Trigger TriggerContext
	// Evidence carries inherited evidence from upstream stages.
	Evidence []Evidence
}

// SandboxStage provisions and releases isolated sandboxes (backed by forge-environments).
type SandboxStage interface {
	Prepare(ctx context.Context, req SandboxRequest) (SandboxRef, error)
	Release(ctx context.Context, run Run, ref SandboxRef) error
}

// PromptRequest supplies inputs to run a prepared agent prompt inside a sandbox.
type PromptRequest struct {
	// Run identifies the flow execution.
	Run Run
	// NodeID is the blueprint node ID of the prompt stage.
	NodeID string
	// Config holds the reusable prompt configuration from the blueprint.
	Config blueprint.PromptConfig
	// Sandbox is the handle to the provisioned sandbox workspace.
	Sandbox SandboxRef
	// Trigger is populated when the stage inherits trigger context or receives
	// an explicit trigger input.
	Trigger *TriggerContext
	// Evidence carries inherited evidence from upstream triggers and stages.
	Evidence []Evidence
	// ExtraInputs carries any additional named input ports wired to this node,
	// keyed by input port name.
	ExtraInputs map[string]PortValue
}

// PromptStage executes a prepared agent prompt in a sandbox and returns the
// completed fix once the root agent and any awaited sub-agents finish
// (backed by forge-agents).
type PromptStage interface {
	Execute(ctx context.Context, req PromptRequest) (FixResult, error)
}

// CreatePRRequest supplies inputs to open a pull request from a completed fix.
type CreatePRRequest struct {
	// Run identifies the flow execution.
	Run Run
	// NodeID is the blueprint node ID of the create_pr stage.
	NodeID string
	// Config holds the reusable pull request configuration from the blueprint.
	Config blueprint.CreatePRConfig
	// Fix describes the completed fix produced by the upstream prompt stage.
	Fix FixResult
	// Trigger is populated when the stage inherits trigger context or receives
	// an explicit trigger input.
	Trigger *TriggerContext
	// Evidence carries inherited and fix-produced evidence to reference in the PR.
	Evidence []Evidence
}

// CreatePRStage opens a pull request for a completed fix (backed by forge-changes).
type CreatePRStage interface {
	Create(ctx context.Context, req CreatePRRequest) (ProposalRef, error)
}

// InheritEvidence returns a new slice combining evidence from trigger (if non-nil)
// followed by every upstream evidence slice in order. Caller slices are never mutated.
func InheritEvidence(trigger *TriggerContext, upstream ...[]Evidence) []Evidence {
	total := 0
	if trigger != nil {
		total += len(trigger.Evidence)
	}
	for _, list := range upstream {
		total += len(list)
	}
	if total == 0 {
		return nil
	}

	out := make([]Evidence, 0, total)
	if trigger != nil {
		out = append(out, trigger.Evidence...)
	}
	for _, list := range upstream {
		out = append(out, list...)
	}

	return out
}
