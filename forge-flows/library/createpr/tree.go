package createpr

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// AgentTreeVerifier verifies that the forge-agents root agent named by
// FixResult.AgentID and all of its descendants finished successfully before
// createpr publishes a branch or opens a pull request.
type AgentTreeVerifier struct {
	agents AgentTreeReader
}

var _ TreeVerifier = (*AgentTreeVerifier)(nil)

// NewAgentTreeVerifier constructs an AgentTreeVerifier backed by agents.
func NewAgentTreeVerifier(agents AgentTreeReader) (*AgentTreeVerifier, error) {
	if agents == nil {
		return nil, fmt.Errorf("%w: agent tree reader is required", ErrInvalid)
	}

	return &AgentTreeVerifier{agents: agents}, nil
}

// VerifyTree checks that req.Fix.AgentID identifies an idle, succeeded root
// agent with no unfinished or active descendants.
func (v *AgentTreeVerifier) VerifyTree(ctx context.Context, req stage.CreatePRRequest) error {
	rootID := strings.TrimSpace(req.Fix.AgentID)
	if rootID == "" {
		return fmt.Errorf("%w: fix result has no root agent id to verify", ErrFixNotReady)
	}

	root, err := v.agents.Get(ctx, rootID)
	if err != nil {
		if errors.Is(err, agent.ErrNotFound) {
			return fmt.Errorf("%w: root agent %q not found", ErrFixNotReady, rootID)
		}
		return fmt.Errorf("createpr: read root agent %q: %w", rootID, err)
	}

	if err := checkSettledRoot(root); err != nil {
		return err
	}

	tree, err := v.agents.List(ctx, agent.Filter{Root: rootID})
	if err != nil {
		return fmt.Errorf("createpr: list agent tree %q: %w", rootID, err)
	}

	for _, member := range tree {
		if member.ID == root.ID {
			continue
		}
		if isUnfinishedState(member.State) {
			return fmt.Errorf("%w: descendant agent %q is still %s", ErrFixNotReady, member.ID, member.State)
		}
	}

	return nil
}

func checkSettledRoot(root agent.Agent) error {
	if root.State != agent.StateIdle {
		return fmt.Errorf("%w: root agent %q is in state %q", ErrFixNotReady, root.ID, root.State)
	}
	if root.Turns == 0 || root.ResultStatus != transcript.StatusSuccess {
		return fmt.Errorf("%w: root agent %q finished with result status %q", ErrFixNotReady, root.ID, root.ResultStatus)
	}

	return nil
}

func isUnfinishedState(s agent.State) bool {
	switch s {
	case agent.StateCreated, agent.StateRunning, agent.StateWaitingInput, agent.StateWaitingChildren:
		return true
	default:
		return false
	}
}
