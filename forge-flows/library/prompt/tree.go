package prompt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const treeTimeBudgetPhrase = "tree time budget exhausted"

func (e *Execution) evaluateLocked(ctx context.Context, root agent.Agent, tree []agent.Agent) (Status, error) {
	treeSize, subagentCount, busyDesc, waitingInputDesc := summarizeTree(root, tree)
	base := Status{
		AgentID:       root.ID,
		SessionID:     root.Session,
		TreeSize:      treeSize,
		SubagentCount: subagentCount,
	}

	switch root.State {
	case agent.StateStopped:
		return e.settleCancelledLocked(ctx, base, "agent tree stopped"), nil
	case agent.StateFailed:
		return e.settleRootFailedLocked(ctx, base, root), nil
	case agent.StateCreated:
		base.State, base.Reason = StatePending, "agent created"
		return base, nil
	case agent.StateRunning:
		base.State, base.Reason = StatePending, "agent running"
		return base, nil
	case agent.StateWaitingInput:
		base.State, base.Reason = StatePending, "waiting for input"
		return base, nil
	case agent.StateWaitingChildren:
		if root.Turns > e.sawWaitingChildrenTurn {
			e.sawWaitingChildrenTurn = root.Turns
		}
		base.State = StatePending
		base.Reason = waitingChildrenReason(busyDesc, waitingInputDesc)
		return base, nil
	case agent.StateIdle:
		return e.evaluateIdleRootLocked(ctx, base, root, busyDesc, waitingInputDesc)
	default:
		return e.settleFailedLocked(ctx, base, fmt.Sprintf("unknown agent state %q", root.State)), nil
	}
}

func (e *Execution) evaluateIdleRootLocked(
	ctx context.Context,
	base Status,
	root agent.Agent,
	busyDesc bool,
	waitingInputDesc bool,
) (Status, error) {
	if root.Turns == 0 && root.ResultStatus == "" {
		base.State, base.Reason = StatePending, "agent starting"
		return base, nil
	}

	if e.sawWaitingChildrenTurn > 0 && root.Turns <= e.sawWaitingChildrenTurn {
		return e.settleCancelledLocked(ctx, base, "parent continuation cancelled"), nil
	}

	switch root.ResultStatus {
	case transcript.StatusCancelled, transcript.StatusStopped:
		return e.settleCancelledLocked(ctx, base, describeFailure(root, "agent turn cancelled")), nil
	case transcript.StatusTimeout:
		return e.settleTimedOutLocked(ctx, base, describeFailure(root, "agent turn timed out")), nil
	case transcript.StatusSuccess:
		if e.waitForSubagents && busyDesc {
			base.State = StatePending
			base.Reason = waitingChildrenReason(busyDesc, waitingInputDesc)
			return base, nil
		}
		return e.finalizeSuccessLocked(ctx, base, root)
	default:
		return e.settleFailedLocked(ctx, base, describeFailure(root, "agent ended without success")), nil
	}
}

func (e *Execution) finalizeSuccessLocked(ctx context.Context, base Status, root agent.Agent) (Status, error) {
	events, err := readAllTranscript(ctx, e.binding.Agents, root.ID)
	if err != nil {
		return Status{}, fmt.Errorf("prompt: read root transcript %q: %w", root.ID, err)
	}

	if reason, bad := checkContinuationIntegrity(events); bad {
		return e.settleFailedLocked(ctx, base, reason), nil
	}

	inspected, err := e.binding.Inspector.Inspect(ctx, e.req, root)
	if err != nil {
		base.State = StateFailed
		base.Reason = err.Error()
		if errors.Is(err, ErrFixInvalid) {
			base.Err = err
		} else {
			base.Err = fmt.Errorf("%w: %w", ErrFixInvalid, err)
		}
		return e.settleLocked(base), nil
	}

	fix, err := e.buildFixResult(root, base.SubagentCount, events, inspected)
	if err != nil {
		base.State = StateFailed
		base.Reason = err.Error()
		base.Err = err
		return e.settleLocked(base), nil
	}

	base.State = StateSucceeded
	base.Reason = "completed"
	base.Fix = &fix
	return e.settleLocked(base), nil
}

func (e *Execution) buildFixResult(
	root agent.Agent,
	subagentCount int,
	events []transcript.Event,
	inspected FixInspection,
) (stage.FixResult, error) {
	branch := strings.TrimSpace(inspected.Branch)
	if !isValidBranchName(branch) {
		return stage.FixResult{}, fmt.Errorf("%w: invalid fix branch %q", ErrFixInvalid, inspected.Branch)
	}

	headCommit := strings.TrimSpace(inspected.HeadCommit)
	if headCommit == "" {
		return stage.FixResult{}, fmt.Errorf("%w: fix head commit is required", ErrFixInvalid)
	}
	if normHead, ok := normalizeCommitSHA(headCommit); ok {
		headCommit = normHead
	}

	baseCommit, err := resolveFixBaseCommit(e.baseCommit, inspected.BaseCommit, headCommit)
	if err != nil {
		return stage.FixResult{}, err
	}

	changed := slices.Clone(inspected.ChangedFiles)
	slices.Sort(changed)
	changed = slices.Compact(changed)

	fix := stage.FixResult{
		AgentID:       root.ID,
		SessionID:     root.Session,
		SandboxID:     e.req.Sandbox.ID,
		Summary:       extractSummary(root, events, changed),
		Branch:        branch,
		BaseCommit:    baseCommit,
		HeadCommit:    headCommit,
		ChangedFiles:  changed,
		SubagentCount: subagentCount,
		Evidence:      slices.Clone(inspected.Evidence),
	}
	if err := fix.Validate(); err != nil {
		return stage.FixResult{}, fmt.Errorf("%w: %w", ErrFixInvalid, err)
	}

	return fix, nil
}

func resolveFixBaseCommit(sandboxBase, inspectedBase, headCommit string) (string, error) {
	baseCommit := strings.TrimSpace(inspectedBase)
	if baseCommit != "" {
		if normBase, ok := normalizeCommitSHA(baseCommit); ok {
			baseCommit = normBase
		}
	}
	if sandboxBase == "" {
		return baseCommit, nil
	}
	if baseCommit == "" {
		baseCommit = sandboxBase
	} else if baseCommit != sandboxBase {
		return "", fmt.Errorf("%w: fix base commit %q does not match sandbox base commit %q",
			ErrFixInvalid, baseCommit, sandboxBase)
	}
	if headCommit == sandboxBase {
		return "", fmt.Errorf("%w: fix head commit %q matches base commit with no changes",
			ErrFixInvalid, headCommit)
	}

	return baseCommit, nil
}

func summarizeTree(root agent.Agent, tree []agent.Agent) (treeSize, subagentCount int, busyDesc, waitingInputDesc bool) {
	seenRoot := false
	for _, a := range tree {
		if a.ID == root.ID {
			seenRoot = true
			continue
		}
		if a.State == agent.StateWaitingInput {
			waitingInputDesc = true
		}
		if a.State == agent.StateRunning || a.State == agent.StateWaitingInput || a.State == agent.StateWaitingChildren {
			busyDesc = true
		}
	}

	treeSize = len(tree)
	if !seenRoot {
		treeSize++
	}
	subagentCount = max(treeSize-1, 0)

	return treeSize, subagentCount, busyDesc, waitingInputDesc
}

func waitingChildrenReason(busyDesc, waitingInputDesc bool) string {
	switch {
	case waitingInputDesc:
		return "waiting for child input"
	case busyDesc:
		return "waiting for sub-agents"
	default:
		return "waiting for parent continuation"
	}
}

func checkContinuationIntegrity(events []transcript.Event) (string, bool) {
	var (
		lastResultSeq        int64
		lastResultStatus     string
		lastChildActivitySeq int64
	)
	for _, ev := range events {
		switch ev.Kind {
		case transcript.KindResult:
			lastResultSeq = ev.Seq
			lastResultStatus = ev.Status
		case transcript.KindChildSpawned, transcript.KindChildFinished:
			lastChildActivitySeq = ev.Seq
		}
	}

	if lastResultSeq > 0 && lastResultStatus != transcript.StatusSuccess {
		return fmt.Sprintf("root transcript final result has status %q", lastResultStatus), true
	}
	if lastChildActivitySeq > lastResultSeq {
		return "child work finished without parent continuation", true
	}

	return "", false
}

func readAllTranscript(ctx context.Context, agents AgentManager, id string) ([]transcript.Event, error) {
	var (
		all   []transcript.Event
		after int64
	)
	for {
		page, err := agents.Transcript(ctx, id, after, agent.MaxPage)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return all, nil
		}
		all = append(all, page...)
		after = page[len(page)-1].Seq
		if len(page) < agent.MaxPage {
			return all, nil
		}
	}
}

func extractSummary(root agent.Agent, events []transcript.Event, changedFiles []string) string {
	if s := strings.TrimSpace(root.Result); s != "" {
		return s
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Turn != root.Turns {
			continue
		}
		if ev.Kind == transcript.KindMessage && ev.Role == transcript.RoleAssistant {
			if s := strings.TrimSpace(ev.Text); s != "" {
				return s
			}
		}
	}
	if len(changedFiles) > 0 {
		return fmt.Sprintf("Completed fix modifying %d file(s): %s", len(changedFiles), strings.Join(changedFiles, ", "))
	}
	return "Completed fix in sandbox workspace"
}

func describeFailure(root agent.Agent, fallback string) string {
	if msg := strings.TrimSpace(root.Error); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(root.Result); msg != "" {
		return msg
	}
	if root.ResultStatus != "" {
		return fmt.Sprintf("agent ended with status %q", root.ResultStatus)
	}
	return fallback
}

func isTreeTimeoutMessage(s string) bool {
	return strings.Contains(strings.ToLower(s), treeTimeBudgetPhrase)
}

func isLifecycleEvent(kind transcript.Kind) bool {
	switch kind {
	case transcript.KindResult,
		transcript.KindError,
		transcript.KindInputRequest,
		transcript.KindInputAnswer,
		transcript.KindChildSpawned,
		transcript.KindChildFinished:
		return true
	default:
		return false
	}
}
