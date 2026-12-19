package blueprint

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

const (
	maxIDLen        = 64
	maxEventTypeLen = 128
	maxModelLen     = 128
)

// Problem describes one validation failure in a blueprint definition.
type Problem struct {
	// Path locates the offending field, such as nodes.fix-prompt.prompt.
	Path string
	// Message explains what is wrong and how to fix it.
	Message string
}

// String formats p as "path: message", or message alone when Path is empty.
func (p Problem) String() string {
	if p.Path == "" {
		return p.Message
	}

	return p.Path + ": " + p.Message
}

// ValidationError collects every problem found in a blueprint. It wraps ErrInvalid.
type ValidationError struct {
	Problems []Problem
}

// Error formats every problem on its own line.
func (e *ValidationError) Error() string {
	lines := make([]string, 0, len(e.Problems)+1)
	lines = append(lines, ErrInvalid.Error())
	for _, p := range e.Problems {
		lines = append(lines, p.String())
	}

	return strings.Join(lines, "\n")
}

// Unwrap returns ErrInvalid so errors.Is(err, ErrInvalid) matches.
func (e *ValidationError) Unwrap() error {
	return ErrInvalid
}

// ProblemsOf extracts structured Problems from err, or wraps err as one Problem.
func ProblemsOf(err error) []Problem {
	if err == nil {
		return nil
	}

	var valErr *ValidationError
	if errors.As(err, &valErr) {
		out := make([]Problem, len(valErr.Problems))
		copy(out, valErr.Problems)
		return out
	}

	return []Problem{{Message: err.Error()}}
}

// Validate checks b and returns a *ValidationError when any rule fails.
func (b *Blueprint) Validate() error {
	problems := b.Problems()
	if len(problems) == 0 {
		return nil
	}

	return &ValidationError{Problems: problems}
}

// Problems returns every validation problem found in b in deterministic order.
func (b *Blueprint) Problems() []Problem {
	if b == nil {
		return []Problem{{Message: "blueprint is nil"}}
	}

	v := &validator{}
	if b.Version != Version {
		v.add("version", "must be "+Version)
	}

	if !isValidID(b.ID) {
		v.add("id", "must be a lowercase identifier (letters, digits, '-' or '_')")
	}

	if len(b.Nodes) == 0 {
		v.add("nodes", "must contain at least one node")
		return v.problems
	}

	index := v.nodes(b.Nodes)
	v.connections(b.Nodes, b.Connections, index)

	return v.problems
}

type validator struct {
	problems []Problem
}

func (v *validator) add(path, msg string) {
	v.problems = append(v.problems, Problem{Path: path, Message: msg})
}

func (v *validator) addf(path, format string, args ...any) {
	v.add(path, fmt.Sprintf(format, args...))
}

func (v *validator) nodes(nodes []Node) map[string]Node {
	index := make(map[string]Node, len(nodes))
	for i, n := range nodes {
		path := fmt.Sprintf("nodes[%d]", i)
		if n.ID != "" {
			path = "nodes." + n.ID
		}

		switch {
		case n.ID == "":
			v.add(path+".id", "is required")
		case !isValidID(n.ID):
			v.addf(path+".id", "invalid node id %q", n.ID)
		case hasNode(index, n.ID):
			v.addf(path+".id", "duplicate node id %q", n.ID)
		default:
			index[n.ID] = n
		}

		v.node(path, n)
	}

	return index
}

func hasNode(index map[string]Node, id string) bool {
	_, ok := index[id]
	return ok
}

func (v *validator) node(path string, n Node) {
	if !isKnownNodeKind(n.Kind) {
		v.addf(path+".kind", "unknown node kind %q", n.Kind)
		return
	}

	if n.Position != nil {
		if n.Position.X < 0 {
			v.add(path+".position.x", "must not be negative")
		}
		if n.Position.Y < 0 {
			v.add(path+".position.y", "must not be negative")
		}
	}

	v.nodeConfigs(path, n)
	v.nodePorts(path, n)
}

func (v *validator) nodeConfigs(path string, n Node) {
	v.checkExclusiveConfigs(path, n)

	switch n.Kind {
	case KindTrigger:
		if n.Trigger == nil {
			v.add(path+".trigger", "is required for kind \"trigger\"")
			return
		}
		v.triggerConfig(path+".trigger", *n.Trigger)
	case KindSandbox:
		if n.Sandbox == nil {
			v.add(path+".sandbox", "is required for kind \"sandbox\"")
			return
		}
		v.sandboxConfig(path+".sandbox", *n.Sandbox)
	case KindPrompt:
		if n.Prompt == nil {
			v.add(path+".prompt", "is required for kind \"prompt\"")
			return
		}
		v.promptConfig(path+".prompt", *n.Prompt)
	case KindCreatePR:
		if n.CreatePR == nil {
			v.add(path+".create_pr", "is required for kind \"create_pr\"")
			return
		}
		v.createPRConfig(path+".create_pr", *n.CreatePR)
	case KindCustom:
		if n.Custom == nil {
			v.add(path+".custom", "is required for kind \"custom\"")
			return
		}
		v.customConfig(path+".custom", *n.Custom)
	}
}

func (v *validator) checkExclusiveConfigs(path string, n Node) {
	type block struct {
		kind  NodeKind
		field string
		set   bool
	}

	blocks := []block{
		{KindTrigger, "trigger", n.Trigger != nil},
		{KindSandbox, "sandbox", n.Sandbox != nil},
		{KindPrompt, "prompt", n.Prompt != nil},
		{KindCreatePR, "create_pr", n.CreatePR != nil},
		{KindCustom, "custom", n.Custom != nil},
	}

	for _, b := range blocks {
		if b.set && b.kind != n.Kind {
			v.addf(path+"."+b.field, "not allowed for kind %q", n.Kind)
		}
	}
}

func (v *validator) triggerConfig(path string, cfg TriggerConfig) {
	if !isValidEventType(cfg.Event) {
		v.addf(path+".event", "invalid event type %q", cfg.Event)
	}

	f := cfg.Filter
	if f.DefaultBranchOnly && len(f.Branches) > 0 {
		v.add(path+".filter.branches", "cannot be combined with default_branch_only")
	}

	v.nonEmptyItems(path+".filter.repositories", f.Repositories)
	v.nonEmptyItems(path+".filter.branches", f.Branches)
	v.nonEmptyItems(path+".filter.pipelines", f.Pipelines)

	for i, r := range f.Results {
		if !isKnownResult(r) {
			v.addf(fmt.Sprintf("%s.filter.results[%d]", path, i), "unknown pipeline result %q", r)
		}
	}

	for i, o := range f.Origins {
		if !isKnownOrigin(o) {
			v.addf(fmt.Sprintf("%s.filter.origins[%d]", path, i), "unknown event origin %q", o)
		}
	}
}

func (v *validator) sandboxConfig(path string, cfg SandboxConfig) {
	if cfg.Segment != "" && cfg.Segment != "on_demand" && cfg.Segment != "stable" {
		v.addf(path+".segment", "must be \"on_demand\" or \"stable\", got %q", cfg.Segment)
	}

	if cfg.TTLMinutes < 0 {
		v.add(path+".ttl_minutes", "must not be negative")
	}

	if cfg.Segment == "stable" && cfg.TTLMinutes > 0 {
		v.add(path+".ttl_minutes", "is forbidden for stable sandboxes")
	}

	if strings.TrimSpace(cfg.Image) == "" && strings.TrimSpace(cfg.Profile) == "" {
		v.add(path, "must set image or profile")
	}

	v.optionalToken(path+".vendor", cfg.Vendor)
	v.optionalPrintable(path+".image", cfg.Image)
	v.optionalPrintable(path+".profile", cfg.Profile)
	v.optionalPrintable(path+".region", cfg.Region)

	for key, val := range cfg.Labels {
		if !isValidLabelKey(key) {
			v.addf(path+".labels", "invalid label key %q", key)
		}
		if !isPrintable(val) {
			v.addf(path+".labels."+key, "label value must be printable")
		}
	}
}

func (v *validator) promptConfig(path string, cfg PromptConfig) {
	if strings.TrimSpace(cfg.Prompt) == "" {
		v.add(path+".prompt", "is required")
	}

	if cfg.PolicyMode != "" && cfg.PolicyMode != "read_only" && cfg.PolicyMode != "edit" && cfg.PolicyMode != "full" {
		v.addf(path+".policy_mode", "must be \"read_only\", \"edit\" or \"full\", got %q", cfg.PolicyMode)
	}

	if cfg.Model != "" && !isValidModelName(cfg.Model) {
		v.addf(path+".model", "invalid model name %q", cfg.Model)
	}

	v.optionalToken(path+".client", cfg.Client)
	v.optionalToken(path+".effort", cfg.Effort)

	if cfg.TimeoutMinutes < 0 {
		v.add(path+".timeout_minutes", "must not be negative")
	}

	if cfg.MaxSubagents < 0 {
		v.add(path+".max_subagents", "must not be negative")
	}
}

func (v *validator) createPRConfig(path string, cfg CreatePRConfig) {
	if cfg.BranchPrefix != "" && !isValidBranchPrefix(cfg.BranchPrefix) {
		v.addf(path+".branch_prefix", "invalid git branch prefix %q", cfg.BranchPrefix)
	}

	if cfg.TargetBranch != "" && !isValidBranchName(cfg.TargetBranch) {
		v.addf(path+".target_branch", "invalid git branch name %q", cfg.TargetBranch)
	}
}

func (v *validator) customConfig(path string, cfg CustomConfig) {
	if !isValidEventType(cfg.Type) {
		v.addf(path+".type", "invalid custom node type %q", cfg.Type)
	}

	if cfg.Capability != "" && !isValidCapability(cfg.Capability) {
		v.addf(path+".capability", "invalid capability reference %q", cfg.Capability)
	}
}

func (v *validator) nonEmptyItems(path string, items []string) {
	for i, item := range items {
		if strings.TrimSpace(item) == "" || strings.TrimSpace(item) != item || !isPrintable(item) {
			v.addf(fmt.Sprintf("%s[%d]", path, i), "must be non-empty trimmed text")
		}
	}
}

func (v *validator) optionalToken(path, s string) {
	if s == "" {
		return
	}
	if !isValidEventType(s) {
		v.addf(path, "invalid identifier %q", s)
	}
}

func (v *validator) optionalPrintable(path, s string) {
	if s == "" {
		return
	}
	if strings.TrimSpace(s) != s || !isPrintable(s) {
		v.add(path, "must be trimmed printable text")
	}
}

func isValidID(s string) bool {
	if len(s) == 0 || len(s) > maxIDLen {
		return false
	}
	for i, r := range s {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '-' && r != '_' {
			return false
		}
	}

	return true
}

func isValidEventType(s string) bool {
	if len(s) == 0 || len(s) > maxEventTypeLen {
		return false
	}
	for i, r := range s {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '.' && r != '-' && r != '_' {
			return false
		}
	}

	return true
}

func isValidCapability(c Capability) bool {
	tool, capName, ok := strings.Cut(string(c), ".")
	return ok && isValidID(tool) && isValidEventType(capName)
}

func isValidLabelKey(s string) bool {
	if len(s) == 0 || len(s) > maxIDLen {
		return false
	}
	for i, r := range s {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '.' && r != '-' && r != '_' && r != '/' {
			return false
		}
	}

	return true
}

func isValidModelName(s string) bool {
	if len(s) > maxModelLen || strings.HasPrefix(s, "-") {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

func isValidBranchPrefix(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "-") || strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}
	return !strings.ContainsFunc(s, isBadGitRefRune)
}

func isValidBranchName(s string) bool {
	if !isValidBranchPrefix(s) {
		return false
	}
	return !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock")
}

func isBadGitRefRune(r rune) bool {
	if r <= ' ' || r == 0x7f {
		return true
	}
	return strings.ContainsRune("~^:?*[\\", r)
}

func isPrintable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func isKnownResult(r string) bool {
	switch r {
	case "success", "failure", "cancelled", "skipped", "neutral":
		return true
	default:
		return false
	}
}

func isKnownOrigin(o string) bool {
	switch o {
	case "webhook", "poll", "published":
		return true
	default:
		return false
	}
}
