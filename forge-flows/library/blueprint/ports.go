package blueprint

import "slices"

// CanonicalInputs returns the default input ports for a built-in NodeKind.
// KindCustom has no canonical ports and must declare its own.
func (k NodeKind) CanonicalInputs() []Port {
	switch k {
	case KindTrigger:
		return nil
	case KindSandbox:
		return []Port{
			{Name: PortTrigger, Kind: PortKindTrigger, Required: true},
		}
	case KindPrompt:
		return []Port{
			{Name: PortSandbox, Kind: PortKindSandbox, Required: true},
			{Name: PortTrigger, Kind: PortKindTrigger},
		}
	case KindCreatePR:
		return []Port{
			{Name: PortFix, Kind: PortKindFix, Required: true},
			{Name: PortTrigger, Kind: PortKindTrigger},
		}
	default:
		return nil
	}
}

// CanonicalOutputs returns the default output ports for a built-in NodeKind.
// KindCustom has no canonical ports and must declare its own.
func (k NodeKind) CanonicalOutputs() []Port {
	switch k {
	case KindTrigger:
		return []Port{
			{Name: PortContext, Kind: PortKindTrigger},
		}
	case KindSandbox:
		return []Port{
			{Name: PortSandbox, Kind: PortKindSandbox},
		}
	case KindPrompt:
		return []Port{
			{Name: PortFix, Kind: PortKindFix},
		}
	case KindCreatePR:
		return []Port{
			{Name: PortProposal, Kind: PortKindProposal},
		}
	default:
		return nil
	}
}

// EffectiveInputs returns the node's declared input ports, or the canonical
// input ports for its Kind when Inputs is empty.
func (n Node) EffectiveInputs() []Port {
	if len(n.Inputs) > 0 {
		return slices.Clone(n.Inputs)
	}

	return n.Kind.CanonicalInputs()
}

// EffectiveOutputs returns the node's declared output ports, or the canonical
// output ports for its Kind when Outputs is empty.
func (n Node) EffectiveOutputs() []Port {
	if len(n.Outputs) > 0 {
		return slices.Clone(n.Outputs)
	}

	return n.Kind.CanonicalOutputs()
}

// Capabilities returns the existing forge-tool capabilities required by n,
// in sorted order without duplicates.
func (n Node) Capabilities() []Capability {
	var caps []Capability
	switch n.Kind {
	case KindTrigger:
		caps = append(caps, CapabilityEvents)
		if n.Trigger != nil && (n.Trigger.Collect.PipelineLogs || n.Trigger.Collect.JobsOverview) {
			caps = append(caps, CapabilityPipelineLogs)
		}
	case KindSandbox:
		caps = append(caps, CapabilitySandbox)
	case KindPrompt:
		caps = append(caps, CapabilityAgentPrompt)
	case KindCreatePR:
		caps = append(caps, CapabilityPullRequest)
		if n.CreatePR != nil && n.CreatePR.IncludeEvidence {
			caps = append(caps, CapabilityEvidence)
		}
	case KindCustom:
		if n.Custom != nil && n.Custom.Capability != "" {
			caps = append(caps, n.Custom.Capability)
		}
	}

	if hasEvidencePort(n.EffectiveInputs()) || hasEvidencePort(n.EffectiveOutputs()) {
		caps = append(caps, CapabilityEvidence)
	}

	return uniqueCapabilities(caps)
}

// Capabilities returns every existing forge-tool capability referenced by b,
// in sorted order without duplicates.
func (b *Blueprint) Capabilities() []Capability {
	var caps []Capability
	for _, n := range b.Nodes {
		caps = append(caps, n.Capabilities()...)
	}

	return uniqueCapabilities(caps)
}

func hasEvidencePort(ports []Port) bool {
	for _, p := range ports {
		if p.Kind == PortKindEvidence {
			return true
		}
	}

	return false
}

func uniqueCapabilities(caps []Capability) []Capability {
	if len(caps) == 0 {
		return nil
	}

	slices.Sort(caps)
	return slices.Compact(caps)
}

func isKnownNodeKind(k NodeKind) bool {
	switch k {
	case KindTrigger, KindSandbox, KindPrompt, KindCreatePR, KindCustom:
		return true
	default:
		return false
	}
}

func isKnownPortKind(k PortKind) bool {
	switch k {
	case PortKindTrigger, PortKindSandbox, PortKindFix, PortKindProposal, PortKindLog, PortKindEvidence:
		return true
	default:
		return false
	}
}
