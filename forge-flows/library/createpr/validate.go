package createpr

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/gitref"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const sha1HexLen = 40

type resolvedRequest struct {
	connection    string
	repo          string
	baseCommit    string
	fixHeadCommit string
	fixBranch     string
	targetBranch  string
	triggerBranch string
	sourceBranch  string
	workDir       string
}

func validateOptions(opts Options) error {
	if opts.Sources == nil {
		return fmt.Errorf("%w: source provider is required", ErrInvalid)
	}
	if opts.Extractor == nil {
		return fmt.Errorf("%w: change extractor is required", ErrInvalid)
	}
	if opts.Author != (code.Signature{}) {
		if err := checkSignature("author", opts.Author); err != nil {
			return err
		}
	}
	if opts.Committer != (code.Signature{}) {
		if err := checkSignature("committer", opts.Committer); err != nil {
			return err
		}
	}
	if opts.DefaultBranchPrefix != "" && !gitref.IsValidBranchPrefix(opts.DefaultBranchPrefix) {
		return fmt.Errorf("%w: invalid default branch prefix %q", ErrInvalid, opts.DefaultBranchPrefix)
	}
	if opts.MaxWriteBytes < 0 || opts.MaxDescriptionBytes < 0 {
		return fmt.Errorf("%w: size limits must not be negative", ErrInvalid)
	}

	return nil
}

func checkSignature(what string, sig code.Signature) error {
	for _, v := range []string{sig.Name, sig.Email} {
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "<>\n\r\x00") {
			return fmt.Errorf("%w: %s name and email must be set without <, > or newlines", ErrInvalid, what)
		}
	}

	return nil
}

func validatePromptStatus(req *stage.CreatePRRequest, status prompt.Status) error {
	if status.State != prompt.StateSucceeded {
		return fmt.Errorf("%w: prompt tree state is %q (%s)", ErrFixNotReady, status.State, strings.TrimSpace(status.Reason))
	}
	if status.Err != nil {
		return fmt.Errorf("%w: prompt tree reported error: %w", ErrFixNotReady, status.Err)
	}
	if status.Fix == nil {
		return fmt.Errorf("%w: prompt tree succeeded without a fix result", ErrFixNotReady)
	}

	if isZeroFix(req.Fix) {
		req.Fix = *status.Fix
		return nil
	}

	return verifyFixMatchesPrompt(req.Fix, *status.Fix)
}

func isZeroFix(f stage.FixResult) bool {
	return f.SandboxID == "" && f.Summary == "" && f.Branch == "" && f.HeadCommit == "" &&
		f.BaseCommit == "" && f.AgentID == "" && len(f.ChangedFiles) == 0 && len(f.Evidence) == 0
}

func verifyFixMatchesPrompt(got, want stage.FixResult) error {
	if got.SandboxID != want.SandboxID {
		return fmt.Errorf("%w: fix sandbox %q does not match prompt fix sandbox %q", ErrMismatch, got.SandboxID, want.SandboxID)
	}
	if want.AgentID != "" && got.AgentID != "" && got.AgentID != want.AgentID {
		return fmt.Errorf("%w: fix agent %q does not match prompt agent %q", ErrMismatch, got.AgentID, want.AgentID)
	}
	if !strings.EqualFold(strings.TrimSpace(got.HeadCommit), strings.TrimSpace(want.HeadCommit)) {
		return fmt.Errorf("%w: fix head commit %q does not match prompt fix %q", ErrMismatch, got.HeadCommit, want.HeadCommit)
	}
	if got.Branch != want.Branch {
		return fmt.Errorf("%w: fix branch %q does not match prompt fix branch %q", ErrMismatch, got.Branch, want.Branch)
	}

	return nil
}

func (s *Stage) validateRequest(req stage.CreatePRRequest) (resolvedRequest, error) {
	if err := req.Run.Validate(); err != nil {
		return resolvedRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.NodeID) != req.NodeID {
		return resolvedRequest{}, fmt.Errorf("%w: node id is required", ErrInvalid)
	}
	if isZeroFix(req.Fix) {
		return resolvedRequest{}, fmt.Errorf("%w: fix result is absent", ErrFixNotReady)
	}
	if err := req.Fix.Validate(); err != nil {
		return resolvedRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if req.Trigger == nil {
		return resolvedRequest{}, fmt.Errorf("%w: trigger context is required", ErrInvalid)
	}
	if err := req.Trigger.Validate(); err != nil {
		return resolvedRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	for i, ev := range req.Evidence {
		if err := ev.Validate(); err != nil {
			return resolvedRequest{}, fmt.Errorf("%w: evidence[%d]: %w", ErrInvalid, i, err)
		}
	}

	return s.resolveRequestFields(req)
}

func (s *Stage) resolveRequestFields(req stage.CreatePRRequest) (resolvedRequest, error) {
	conn := strings.TrimSpace(req.Trigger.Connection)
	if conn == "" {
		return resolvedRequest{}, fmt.Errorf("%w: trigger connection is required", ErrInvalid)
	}

	repo, ok := forgerest.CleanPath(req.Trigger.Repository)
	if !ok {
		return resolvedRequest{}, fmt.Errorf("%w: invalid trigger repository %q", ErrInvalid, req.Trigger.Repository)
	}

	baseCommit, fixHead, err := validateCommits(req.Trigger.Commit, req.Fix.BaseCommit, req.Fix.HeadCommit)
	if err != nil {
		return resolvedRequest{}, err
	}

	workDir, err := verifyFixWorkspaceEvidence(req.Fix, fixHead)
	if err != nil {
		return resolvedRequest{}, err
	}

	targetBranch, triggerBranch, err := resolveTargetBranch(req.Config, *req.Trigger)
	if err != nil {
		return resolvedRequest{}, err
	}

	sourceBranch, err := s.resolveSourceBranch(req, targetBranch, triggerBranch)
	if err != nil {
		return resolvedRequest{}, err
	}

	return resolvedRequest{
		connection:    conn,
		repo:          repo,
		baseCommit:    baseCommit,
		fixHeadCommit: fixHead,
		fixBranch:     strings.TrimSpace(req.Fix.Branch),
		targetBranch:  targetBranch,
		triggerBranch: triggerBranch,
		sourceBranch:  sourceBranch,
		workDir:       workDir,
	}, nil
}

func validateCommits(triggerCommit, fixBase, fixHead string) (baseNorm, headNorm string, err error) {
	baseNorm, ok := gitref.NormalizeCommitSHA(strings.TrimSpace(triggerCommit))
	if !ok {
		return "", "", fmt.Errorf("%w: trigger commit %q must be a full commit SHA", ErrInvalid, triggerCommit)
	}

	headNorm, ok = gitref.NormalizeCommitSHA(strings.TrimSpace(fixHead))
	if !ok {
		return "", "", fmt.Errorf("%w: fix head commit %q must be a full commit SHA", ErrInvalid, fixHead)
	}

	if trimmedBase := strings.TrimSpace(fixBase); trimmedBase != "" {
		normFixBase, ok := gitref.NormalizeCommitSHA(trimmedBase)
		if !ok {
			return "", "", fmt.Errorf("%w: fix base commit %q must be a full commit SHA", ErrInvalid, fixBase)
		}
		if normFixBase != baseNorm {
			return "", "", fmt.Errorf("%w: fix base commit %s does not match trigger commit %s", ErrMismatch, normFixBase, baseNorm)
		}
	}

	if headNorm == baseNorm {
		return "", "", fmt.Errorf("%w: fix head commit %s matches base commit", ErrEmptyFix, headNorm)
	}
	if len(baseNorm) != sha1HexLen || len(headNorm) != sha1HexLen {
		return "", "", fmt.Errorf("%w: SHA-256 repositories are not supported by forge-code writes", ErrUnsupported)
	}

	return baseNorm, headNorm, nil
}

func verifyFixWorkspaceEvidence(fix stage.FixResult, headCommit string) (string, error) {
	workDir := ""
	for _, ev := range fix.Evidence {
		if ev.Kind != stage.EvidenceWorkspace {
			continue
		}
		isPrimary := ev.SourcePort == blueprint.PortFix || ev.Title == "Completed workspace fix"
		if isPrimary {
			if err := checkPrimaryWorkspaceEvidence(ev, fix.SandboxID, headCommit); err != nil {
				return "", err
			}
			if ev.Path != "" {
				workDir = ev.Path
			}
		} else if workDir == "" && ev.Path != "" {
			workDir = ev.Path
		}
	}

	return workDir, nil
}

func checkPrimaryWorkspaceEvidence(ev stage.Evidence, sandboxID, headCommit string) error {
	if trimmed := strings.TrimSpace(ev.Commit); trimmed != "" {
		norm, ok := gitref.NormalizeCommitSHA(trimmed)
		if !ok || norm != headCommit {
			return fmt.Errorf("%w: workspace evidence commit %q does not match fix head %s", ErrMismatch, ev.Commit, headCommit)
		}
	}

	if firstLine, _, _ := strings.Cut(ev.Summary, "\n"); strings.HasPrefix(firstLine, "sandbox=") {
		for field := range strings.FieldsSeq(firstLine) {
			if id, ok := strings.CutPrefix(field, "sandbox="); ok && id != "" && id != sandboxID {
				return fmt.Errorf("%w: workspace evidence sandbox %q does not match fix sandbox %q", ErrMismatch, id, sandboxID)
			}
		}
	}

	return nil
}

func resolveTargetBranch(cfg blueprint.CreatePRConfig, trig stage.TriggerContext) (target, triggerBranch string, err error) {
	triggerBranch = strings.TrimSpace(trig.Branch)
	if triggerBranch != "" && !gitref.IsValidBranchName(triggerBranch) {
		return "", "", fmt.Errorf("%w: invalid trigger branch %q", ErrInvalid, trig.Branch)
	}

	target = strings.TrimSpace(cfg.TargetBranch)
	if target == "" {
		target = triggerBranch
	}
	if target == "" {
		return "", "", fmt.Errorf("%w: target branch is required when trigger branch is empty", ErrInvalid)
	}
	if !gitref.IsValidBranchName(target) {
		return "", "", fmt.Errorf("%w: invalid target branch %q", ErrInvalid, target)
	}

	return target, triggerBranch, nil
}

func (s *Stage) resolveSourceBranch(req stage.CreatePRRequest, targetBranch, triggerBranch string) (string, error) {
	prefix := strings.TrimSpace(req.Config.BranchPrefix)
	if prefix != "" && !gitref.IsValidBranchPrefix(prefix) {
		return "", fmt.Errorf("%w: invalid branch prefix %q", ErrInvalid, req.Config.BranchPrefix)
	}
	if prefix == "" {
		prefix = s.defaultBranchPrefix
	}

	fixBranch := strings.TrimSpace(req.Fix.Branch)
	var candidate string
	if prefix != "" {
		normPrefix := normalizeBranchPrefix(prefix)
		if strings.HasPrefix(fixBranch, normPrefix) && gitref.IsValidBranchName(fixBranch) {
			candidate = fixBranch
		} else {
			candidate = normPrefix + gitref.SanitizeSlug(req.Run.ID, "run") + "-" + gitref.SanitizeSlug(req.NodeID, "pr")
		}
	} else {
		candidate = fixBranch
	}

	if !gitref.IsValidBranchName(candidate) {
		return "", fmt.Errorf("%w: invalid source branch %q", ErrInvalid, candidate)
	}
	if candidate == targetBranch {
		return "", fmt.Errorf("%w: source branch %q must differ from target branch", ErrInvalid, candidate)
	}
	if triggerBranch != "" && candidate == triggerBranch {
		return "", fmt.Errorf("%w: source branch %q must differ from trigger branch", ErrInvalid, candidate)
	}

	return candidate, nil
}

func normalizeBranchPrefix(prefix string) string {
	if !strings.HasSuffix(prefix, "/") && !strings.HasSuffix(prefix, "-") {
		return prefix + "/"
	}

	return prefix
}

func validateExtractedFix(res resolvedRequest, fix stage.FixResult, ext ExtractedFix, maxWriteBytes int64) error {
	if err := checkExtractedIdentity(res, ext); err != nil {
		return err
	}
	if ext.PublishedOnForge {
		if len(ext.Changes) > 0 {
			return fmt.Errorf("%w: extracted fix cannot set both PublishedOnForge and Changes", ErrInvalid)
		}
		return nil
	}
	if len(ext.Changes) == 0 {
		return fmt.Errorf("%w: extracted fix contains no repository changes", ErrEmptyFix)
	}

	paths, err := validateFileChanges(ext.Changes, maxWriteBytes)
	if err != nil {
		return err
	}

	return checkChangedFilesMatch(fix.ChangedFiles, paths)
}

func checkExtractedIdentity(res resolvedRequest, ext ExtractedFix) error {
	if trimmed := strings.TrimSpace(ext.Repository); trimmed != "" {
		clean, ok := forgerest.CleanPath(trimmed)
		if !ok || !strings.EqualFold(clean, res.repo) {
			return fmt.Errorf("%w: extracted repository %q does not match trigger repository %q", ErrMismatch, ext.Repository, res.repo)
		}
	}
	if trimmed := strings.TrimSpace(ext.BaseCommit); trimmed != "" {
		norm, ok := gitref.NormalizeCommitSHA(trimmed)
		if !ok || norm != res.baseCommit {
			return fmt.Errorf("%w: extracted base commit %q does not match verified base %s", ErrMismatch, ext.BaseCommit, res.baseCommit)
		}
	}
	if trimmed := strings.TrimSpace(ext.HeadCommit); trimmed != "" {
		norm, ok := gitref.NormalizeCommitSHA(trimmed)
		if !ok || norm != res.fixHeadCommit {
			return fmt.Errorf("%w: extracted head commit %q does not match fix head %s", ErrMismatch, ext.HeadCommit, res.fixHeadCommit)
		}
	}
	if ext.Author != (code.Signature{}) {
		if err := checkSignature("extracted author", ext.Author); err != nil {
			return err
		}
	}

	return nil
}

func validateFileChanges(changesList []code.FileChange, maxWriteBytes int64) ([]string, error) {
	seen := make(map[string]bool, len(changesList))
	paths := make([]string, 0, len(changesList))
	var totalBytes int64

	for _, ch := range changesList {
		if err := validateChangePath(ch.Path); err != nil {
			return nil, err
		}
		if seen[ch.Path] {
			return nil, fmt.Errorf("%w: duplicate change path %q", ErrInvalid, ch.Path)
		}
		seen[ch.Path] = true
		paths = append(paths, ch.Path)

		if err := validateSingleChange(ch); err != nil {
			return nil, err
		}
		if !ch.Delete {
			totalBytes += int64(len(ch.Content))
			if totalBytes > maxWriteBytes {
				return nil, fmt.Errorf("%w: extracted fix content exceeds %d bytes", ErrTooLarge, maxWriteBytes)
			}
		}
	}

	slices.Sort(paths)
	return paths, nil
}

func validateChangePath(p string) error {
	if p == "" || len(p) > 4096 || !utf8.ValidString(p) {
		return fmt.Errorf("%w: invalid change path %q", ErrInvalid, p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: control character in change path %q", ErrInvalid, p)
		}
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(strings.TrimRight(seg, ". "), ".git") {
			return fmt.Errorf("%w: unsafe segment %q in change path %q", ErrInvalid, seg, p)
		}
	}

	return nil
}

func validateSingleChange(ch code.FileChange) error {
	switch {
	case ch.Delete:
		if ch.Mode != 0 || ch.Content != nil || ch.Submodule != "" {
			return fmt.Errorf("%w: delete change for %q cannot include mode, content or submodule", ErrInvalid, ch.Path)
		}
	case ch.Mode == code.ModeSubmodule:
		if ch.Content != nil || !ch.Submodule.Valid() || len(ch.Submodule) != sha1HexLen {
			return fmt.Errorf("%w: submodule change for %q requires a SHA-1 commit OID", ErrInvalid, ch.Path)
		}
	case ch.Submodule != "":
		return fmt.Errorf("%w: change for %q sets submodule without ModeSubmodule", ErrInvalid, ch.Path)
	case ch.Mode != 0 && ch.Mode != code.ModeFile && ch.Mode != code.ModeExec && ch.Mode != code.ModeSymlink:
		return fmt.Errorf("%w: unsupported file mode %s for %q", ErrInvalid, ch.Mode, ch.Path)
	}

	return nil
}

func checkChangedFilesMatch(declared, actual []string) error {
	if len(declared) == 0 {
		return nil
	}

	want := make([]string, 0, len(declared))
	for _, p := range declared {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return fmt.Errorf("%w: empty entry in fix changed_files", ErrInvalid)
		}
		want = append(want, trimmed)
	}
	slices.Sort(want)
	want = slices.Compact(want)

	got := slices.Clone(actual)
	slices.Sort(got)
	got = slices.Compact(got)

	if !slices.Equal(want, got) {
		return fmt.Errorf("%w: extracted files %v do not match fix changed_files %v", ErrMismatch, got, want)
	}

	return nil
}
