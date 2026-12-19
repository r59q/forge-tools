package prompt

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const (
	gitWaitDelay         = 5 * time.Second
	maxDiffStatBytes     = 4096
	maxStderrSnippetSize = 512

	markerBranch    = "FORGE_FLOWS_BRANCH="
	markerHead      = "FORGE_FLOWS_HEAD="
	markerFile      = "FORGE_FLOWS_FILE="
	markerStatBegin = "FORGE_FLOWS_STAT_BEGIN"
	markerStatEnd   = "FORGE_FLOWS_STAT_END"
)

const inspectWorkloadScript = `set -eu
workdir=$1
base_commit=$2
base_branch=$3
fix_branch=$4
commit_msg=$5

export GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_TERMINAL_PROMPT=0
export GIT_OPTIONAL_LOCKS=0

git_safe() {
	git -C "$workdir" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c maintenance.auto=false -c gc.auto=0 "$@"
}

git_safe rev-parse --is-inside-work-tree >/dev/null
head_before=$(git_safe rev-parse --verify HEAD)

if [ -n "$base_commit" ]; then
	git_safe merge-base --is-ancestor "$base_commit" "$head_before"
fi

cur_branch=$(git_safe symbolic-ref --quiet --short HEAD 2>/dev/null || true)
status_out=$(git_safe status --porcelain)

if [ -n "$status_out" ]; then
	if [ -z "$cur_branch" ] || [ "$cur_branch" = "$base_branch" ]; then
		git_safe checkout -q -B "$fix_branch"
		cur_branch="$fix_branch"
	fi
	git_safe add -A
	git_safe -c user.name=forge-flows -c user.email=forge-flows@local -c commit.gpgsign=false commit -q -m "$commit_msg"
fi

head_after=$(git_safe rev-parse --verify HEAD)
if [ -n "$base_commit" ] && [ "$head_after" = "$base_commit" ]; then
	echo "no changes relative to base commit" >&2
	exit 42
fi

if [ -z "$cur_branch" ] || [ "$cur_branch" = "$base_branch" ]; then
	git_safe checkout -q -B "$fix_branch" HEAD
	cur_branch="$fix_branch"
fi

printf 'FORGE_FLOWS_BRANCH=%s\nFORGE_FLOWS_HEAD=%s\n' "$cur_branch" "$head_after"
if [ -n "$base_commit" ]; then
	git_safe diff --name-only "$base_commit..$head_after" | while IFS= read -r f; do
		[ -n "$f" ] && printf 'FORGE_FLOWS_FILE=%s\n' "$f"
	done
	printf 'FORGE_FLOWS_STAT_BEGIN\n'
	git_safe diff --stat "$base_commit..$head_after"
	printf 'FORGE_FLOWS_STAT_END\n'
else
	git_safe diff-tree --no-commit-id --name-only -r --root "$head_after" | while IFS= read -r f; do
		[ -n "$f" ] && printf 'FORGE_FLOWS_FILE=%s\n' "$f"
	done
fi`

// LocalGitInspector verifies and captures completed fixes in a host-accessible
// Git sandbox workspace without running repository hooks or accessing remotes.
type LocalGitInspector struct {
	branchPrefix string
}

// NewLocalGitInspector creates a LocalGitInspector using branchPrefix (or
// DefaultBranchPrefix when empty) for local fix branches created when an agent
// edits or commits on detached HEAD or on the base branch.
func NewLocalGitInspector(branchPrefix string) *LocalGitInspector {
	if branchPrefix == "" {
		branchPrefix = DefaultBranchPrefix
	}
	return &LocalGitInspector{branchPrefix: branchPrefix}
}

// Inspect verifies that req.Sandbox.WorkDir is a Git workspace descended from
// req.Sandbox.BaseCommit, commits any uncommitted agent edits onto a local fix
// branch without invoking repository hooks, and returns the verified FixInspection.
func (l *LocalGitInspector) Inspect(ctx context.Context, req stage.PromptRequest, _ agent.Agent) (FixInspection, error) {
	dir := req.Sandbox.WorkDir
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return FixInspection{}, fmt.Errorf(
			"%w: workspace %q is not accessible locally (use WorkloadGitInspector for remote sandboxes)",
			ErrFixInvalid, dir,
		)
	}

	if _, err := runLocalGit(ctx, dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return FixInspection{}, fmt.Errorf("%w: workspace %q is not a git repository: %w", ErrFixInvalid, dir, err)
	}

	headBefore, err := readLocalHead(ctx, dir)
	if err != nil {
		return FixInspection{}, err
	}

	baseCommit := strings.TrimSpace(req.Sandbox.BaseCommit)
	if baseCommit != "" {
		if norm, ok := normalizeCommitSHA(baseCommit); ok {
			baseCommit = norm
		}
		if _, err := runLocalGit(ctx, dir, "merge-base", "--is-ancestor", baseCommit, headBefore); err != nil {
			return FixInspection{}, fmt.Errorf("%w: workspace HEAD %s is not descended from sandbox base commit %s",
				ErrFixInvalid, headBefore, baseCommit)
		}
	}

	branch, headAfter, err := l.ensureCommittedBranch(ctx, dir, req, baseCommit)
	if err != nil {
		return FixInspection{}, err
	}

	files, stat, err := readLocalDiff(ctx, dir, baseCommit, headAfter)
	if err != nil {
		return FixInspection{}, err
	}

	return buildGitInspection(req, branch, baseCommit, headAfter, files, stat), nil
}

func (l *LocalGitInspector) ensureCommittedBranch(
	ctx context.Context,
	dir string,
	req stage.PromptRequest,
	baseCommit string,
) (branch, headAfter string, err error) {
	fixBranch := defaultFixBranch(l.branchPrefix, req.Run, req.NodeID)
	curBranch := currentLocalBranch(ctx, dir)
	statusOut, err := runLocalGit(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", "", fmt.Errorf("%w: git status failed: %w", ErrFixInvalid, err)
	}

	if strings.TrimSpace(statusOut) != "" {
		curBranch, err = commitLocalEdits(ctx, dir, req, curBranch, fixBranch)
		if err != nil {
			return "", "", err
		}
	}

	headAfter, err = readLocalHead(ctx, dir)
	if err != nil {
		return "", "", err
	}
	if baseCommit != "" && headAfter == baseCommit {
		return "", "", fmt.Errorf("%w: agent completed without modifying workspace relative to %s", ErrFixInvalid, baseCommit)
	}

	if curBranch == "" || curBranch == req.Sandbox.BaseBranch {
		if _, err := runLocalGit(ctx, dir, "checkout", "-q", "-B", fixBranch, "HEAD"); err != nil {
			return "", "", fmt.Errorf("%w: pin fix branch %q: %w", ErrFixInvalid, fixBranch, err)
		}
		curBranch = fixBranch
	}

	return curBranch, headAfter, nil
}

func commitLocalEdits(ctx context.Context, dir string, req stage.PromptRequest, curBranch, fixBranch string) (string, error) {
	if curBranch == "" || curBranch == req.Sandbox.BaseBranch {
		if _, err := runLocalGit(ctx, dir, "checkout", "-q", "-B", fixBranch); err != nil {
			return "", fmt.Errorf("%w: create fix branch %q: %w", ErrFixInvalid, fixBranch, err)
		}
		curBranch = fixBranch
	}
	if _, err := runLocalGit(ctx, dir, "add", "-A"); err != nil {
		return "", fmt.Errorf("%w: stage workspace edits: %w", ErrFixInvalid, err)
	}

	commitMsg := fmt.Sprintf("forge-flows: apply fix for run %s (%s)", req.Run.ID, req.NodeID)
	if _, err := runLocalGit(
		ctx, dir,
		"-c", "user.name=forge-flows",
		"-c", "user.email=forge-flows@local",
		"-c", "commit.gpgsign=false",
		"commit", "-q", "-m", commitMsg,
	); err != nil {
		return "", fmt.Errorf("%w: commit workspace edits: %w", ErrFixInvalid, err)
	}

	return curBranch, nil
}

// WorkloadGitInspector verifies and captures completed fixes inside a remote
// forge-environments sandbox via WorkloadBroker.RunWorkload.
type WorkloadGitInspector struct {
	broker       WorkloadBroker
	branchPrefix string
}

// NewWorkloadGitInspector creates a WorkloadGitInspector backed by broker.
func NewWorkloadGitInspector(broker WorkloadBroker, branchPrefix string) (*WorkloadGitInspector, error) {
	if broker == nil {
		return nil, fmt.Errorf("%w: workload broker is required", ErrInvalid)
	}
	if branchPrefix == "" {
		branchPrefix = DefaultBranchPrefix
	}
	return &WorkloadGitInspector{broker: broker, branchPrefix: branchPrefix}, nil
}

// Inspect runs the Git verification and local-branch capture workload inside
// req.Sandbox.ID at req.Sandbox.WorkDir and returns the verified FixInspection.
func (w *WorkloadGitInspector) Inspect(ctx context.Context, req stage.PromptRequest, _ agent.Agent) (FixInspection, error) {
	baseCommit := strings.TrimSpace(req.Sandbox.BaseCommit)
	if baseCommit != "" {
		if norm, ok := normalizeCommitSHA(baseCommit); ok {
			baseCommit = norm
		}
	}

	fixBranch := defaultFixBranch(w.branchPrefix, req.Run, req.NodeID)
	commitMsg := fmt.Sprintf("forge-flows: apply fix for run %s (%s)", req.Run.ID, req.NodeID)

	res, err := w.broker.RunWorkload(ctx, req.Sandbox.ID, environments.WorkloadInput{
		Command: []string{
			"sh", "-c", inspectWorkloadScript, "forge-flows-inspect",
			req.Sandbox.WorkDir, baseCommit, req.Sandbox.BaseBranch, fixBranch, commitMsg,
		},
	})
	if err != nil {
		return FixInspection{}, fmt.Errorf("%w: inspect sandbox workload failed: %w", ErrFixInvalid, err)
	}
	if res.ExitCode != 0 {
		return FixInspection{}, fmt.Errorf("%w: sandbox workspace inspection exited with status %d: %s",
			ErrFixInvalid, res.ExitCode, trimSnippet(res.Stderr))
	}

	branch, head, files, stat := parseWorkloadMarkers(string(res.Stdout))
	if branch == "" || head == "" {
		return FixInspection{}, fmt.Errorf("%w: sandbox inspection did not report branch and HEAD", ErrFixInvalid)
	}
	normHead, ok := normalizeCommitSHA(head)
	if !ok {
		return FixInspection{}, fmt.Errorf("%w: sandbox inspection reported invalid HEAD %q", ErrFixInvalid, head)
	}

	return buildGitInspection(req, branch, baseCommit, normHead, files, stat), nil
}

func buildGitInspection(
	req stage.PromptRequest,
	branch, baseCommit, headCommit string,
	files []string,
	diffStat string,
) FixInspection {
	slices.Sort(files)
	files = slices.Compact(files)

	statText := strings.TrimSpace(diffStat)
	truncated := false
	if len(statText) > maxDiffStatBytes {
		statText = truncateUTF8(statText, maxDiffStatBytes)
		truncated = true
	}

	var summary strings.Builder
	fmt.Fprintf(&summary, "sandbox=%s branch=%s head=%s", req.Sandbox.ID, branch, headCommit)
	if baseCommit != "" {
		fmt.Fprintf(&summary, " base=%s", baseCommit)
	}
	if statText != "" {
		summary.WriteByte('\n')
		summary.WriteString(statText)
	}

	return FixInspection{
		Branch:       branch,
		BaseCommit:   baseCommit,
		HeadCommit:   headCommit,
		ChangedFiles: files,
		Evidence: []stage.Evidence{{
			Kind:       stage.EvidenceWorkspace,
			Title:      "Completed workspace fix",
			SourceNode: req.NodeID,
			SourcePort: blueprint.PortFix,
			Commit:     headCommit,
			Path:       req.Sandbox.WorkDir,
			Summary:    summary.String(),
			Truncated:  truncated,
		}},
	}
}

func readLocalHead(ctx context.Context, dir string) (string, error) {
	raw, err := runLocalGit(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fmt.Errorf("%w: read workspace HEAD: %w", ErrFixInvalid, err)
	}
	head, ok := normalizeCommitSHA(strings.TrimSpace(raw))
	if !ok {
		return "", fmt.Errorf("%w: invalid workspace HEAD %q", ErrFixInvalid, strings.TrimSpace(raw))
	}
	return head, nil
}

func currentLocalBranch(ctx context.Context, dir string) string {
	out, err := runLocalGit(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func readLocalDiff(ctx context.Context, dir, baseCommit, headCommit string) (files []string, stat string, err error) {
	var rawFiles string
	if baseCommit != "" {
		diffRange := baseCommit + ".." + headCommit
		rawFiles, err = runLocalGit(ctx, dir, "diff", "--name-only", diffRange)
		if err != nil {
			return nil, "", fmt.Errorf("%w: diff changed files: %w", ErrFixInvalid, err)
		}
		stat, _ = runLocalGit(ctx, dir, "diff", "--stat", diffRange)
	} else {
		rawFiles, err = runLocalGit(ctx, dir, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", headCommit)
		if err != nil {
			return nil, "", fmt.Errorf("%w: read commit files: %w", ErrFixInvalid, err)
		}
	}

	for line := range strings.SplitSeq(rawFiles, "\n") {
		if f := strings.TrimSpace(line); f != "" {
			files = append(files, f)
		}
	}

	return files, stat, nil
}

func parseWorkloadMarkers(stdout string) (branch, head string, files []string, stat string) {
	var statLines []string
	inStat := false

	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == markerStatBegin {
			inStat = true
			continue
		}
		if line == markerStatEnd {
			inStat = false
			continue
		}
		if inStat {
			statLines = append(statLines, line)
			continue
		}

		switch {
		case strings.HasPrefix(line, markerBranch):
			branch = strings.TrimSpace(strings.TrimPrefix(line, markerBranch))
		case strings.HasPrefix(line, markerHead):
			head = strings.TrimSpace(strings.TrimPrefix(line, markerHead))
		case strings.HasPrefix(line, markerFile):
			if f := strings.TrimSpace(strings.TrimPrefix(line, markerFile)); f != "" {
				files = append(files, f)
			}
		}
	}

	return branch, head, files, strings.Join(statLines, "\n")
}

func runLocalGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "maintenance.auto=false",
		"-c", "gc.auto=0",
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...) //nolint:gosec // fixed git binary with validated arguments.
	cmd.WaitDelay = gitWaitDelay
	cmd.Dir = dir
	cmd.Env = isolatedGitEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		msg := trimSnippet(stderr.Bytes())
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, msg)
	}

	return stdout.String(), nil
}

func isolatedGitEnv() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			env = append(env, entry)
		}
	}

	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
	)
}

func trimSnippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > maxStderrSnippetSize {
		return s[:maxStderrSnippetSize] + "..."
	}
	return s
}
