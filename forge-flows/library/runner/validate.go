package runner

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type flowPlan struct {
	blueprint   *blueprint.Blueprint
	triggerID   string
	order       []string
	nodes       map[string]blueprint.Node
	incoming    map[string][]blueprint.Connection
	incomingByP map[string]map[string]blueprint.Connection
}

// ValidateBlueprint validates bp and checks that its graph shape is supported
// by Runner.
//
// Supported graphs are acyclic, single-trigger blueprints composed solely of
// built-in stages (trigger, sandbox, prompt, create_pr) using canonical ports,
// with every node reachable from the trigger and valid glob filter patterns.
// Custom stages (such as scripts and joins), multi-input joins, multiple
// triggers and disconnected nodes fail before any stage side effects.
func ValidateBlueprint(bp *blueprint.Blueprint) error {
	_, err := compilePlan(bp)
	return err
}

func compilePlan(bp *blueprint.Blueprint) (*flowPlan, error) {
	if bp == nil {
		return nil, fmt.Errorf("%w: blueprint is nil", blueprint.ErrInvalid)
	}
	if err := bp.Validate(); err != nil {
		return nil, err
	}

	triggerID, err := validateSupportedNodes(bp)
	if err != nil {
		return nil, err
	}

	if err := validateReachability(bp, triggerID); err != nil {
		return nil, err
	}

	order, err := bp.Order()
	if err != nil {
		return nil, err
	}

	cloned := cloneBlueprint(bp)
	nodes := make(map[string]blueprint.Node, len(cloned.Nodes))
	incoming := make(map[string][]blueprint.Connection, len(cloned.Nodes))
	incomingByP := make(map[string]map[string]blueprint.Connection, len(cloned.Nodes))

	for _, n := range cloned.Nodes {
		nodes[n.ID] = n
		conns := cloned.Incoming(n.ID)
		incoming[n.ID] = conns

		byPort := make(map[string]blueprint.Connection, len(conns))
		for _, c := range conns {
			byPort[c.To.Port] = c
		}
		incomingByP[n.ID] = byPort
	}

	return &flowPlan{
		blueprint:   cloned,
		triggerID:   triggerID,
		order:       order,
		nodes:       nodes,
		incoming:    incoming,
		incomingByP: incomingByP,
	}, nil
}

func validateSupportedNodes(bp *blueprint.Blueprint) (string, error) {
	var triggerIDs []string

	for _, n := range bp.Nodes {
		if err := validateSupportedNode(n); err != nil {
			return "", err
		}
		if n.Kind == blueprint.KindTrigger {
			triggerIDs = append(triggerIDs, n.ID)
		}
	}

	if len(triggerIDs) == 0 {
		return "", fmt.Errorf("%w: blueprint %q must define one trigger node", ErrUnsupported, bp.ID)
	}
	if len(triggerIDs) > 1 {
		return "", fmt.Errorf(
			"%w: blueprint %q defines %d trigger nodes (multi-trigger flows are not supported)",
			ErrUnsupported, bp.ID, len(triggerIDs),
		)
	}

	return triggerIDs[0], nil
}

func validateSupportedNode(n blueprint.Node) error {
	switch n.Kind {
	case blueprint.KindTrigger:
		if err := validateFilterGlobs(n.ID, n.Trigger.Filter); err != nil {
			return err
		}
	case blueprint.KindSandbox, blueprint.KindPrompt, blueprint.KindCreatePR:
	case blueprint.KindCustom:
		customType := ""
		if n.Custom != nil {
			customType = n.Custom.Type
		}
		return fmt.Errorf("%w: node %q uses custom stage type %q (future work)", ErrUnsupported, n.ID, customType)
	default:
		return fmt.Errorf("%w: node %q has unsupported stage kind %q", ErrUnsupported, n.ID, n.Kind)
	}

	return validateCanonicalPortsOnly(n)
}

func validateCanonicalPortsOnly(n blueprint.Node) error {
	canonicalIn := portSet(n.Kind.CanonicalInputs())
	for _, p := range n.EffectiveInputs() {
		if _, ok := canonicalIn[p.Name]; !ok {
			return fmt.Errorf(
				"%w: node %q declares unsupported input port %q (multi-input joins are future work)",
				ErrUnsupported, n.ID, p.Name,
			)
		}
	}

	canonicalOut := portSet(n.Kind.CanonicalOutputs())
	for _, p := range n.EffectiveOutputs() {
		if _, ok := canonicalOut[p.Name]; !ok {
			return fmt.Errorf(
				"%w: node %q declares unsupported output port %q",
				ErrUnsupported, n.ID, p.Name,
			)
		}
	}

	return nil
}

func portSet(ports []blueprint.Port) map[string]blueprint.Port {
	out := make(map[string]blueprint.Port, len(ports))
	for _, p := range ports {
		out[p.Name] = p
	}

	return out
}

func validateReachability(bp *blueprint.Blueprint, triggerID string) error {
	for _, n := range bp.Nodes {
		if n.ID == triggerID {
			continue
		}
		if !slices.Contains(bp.Ancestors(n.ID), triggerID) {
			return fmt.Errorf("%w: node %q is not reachable from trigger %q", ErrUnsupported, n.ID, triggerID)
		}
	}

	return nil
}

func validateHandlersForPlan(plan *flowPlan, h Handlers) error {
	for _, id := range plan.order {
		n := plan.nodes[id]
		if !hasHandlerForKind(h, n.Kind) {
			return fmt.Errorf("%w: blueprint %q node %q requires a %q handler", ErrMissingHandler, plan.blueprint.ID, n.ID, n.Kind)
		}
	}

	return nil
}

func hasHandlerForKind(h Handlers, kind blueprint.NodeKind) bool {
	switch kind {
	case blueprint.KindTrigger:
		return h.Trigger != nil
	case blueprint.KindSandbox:
		return h.Sandbox != nil
	case blueprint.KindPrompt:
		return h.Prompt != nil
	case blueprint.KindCreatePR:
		return h.CreatePR != nil
	default:
		return false
	}
}

func canonicalOutputKind(kind blueprint.NodeKind) (blueprint.PortKind, bool) {
	switch kind {
	case blueprint.KindTrigger:
		return blueprint.PortKindTrigger, true
	case blueprint.KindSandbox:
		return blueprint.PortKindSandbox, true
	case blueprint.KindPrompt:
		return blueprint.PortKindFix, true
	case blueprint.KindCreatePR:
		return blueprint.PortKindProposal, true
	default:
		return "", false
	}
}

// MatchEvent reports whether event satisfies cfg's event type and filter rules.
// Empty filter lists match any value.
func MatchEvent(cfg blueprint.TriggerConfig, event stage.TriggerContext) bool {
	if event.EventType != cfg.Event {
		return false
	}

	f := cfg.Filter
	if !matchGlobs(f.Repositories, event.Repository, true) {
		return false
	}
	if f.DefaultBranchOnly && !event.DefaultBranch {
		return false
	}
	if !matchGlobs(f.Branches, event.Branch, false) {
		return false
	}
	if !matchExact(f.Origins, event.Origin) {
		return false
	}

	return matchPipelineFilter(f, event.Pipeline)
}

func matchPipelineFilter(f blueprint.EventFilter, p *stage.PipelineContext) bool {
	if len(f.Pipelines) == 0 && len(f.Results) == 0 {
		return true
	}
	if p == nil {
		return false
	}

	return matchExact(f.Pipelines, p.Name) && matchExact(f.Results, p.Result)
}

func matchExact(allowed []string, value string) bool {
	if len(allowed) == 0 {
		return true
	}
	if value == "" {
		return false
	}

	return slices.Contains(allowed, value)
}

func matchGlobs(patterns []string, value string, foldCase bool) bool {
	if len(patterns) == 0 {
		return true
	}
	if value == "" {
		return false
	}

	for _, pat := range patterns {
		if matchGlob(pat, value, foldCase) {
			return true
		}
	}

	return false
}

func validateFilterGlobs(nodeID string, f blueprint.EventFilter) error {
	for _, pat := range f.Repositories {
		if err := validateGlob(pat); err != nil {
			return fmt.Errorf("%w: node %q invalid repository glob %q: %w", ErrInvalid, nodeID, pat, err)
		}
	}
	for _, pat := range f.Branches {
		if err := validateGlob(pat); err != nil {
			return fmt.Errorf("%w: node %q invalid branch glob %q: %w", ErrInvalid, nodeID, pat, err)
		}
	}

	return nil
}

func validateGlob(pattern string) error {
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return err
		}
	}

	return nil
}

func matchGlob(pattern, value string, foldCase bool) bool {
	if foldCase {
		pattern = strings.ToLower(pattern)
		value = strings.ToLower(value)
	}
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, value)
		return err == nil && ok
	}

	return matchDoublestar(strings.Split(pattern, "/"), strings.Split(value, "/"))
}

func matchDoublestar(pSegs, vSegs []string) bool {
	pLen, vLen := len(pSegs), len(vSegs)
	prev := make([]bool, vLen+1)
	prev[0] = true

	for i := 1; i <= pLen; i++ {
		cur := make([]bool, vLen+1)
		seg := pSegs[i-1]
		trailing := seg == "**" && i == pLen && pLen > 1

		for j := 0; j <= vLen; j++ {
			cur[j] = matchSegmentCell(seg, trailing, vSegs, j, prev, cur)
		}
		prev = cur
	}

	return prev[vLen]
}

func matchSegmentCell(seg string, trailing bool, vSegs []string, j int, prev, cur []bool) bool {
	if seg == "**" {
		if trailing {
			return j > 0 && (prev[j-1] || cur[j-1])
		}
		return prev[j] || (j > 0 && cur[j-1])
	}
	if j == 0 || !prev[j-1] {
		return false
	}

	ok, err := path.Match(seg, vSegs[j-1])
	return err == nil && ok
}
