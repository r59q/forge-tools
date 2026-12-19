package prompt

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/gitref"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type resolvedSpec struct {
	client           string
	model            string
	effort           string
	policy           adapter.Policy
	allowedModels    []agent.Model
	timeout          time.Duration
	waitForSubagents bool
	baseCommit       string
	workDir          string
}

func validateOptions(opts Options) error {
	if opts.Agents == nil && opts.Binder == nil {
		return fmt.Errorf("%w: either Agents or Binder is required", ErrInvalid)
	}
	if opts.DefaultPolicyMode != "" {
		if err := (adapter.Policy{Mode: opts.DefaultPolicyMode}).Check(); err != nil {
			return fmt.Errorf("%w: default policy mode: %w", ErrInvalid, err)
		}
	}
	if opts.DefaultClient != "" && !isValidToken(opts.DefaultClient) {
		return fmt.Errorf("%w: invalid default client %q", ErrInvalid, opts.DefaultClient)
	}
	if opts.DefaultModel != "" {
		if err := adapter.CheckModel(opts.DefaultModel); err != nil {
			return fmt.Errorf("%w: default model: %w", ErrInvalid, err)
		}
	}
	if opts.DefaultEffort != "" && !isValidToken(opts.DefaultEffort) {
		return fmt.Errorf("%w: invalid default effort %q", ErrInvalid, opts.DefaultEffort)
	}
	if opts.TurnTimeout < 0 || opts.PollInterval < 0 || opts.StopTimeout < 0 {
		return fmt.Errorf("%w: durations must not be negative", ErrInvalid)
	}
	if opts.MaxPromptBytes < 0 || opts.MaxPromptBytes > agent.DefaultMaxEventBytes {
		return fmt.Errorf("%w: max prompt bytes must be between 0 and %d", ErrInvalid, agent.DefaultMaxEventBytes)
	}
	if opts.BranchPrefix != "" && !isValidBranchPrefix(opts.BranchPrefix) {
		return fmt.Errorf("%w: invalid branch prefix %q", ErrInvalid, opts.BranchPrefix)
	}

	return nil
}

func (s *Stage) validateRequest(req stage.PromptRequest) (resolvedSpec, error) {
	if err := req.Run.Validate(); err != nil {
		return resolvedSpec{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.NodeID) != req.NodeID {
		return resolvedSpec{}, fmt.Errorf("%w: node id is required", ErrInvalid)
	}
	if err := req.Sandbox.Validate(); err != nil {
		return resolvedSpec{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	workDir, baseCommit, err := validateSandboxHandle(req.Sandbox)
	if err != nil {
		return resolvedSpec{}, err
	}
	if err := validateTriggerAndInputs(req, baseCommit); err != nil {
		return resolvedSpec{}, err
	}

	spec, err := s.resolveAgentSettings(req.Config)
	if err != nil {
		return resolvedSpec{}, err
	}
	spec.baseCommit = baseCommit
	spec.workDir = workDir

	return spec, nil
}

func validateSandboxHandle(sbx stage.SandboxRef) (workDir, baseCommit string, err error) {
	workDir = strings.TrimSpace(sbx.WorkDir)
	if workDir == "" || workDir != sbx.WorkDir || !isSafeWorkDir(workDir) {
		return "", "", fmt.Errorf("%w: sandbox work_dir %q must be a clean non-empty path", ErrInvalid, sbx.WorkDir)
	}
	if sbx.BaseCommit != "" {
		norm, ok := normalizeCommitSHA(strings.TrimSpace(sbx.BaseCommit))
		if !ok {
			return "", "", fmt.Errorf("%w: sandbox base_commit %q must be a 40- or 64-character hex SHA", ErrInvalid, sbx.BaseCommit)
		}
		baseCommit = norm
	}

	return workDir, baseCommit, nil
}

func validateTriggerAndInputs(req stage.PromptRequest, sandboxCommit string) error {
	if err := validateTriggerMatch(req.Sandbox, sandboxCommit, req.Trigger); err != nil {
		return err
	}

	for i, ev := range req.Evidence {
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("%w: evidence[%d]: %w", ErrInvalid, i, err)
		}
	}
	for portName, val := range req.ExtraInputs {
		if strings.TrimSpace(portName) == "" {
			return fmt.Errorf("%w: extra input port name is required", ErrInvalid)
		}
		if err := val.Validate(); err != nil {
			return fmt.Errorf("%w: extra input %q: %w", ErrInvalid, portName, err)
		}
	}

	return nil
}

func validateTriggerMatch(sbx stage.SandboxRef, sandboxCommit string, trig *stage.TriggerContext) error {
	if trig == nil {
		return nil
	}
	if err := trig.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if sbx.Repository != "" && trig.Repository != "" &&
		strings.TrimSpace(sbx.Repository) != strings.TrimSpace(trig.Repository) {
		return fmt.Errorf("%w: sandbox repository %q does not match trigger repository %q",
			ErrInvalid, sbx.Repository, trig.Repository)
	}
	if sandboxCommit == "" || strings.TrimSpace(trig.Commit) == "" {
		return nil
	}

	trigCommit, ok := normalizeCommitSHA(strings.TrimSpace(trig.Commit))
	if !ok || trigCommit != sandboxCommit {
		return fmt.Errorf("%w: sandbox base_commit %q does not match trigger commit %q",
			ErrInvalid, sandboxCommit, trig.Commit)
	}

	return nil
}

func (s *Stage) resolveAgentSettings(cfg blueprint.PromptConfig) (resolvedSpec, error) {
	if strings.TrimSpace(cfg.Prompt) == "" {
		return resolvedSpec{}, fmt.Errorf("%w: prompt text is required", ErrInvalid)
	}
	if cfg.TimeoutMinutes < 0 {
		return resolvedSpec{}, fmt.Errorf("%w: timeout_minutes must not be negative", ErrInvalid)
	}
	if cfg.MaxSubagents < 0 {
		return resolvedSpec{}, fmt.Errorf("%w: max_subagents must not be negative", ErrInvalid)
	}

	client := firstNonEmpty(strings.TrimSpace(cfg.Client), s.defaultClient)
	if client == "" || !isValidToken(client) {
		return resolvedSpec{}, fmt.Errorf("%w: agent client is required", ErrInvalid)
	}

	model := firstNonEmpty(strings.TrimSpace(cfg.Model), s.defaultModel)
	if model != "" {
		if err := adapter.CheckModel(model); err != nil {
			return resolvedSpec{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}

	effort := firstNonEmpty(strings.TrimSpace(cfg.Effort), s.defaultEffort)
	if effort != "" && !isValidToken(effort) {
		return resolvedSpec{}, fmt.Errorf("%w: invalid effort %q", ErrInvalid, effort)
	}

	mode := firstNonEmpty(strings.TrimSpace(cfg.PolicyMode), s.defaultPolicyMode)
	if mode == "" {
		mode = adapter.ModeReadOnly
	}
	policy := adapter.Policy{Mode: mode, Ask: s.policyAsk}
	if err := policy.Check(); err != nil {
		return resolvedSpec{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	timeout := s.defaultTimeout
	if cfg.TimeoutMinutes > 0 {
		timeout = time.Duration(cfg.TimeoutMinutes) * time.Minute
	}

	return resolvedSpec{
		client:           client,
		model:            model,
		effort:           effort,
		policy:           policy,
		allowedModels:    slices.Clone(s.allowedModels),
		timeout:          timeout,
		waitForSubagents: cfg.WaitsForSubagents(),
	}, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func normalizeCommitSHA(s string) (string, bool) {
	return gitref.NormalizeCommitSHA(s)
}

func isSafeWorkDir(p string) bool {
	if p == "" || strings.ContainsAny(p, "\x00\r\n") || !isPrintable(p) {
		return false
	}
	if strings.HasPrefix(p, "-") {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	return cleaned != "." && cleaned != ".." && !strings.HasPrefix(cleaned, "../") && !strings.Contains(cleaned, "/../")
}

func isValidToken(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, " \t\x00\r\n") && isPrintable(s)
}

func isPrintable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func isValidBranchPrefix(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "-") || strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
	})
}

func isValidBranchName(s string) bool {
	return isValidBranchPrefix(s) && !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock")
}

func defaultFixBranch(prefix string, run stage.Run, nodeID string) string {
	if prefix == "" {
		prefix = DefaultBranchPrefix
	}
	if !strings.HasSuffix(prefix, "/") && !strings.HasSuffix(prefix, "-") {
		prefix += "/"
	}
	return prefix + gitref.SanitizeSlug(run.ID, "fix") + "-" + gitref.SanitizeSlug(nodeID, "fix")
}
