package runner

import (
	"maps"
	"slices"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func cloneBlueprint(bp *blueprint.Blueprint) *blueprint.Blueprint {
	if bp == nil {
		return nil
	}

	out := *bp
	out.Nodes = make([]blueprint.Node, len(bp.Nodes))
	for i, n := range bp.Nodes {
		out.Nodes[i] = cloneNode(n)
	}
	out.Connections = slices.Clone(bp.Connections)

	return &out
}

func cloneNode(n blueprint.Node) blueprint.Node {
	out := n
	out.Inputs = slices.Clone(n.Inputs)
	out.Outputs = slices.Clone(n.Outputs)

	if n.Trigger != nil {
		cfg := cloneTriggerConfig(*n.Trigger)
		out.Trigger = &cfg
	}
	if n.Sandbox != nil {
		cfg := cloneSandboxConfig(*n.Sandbox)
		out.Sandbox = &cfg
	}
	if n.Prompt != nil {
		cfg := clonePromptConfig(*n.Prompt)
		out.Prompt = &cfg
	}
	if n.CreatePR != nil {
		cfg := *n.CreatePR
		out.CreatePR = &cfg
	}
	if n.Custom != nil {
		cfg := *n.Custom
		out.Custom = &cfg
	}

	return out
}

func cloneTriggerConfig(cfg blueprint.TriggerConfig) blueprint.TriggerConfig {
	out := cfg
	out.Filter = blueprint.EventFilter{
		Repositories:      slices.Clone(cfg.Filter.Repositories),
		Branches:          slices.Clone(cfg.Filter.Branches),
		DefaultBranchOnly: cfg.Filter.DefaultBranchOnly,
		Pipelines:         slices.Clone(cfg.Filter.Pipelines),
		Results:           slices.Clone(cfg.Filter.Results),
		Origins:           slices.Clone(cfg.Filter.Origins),
	}

	return out
}

func cloneSandboxConfig(cfg blueprint.SandboxConfig) blueprint.SandboxConfig {
	out := cfg
	out.Labels = maps.Clone(cfg.Labels)

	return out
}

func clonePromptConfig(cfg blueprint.PromptConfig) blueprint.PromptConfig {
	out := cfg
	out.InheritTriggerContext = cloneBoolPtr(cfg.InheritTriggerContext)
	out.WaitForSubagents = cloneBoolPtr(cfg.WaitForSubagents)

	return out
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}

	cp := *v
	return &cp
}

func cloneTimePtr(v *time.Time) *time.Time {
	if v == nil {
		return nil
	}

	cp := *v
	return &cp
}

func cloneTriggerContext(t stage.TriggerContext) stage.TriggerContext {
	out := t
	if t.Pipeline != nil {
		p := *t.Pipeline
		p.Jobs = slices.Clone(t.Pipeline.Jobs)
		out.Pipeline = &p
	}
	out.Evidence = slices.Clone(t.Evidence)

	return out
}

func cloneTriggerContextPtr(t *stage.TriggerContext) *stage.TriggerContext {
	if t == nil {
		return nil
	}

	cp := cloneTriggerContext(*t)
	return &cp
}

func cloneSandboxRef(s stage.SandboxRef) stage.SandboxRef {
	out := s
	out.ExpiresAt = cloneTimePtr(s.ExpiresAt)
	out.Labels = maps.Clone(s.Labels)

	return out
}

func cloneSandboxRefPtr(s *stage.SandboxRef) *stage.SandboxRef {
	if s == nil {
		return nil
	}

	cp := cloneSandboxRef(*s)
	return &cp
}

func cloneFixResult(f stage.FixResult) stage.FixResult {
	out := f
	out.ChangedFiles = slices.Clone(f.ChangedFiles)
	out.Evidence = slices.Clone(f.Evidence)

	return out
}

func cloneFixResultPtr(f *stage.FixResult) *stage.FixResult {
	if f == nil {
		return nil
	}

	cp := cloneFixResult(*f)
	return &cp
}

func cloneProposalRefPtr(p *stage.ProposalRef) *stage.ProposalRef {
	if p == nil {
		return nil
	}

	cp := *p
	return &cp
}

func cloneEvidencePtr(ev *stage.Evidence) *stage.Evidence {
	if ev == nil {
		return nil
	}

	cp := *ev
	return &cp
}

func clonePortValue(v stage.PortValue) stage.PortValue {
	return stage.PortValue{
		Kind:     v.Kind,
		Trigger:  cloneTriggerContextPtr(v.Trigger),
		Sandbox:  cloneSandboxRefPtr(v.Sandbox),
		Fix:      cloneFixResultPtr(v.Fix),
		Proposal: cloneProposalRefPtr(v.Proposal),
		Evidence: cloneEvidencePtr(v.Evidence),
	}
}

func clonePortValuePtr(v *stage.PortValue) *stage.PortValue {
	if v == nil {
		return nil
	}

	cp := clonePortValue(*v)
	return &cp
}
