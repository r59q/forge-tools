package runner_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func loadFixture(t *testing.T) *blueprint.Blueprint {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "blueprint", "testdata", "deployment-failure-fix.yaml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	bp, err := blueprint.Parse(raw)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	return bp
}

func deployFailureEvent(eventID string) stage.TriggerContext {
	return stage.TriggerContext{
		EventID:       eventID,
		EventType:     "forge.pipeline.completed",
		Origin:        "webhook",
		Connection:    "github-main",
		Repository:    "acme/app",
		Branch:        "main",
		DefaultBranch: true,
		Commit:        "1111111111111111111111111111111111111111",
		Subject:       "refs/heads/main",
		OccurredAt:    time.Date(2026, 12, 19, 9, 59, 0, 0, time.UTC),
		Pipeline: &stage.PipelineContext{
			ID:     "9001",
			Name:   "deploy",
			Phase:  "finished",
			Result: "failure",
			WebURL: "https://forge.example/acme/app/actions/runs/9001",
		},
	}
}

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{cur: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := c.cur
	c.cur = c.cur.Add(time.Second)
	return out
}

type callRecord struct {
	RunID  string
	NodeID string
	Stage  string
}

type testDoubles struct {
	mu          sync.Mutex
	calls       []callRecord
	triggerReqs []stage.TriggerRequest
	sandboxReqs []stage.SandboxRequest
	promptReqs  []stage.PromptRequest
	prReqs      []stage.CreatePRRequest
	released    []string

	onTrigger func(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error)
	onSandbox func(ctx context.Context, req stage.SandboxRequest) (stage.SandboxRef, error)
	onRelease func(ctx context.Context, run stage.Run, ref stage.SandboxRef) error
	onPrompt  func(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error)
	onPR      func(ctx context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error)
}

func newTestDoubles() *testDoubles {
	return &testDoubles{}
}

func (d *testDoubles) handlers() runner.Handlers {
	return runner.Handlers{
		Trigger:  d,
		Sandbox:  d,
		Prompt:   d,
		CreatePR: d,
	}
}

func (d *testDoubles) callOrder() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	out := make([]string, len(d.calls))
	for i, c := range d.calls {
		out[i] = c.NodeID + ":" + c.Stage
	}

	return out
}

func (d *testDoubles) totalCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *testDoubles) prCallCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.prReqs)
}

func (d *testDoubles) releasedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.released))
	copy(out, d.released)
	return out
}

func (d *testDoubles) Resolve(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	d.mu.Lock()
	d.calls = append(d.calls, callRecord{RunID: req.Run.ID, NodeID: req.NodeID, Stage: "trigger"})
	d.triggerReqs = append(d.triggerReqs, req)
	fn := d.onTrigger
	d.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	return defaultTriggerResult(req), nil
}

func (d *testDoubles) Prepare(ctx context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
	d.mu.Lock()
	d.calls = append(d.calls, callRecord{RunID: req.Run.ID, NodeID: req.NodeID, Stage: "sandbox"})
	d.sandboxReqs = append(d.sandboxReqs, req)
	fn := d.onSandbox
	d.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	return defaultSandboxResult(req), nil
}

func (d *testDoubles) Release(ctx context.Context, run stage.Run, ref stage.SandboxRef) error {
	d.mu.Lock()
	d.calls = append(d.calls, callRecord{RunID: run.ID, NodeID: ref.ID, Stage: "release"})
	d.released = append(d.released, ref.ID)
	fn := d.onRelease
	d.mu.Unlock()

	if fn != nil {
		return fn(ctx, run, ref)
	}

	return nil
}

func (d *testDoubles) Execute(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
	d.mu.Lock()
	d.calls = append(d.calls, callRecord{RunID: req.Run.ID, NodeID: req.NodeID, Stage: "prompt"})
	d.promptReqs = append(d.promptReqs, req)
	fn := d.onPrompt
	d.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	return defaultFixResult(req), nil
}

func (d *testDoubles) Create(ctx context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
	d.mu.Lock()
	d.calls = append(d.calls, callRecord{RunID: req.Run.ID, NodeID: req.NodeID, Stage: "create_pr"})
	d.prReqs = append(d.prReqs, req)
	fn := d.onPR
	d.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	return defaultProposalResult(req), nil
}

func defaultTriggerResult(req stage.TriggerRequest) stage.TriggerContext {
	out := req.Event
	if req.Config.Collect.JobsOverview {
		p := stage.PipelineContext{
			ID:     "9001",
			Name:   "deploy",
			Phase:  "finished",
			Result: "failure",
			WebURL: "https://forge.example/acme/app/actions/runs/9001",
		}
		if out.Pipeline != nil {
			p = *out.Pipeline
		}
		p.Jobs = []stage.JobSummary{
			{ID: "9002", Name: "build", Phase: "finished", Result: "success"},
			{ID: "9003", Name: "deploy-prod", Phase: "finished", Result: "failure"},
		}
		out.Pipeline = &p
	}
	if req.Config.Collect.PipelineLogs {
		out.Evidence = append(out.Evidence, stage.Evidence{
			ID:         "job-9003-log",
			Kind:       stage.EvidenceLog,
			Title:      "deploy-prod failure log",
			SourceNode: req.NodeID,
			SourcePort: blueprint.PortContext,
			Commit:     out.Commit,
			Summary:    "Error: migration 042 failed: column status does not exist",
		})
	}

	return out
}

func defaultSandboxResult(req stage.SandboxRequest) stage.SandboxRef {
	exp := req.Run.StartedAt.Add(time.Duration(req.Config.TTLMinutes) * time.Minute)
	labels := make(map[string]string, len(req.Config.Labels))
	for k, v := range req.Config.Labels {
		labels[k] = v
	}

	return stage.SandboxRef{
		ID:         "sbx-" + req.Run.ID + "-" + req.NodeID,
		Vendor:     req.Config.Vendor,
		Segment:    req.Config.Segment,
		WorkDir:    "/workspace/" + req.Trigger.Repository,
		Repository: req.Trigger.Repository,
		BaseBranch: req.Trigger.Branch,
		BaseCommit: req.Trigger.Commit,
		ExpiresAt:  &exp,
		Labels:     labels,
	}
}

func defaultFixResult(req stage.PromptRequest) stage.FixResult {
	head := "fix-" + req.Run.ID
	return stage.FixResult{
		AgentID:       "agent-" + req.Run.ID,
		SessionID:     "sess-" + req.Run.ID,
		SandboxID:     req.Sandbox.ID,
		Summary:       "Fix deployment failure for " + req.Sandbox.Repository,
		Branch:        "flow/deploy-fix/" + req.Run.ID,
		BaseCommit:    req.Sandbox.BaseCommit,
		HeadCommit:    head,
		ChangedFiles:  []string{"migrations/042_status.sql"},
		SubagentCount: 2,
		Evidence: []stage.Evidence{
			{
				ID:         "unit-tests-" + req.Run.ID,
				Kind:       stage.EvidenceTestResult,
				Title:      "migration tests pass",
				SourceNode: req.NodeID,
				SourcePort: blueprint.PortFix,
				Commit:     head,
				Summary:    "PASS: TestMigration042",
			},
		},
	}
}

func defaultProposalResult(req stage.CreatePRRequest) stage.ProposalRef {
	repo := "acme/app"
	conn := ""
	target := req.Config.TargetBranch
	if req.Trigger != nil {
		repo = req.Trigger.Repository
		conn = req.Trigger.Connection
		if target == "" {
			target = req.Trigger.Branch
		}
	}

	return stage.ProposalRef{
		Connection:   conn,
		Repository:   repo,
		Number:       77,
		Title:        req.Config.Title,
		SourceBranch: req.Fix.Branch,
		TargetBranch: target,
		HeadCommit:   req.Fix.HeadCommit,
		Draft:        req.Config.Draft,
		State:        "open",
		WebURL:       fmt.Sprintf("https://forge.example/%s/pull/77", repo),
	}
}

type eventRecorder struct {
	mu     sync.Mutex
	events []runner.Event
}

func (e *eventRecorder) Observe(ev runner.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, ev)
}

func (e *eventRecorder) snapshot() []runner.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]runner.Event, len(e.events))
	copy(out, e.events)
	return out
}
