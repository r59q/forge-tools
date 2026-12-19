package stage

import (
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

// Validate checks that r carries a valid run identity.
func (r Run) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("%w: run id is required", ErrInvalid)
	}
	if strings.TrimSpace(r.BlueprintID) == "" {
		return fmt.Errorf("%w: blueprint id is required", ErrInvalid)
	}
	if r.Attempt < 0 {
		return fmt.Errorf("%w: attempt must not be negative", ErrInvalid)
	}

	return nil
}

// Validate checks that e has a known kind and non-empty title.
func (e Evidence) Validate() error {
	if !isKnownEvidenceKind(e.Kind) {
		return fmt.Errorf("%w: unknown evidence kind %q", ErrInvalid, e.Kind)
	}
	if strings.TrimSpace(e.Title) == "" {
		return fmt.Errorf("%w: evidence title is required", ErrInvalid)
	}

	return nil
}

// Validate checks that t carries event identity, repository and valid evidence.
func (t TriggerContext) Validate() error {
	if strings.TrimSpace(t.EventID) == "" {
		return fmt.Errorf("%w: trigger event id is required", ErrInvalid)
	}
	if strings.TrimSpace(t.EventType) == "" {
		return fmt.Errorf("%w: trigger event type is required", ErrInvalid)
	}
	if strings.TrimSpace(t.Repository) == "" {
		return fmt.Errorf("%w: trigger repository is required", ErrInvalid)
	}
	if t.Pipeline != nil && strings.TrimSpace(t.Pipeline.ID) == "" {
		return fmt.Errorf("%w: pipeline id is required when pipeline context is set", ErrInvalid)
	}
	for i, ev := range t.Evidence {
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("trigger evidence[%d]: %w", i, err)
		}
	}

	return nil
}

// Validate checks that s identifies a sandbox handle.
func (s SandboxRef) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("%w: sandbox id is required", ErrInvalid)
	}
	if s.Segment != "" && s.Segment != "on_demand" && s.Segment != "stable" {
		return fmt.Errorf("%w: unknown sandbox segment %q", ErrInvalid, s.Segment)
	}

	return nil
}

// Validate checks that f carries sandbox, summary, branch, commit and valid evidence.
func (f FixResult) Validate() error {
	if strings.TrimSpace(f.SandboxID) == "" {
		return fmt.Errorf("%w: fix sandbox id is required", ErrInvalid)
	}
	if strings.TrimSpace(f.Summary) == "" {
		return fmt.Errorf("%w: fix summary is required", ErrInvalid)
	}
	if strings.TrimSpace(f.Branch) == "" {
		return fmt.Errorf("%w: fix branch is required", ErrInvalid)
	}
	if strings.TrimSpace(f.HeadCommit) == "" {
		return fmt.Errorf("%w: fix head commit is required", ErrInvalid)
	}
	if f.SubagentCount < 0 {
		return fmt.Errorf("%w: subagent count must not be negative", ErrInvalid)
	}
	for i, ev := range f.Evidence {
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("fix evidence[%d]: %w", i, err)
		}
	}

	return nil
}

// Validate checks that p identifies a created pull request.
func (p ProposalRef) Validate() error {
	if strings.TrimSpace(p.Repository) == "" {
		return fmt.Errorf("%w: proposal repository is required", ErrInvalid)
	}
	if p.Number <= 0 {
		return fmt.Errorf("%w: proposal number must be positive", ErrInvalid)
	}

	return nil
}

// Validate checks that v populates only the payload matching Kind and that the
// payload itself is valid.
func (v PortValue) Validate() error {
	count := 0
	for _, set := range []bool{v.Trigger != nil, v.Sandbox != nil, v.Fix != nil, v.Proposal != nil, v.Evidence != nil} {
		if set {
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("%w: port value must populate exactly one payload, got %d", ErrInvalid, count)
	}

	switch v.Kind {
	case blueprint.PortKindTrigger:
		if v.Trigger == nil {
			return fmt.Errorf("%w: port kind %q requires Trigger payload", ErrInvalid, v.Kind)
		}
		return v.Trigger.Validate()
	case blueprint.PortKindSandbox:
		if v.Sandbox == nil {
			return fmt.Errorf("%w: port kind %q requires Sandbox payload", ErrInvalid, v.Kind)
		}
		return v.Sandbox.Validate()
	case blueprint.PortKindFix:
		if v.Fix == nil {
			return fmt.Errorf("%w: port kind %q requires Fix payload", ErrInvalid, v.Kind)
		}
		return v.Fix.Validate()
	case blueprint.PortKindProposal:
		if v.Proposal == nil {
			return fmt.Errorf("%w: port kind %q requires Proposal payload", ErrInvalid, v.Kind)
		}
		return v.Proposal.Validate()
	case blueprint.PortKindLog:
		return validateEvidencePort(v.Kind, v.Evidence, EvidenceLog)
	case blueprint.PortKindEvidence:
		return validateEvidencePort(v.Kind, v.Evidence, "")
	default:
		return fmt.Errorf("%w: unknown port kind %q", ErrInvalid, v.Kind)
	}
}

func validateEvidencePort(portKind blueprint.PortKind, ev *Evidence, requiredKind EvidenceKind) error {
	if ev == nil {
		return fmt.Errorf("%w: port kind %q requires Evidence payload", ErrInvalid, portKind)
	}
	if err := ev.Validate(); err != nil {
		return err
	}
	if requiredKind != "" && ev.Kind != requiredKind {
		return fmt.Errorf("%w: port kind %q requires evidence kind %q, got %q", ErrInvalid, portKind, requiredKind, ev.Kind)
	}

	return nil
}

func isKnownEvidenceKind(k EvidenceKind) bool {
	switch k {
	case EvidenceLog, EvidenceTestResult, EvidenceScreenshot, EvidenceDocument, EvidenceWorkspace:
		return true
	default:
		return false
	}
}
