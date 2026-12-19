package stage_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type stubTrigger struct{}

func (stubTrigger) Resolve(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	if err := req.Run.Validate(); err != nil {
		return stage.TriggerContext{}, err
	}

	out := req.Event
	if req.Config.Collect.JobsOverview {
		out.Pipeline = &stage.PipelineContext{
			ID:     "9001",
			Name:   "deploy",
			Phase:  "finished",
			Result: "failure",
			WebURL: "https://forge.example/acme/app/actions/runs/9001",
			Jobs: []stage.JobSummary{
				{ID: "9002", Name: "build", Phase: "finished", Result: "success"},
				{ID: "9003", Name: "deploy-prod", Phase: "finished", Result: "failure"},
			},
		}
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

	return out, out.Validate()
}

type stubSandbox struct {
	released []string
}

func (s *stubSandbox) Prepare(_ context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
	if err := req.Run.Validate(); err != nil {
		return stage.SandboxRef{}, err
	}
	if err := req.Trigger.Validate(); err != nil {
		return stage.SandboxRef{}, err
	}

	exp := req.Run.StartedAt.Add(time.Duration(req.Config.TTLMinutes) * time.Minute)
	ref := stage.SandboxRef{
		ID:         "sbx-" + req.Run.ID,
		Vendor:     req.Config.Vendor,
		Segment:    req.Config.Segment,
		WorkDir:    "/workspace/app",
		Repository: req.Trigger.Repository,
		BaseBranch: req.Trigger.Branch,
		BaseCommit: req.Trigger.Commit,
		ExpiresAt:  &exp,
		Labels:     req.Config.Labels,
	}

	return ref, ref.Validate()
}

func (s *stubSandbox) Release(_ context.Context, _ stage.Run, ref stage.SandboxRef) error {
	s.released = append(s.released, ref.ID)
	return nil
}

type stubPrompt struct {
	sawEvidence int
	sawTrigger  bool
}

func (p *stubPrompt) Execute(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
	if err := req.Run.Validate(); err != nil {
		return stage.FixResult{}, err
	}
	if err := req.Sandbox.Validate(); err != nil {
		return stage.FixResult{}, err
	}

	p.sawTrigger = req.Trigger != nil
	p.sawEvidence = len(req.Evidence)

	fix := stage.FixResult{
		AgentID:       "agent-42",
		SessionID:     "sess-42",
		SandboxID:     req.Sandbox.ID,
		Summary:       "Add missing status column to migration 042",
		Branch:        "flow/deploy-fix/" + req.Run.ID,
		BaseCommit:    req.Sandbox.BaseCommit,
		HeadCommit:    "abcdef1234567890abcdef1234567890abcdef12",
		ChangedFiles:  []string{"migrations/042_status.sql", "migrations/042_status_test.go"},
		SubagentCount: 1,
		Evidence: []stage.Evidence{
			{
				ID:         "unit-tests",
				Kind:       stage.EvidenceTestResult,
				Title:      "migration tests pass",
				SourceNode: req.NodeID,
				SourcePort: blueprint.PortFix,
				Commit:     "abcdef1234567890abcdef1234567890abcdef12",
				Summary:    "PASS: TestMigration042 (0.12s)",
			},
		},
	}

	return fix, fix.Validate()
}

type stubCreatePR struct {
	sawEvidence int
}

func (c *stubCreatePR) Create(_ context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
	if err := req.Run.Validate(); err != nil {
		return stage.ProposalRef{}, err
	}
	if err := req.Fix.Validate(); err != nil {
		return stage.ProposalRef{}, err
	}

	c.sawEvidence = len(req.Evidence)

	repo := ""
	targetBranch := req.Config.TargetBranch
	conn := ""
	if req.Trigger != nil {
		repo = req.Trigger.Repository
		conn = req.Trigger.Connection
		if targetBranch == "" {
			targetBranch = req.Trigger.Branch
		}
	}

	pr := stage.ProposalRef{
		Connection:   conn,
		Repository:   repo,
		Number:       77,
		Title:        req.Config.Title,
		SourceBranch: req.Fix.Branch,
		TargetBranch: targetBranch,
		HeadCommit:   req.Fix.HeadCommit,
		Draft:        req.Config.Draft,
		State:        "open",
		WebURL:       fmt.Sprintf("https://forge.example/%s/pull/77", repo),
	}

	return pr, pr.Validate()
}

func TestExternalCallerStageContractsEndToEnd(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "blueprint", "testdata", "deployment-failure-fix.yaml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	bp, err := blueprint.Parse(raw)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	var (
		triggerImpl stage.TriggerStage = stubTrigger{}
		sandboxImpl                    = &stubSandbox{}
		promptImpl                     = &stubPrompt{}
		prImpl                         = &stubCreatePR{}
	)
	var (
		_ stage.SandboxStage  = sandboxImpl
		_ stage.PromptStage   = promptImpl
		_ stage.CreatePRStage = prImpl
	)

	ctx := context.Background()
	run := stage.Run{
		ID:               "run-2026-001",
		BlueprintID:      bp.ID,
		BlueprintVersion: bp.Version,
		Attempt:          1,
		StartedAt:        time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
	}

	trigNode, _ := bp.Node("deploy-failure")
	boxNode, _ := bp.Node("fix-sandbox")
	promptNode, _ := bp.Node("investigate-and-fix")
	prNode, _ := bp.Node("open-fix-pr")

	trigCtx, err := triggerImpl.Resolve(ctx, stage.TriggerRequest{
		Run:    run,
		NodeID: trigNode.ID,
		Config: *trigNode.Trigger,
		Event: stage.TriggerContext{
			EventID:       "evt-100",
			EventType:     "forge.pipeline.completed",
			Origin:        "webhook",
			Connection:    "github-main",
			Repository:    "acme/app",
			Branch:        "main",
			DefaultBranch: true,
			Commit:        "1111111111111111111111111111111111111111",
		},
	})
	if err != nil {
		t.Fatalf("trigger resolve: %v", err)
	}

	inherited := stage.InheritEvidence(&trigCtx)

	sbxRef, err := sandboxImpl.Prepare(ctx, stage.SandboxRequest{
		Run:      run,
		NodeID:   boxNode.ID,
		Config:   *boxNode.Sandbox,
		Trigger:  trigCtx,
		Evidence: inherited,
	})
	if err != nil {
		t.Fatalf("sandbox prepare: %v", err)
	}

	fix, err := promptImpl.Execute(ctx, stage.PromptRequest{
		Run:      run,
		NodeID:   promptNode.ID,
		Config:   *promptNode.Prompt,
		Sandbox:  sbxRef,
		Trigger:  &trigCtx,
		Evidence: inherited,
	})
	if err != nil {
		t.Fatalf("prompt execute: %v", err)
	}

	allEvidence := stage.InheritEvidence(&trigCtx, fix.Evidence)

	proposal, err := prImpl.Create(ctx, stage.CreatePRRequest{
		Run:      run,
		NodeID:   prNode.ID,
		Config:   *prNode.CreatePR,
		Fix:      fix,
		Trigger:  &trigCtx,
		Evidence: allEvidence,
	})
	if err != nil {
		t.Fatalf("create pr: %v", err)
	}

	if err := sandboxImpl.Release(ctx, run, sbxRef); err != nil {
		t.Fatalf("sandbox release: %v", err)
	}

	if !promptImpl.sawTrigger || promptImpl.sawEvidence != 1 {
		t.Fatalf("prompt inherited trigger=%v evidence=%d, want true and 1", promptImpl.sawTrigger, promptImpl.sawEvidence)
	}
	if prImpl.sawEvidence != 2 {
		t.Fatalf("create_pr received %d evidence items, want 2", prImpl.sawEvidence)
	}
	if proposal.Number != 77 || proposal.TargetBranch != "main" || proposal.HeadCommit != fix.HeadCommit {
		t.Fatalf("unexpected proposal ref: %+v", proposal)
	}
	if len(sandboxImpl.released) != 1 || sandboxImpl.released[0] != sbxRef.ID {
		t.Fatalf("released sandboxes = %v, want [%s]", sandboxImpl.released, sbxRef.ID)
	}
}

func TestPortValueValidation(t *testing.T) {
	validLog := stage.PortValue{
		Kind: blueprint.PortKindLog,
		Evidence: &stage.Evidence{
			Kind:       stage.EvidenceLog,
			Title:      "linux build log",
			SourceNode: "build-linux",
			SourcePort: "logs",
		},
	}
	if err := validLog.Validate(); err != nil {
		t.Fatalf("valid log port value failed: %v", err)
	}

	validWorkspace := stage.PortValue{
		Kind: blueprint.PortKindEvidence,
		Evidence: &stage.Evidence{
			Kind:       stage.EvidenceWorkspace,
			Title:      "compiled binary",
			SourceNode: "build-linux",
			SourcePort: "workspace",
			Path:       "bin/app",
		},
	}
	if err := validWorkspace.Validate(); err != nil {
		t.Fatalf("valid workspace evidence port value failed: %v", err)
	}

	invalidCases := []struct {
		name string
		val  stage.PortValue
	}{
		{
			name: "empty payload",
			val:  stage.PortValue{Kind: blueprint.PortKindSandbox},
		},
		{
			name: "multiple payloads",
			val: stage.PortValue{
				Kind:    blueprint.PortKindSandbox,
				Sandbox: &stage.SandboxRef{ID: "sbx-1"},
				Fix:     &stage.FixResult{SandboxID: "sbx-1", Summary: "s", Branch: "b", HeadCommit: "c"},
			},
		},
		{
			name: "mismatched payload for port kind",
			val: stage.PortValue{
				Kind:    blueprint.PortKindFix,
				Sandbox: &stage.SandboxRef{ID: "sbx-1"},
			},
		},
		{
			name: "log port with workspace evidence kind",
			val: stage.PortValue{
				Kind: blueprint.PortKindLog,
				Evidence: &stage.Evidence{
					Kind:  stage.EvidenceWorkspace,
					Title: "binary",
				},
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.val.Validate(); !errors.Is(err, stage.ErrInvalid) {
				t.Fatalf("Validate() = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestContractValidationErrors(t *testing.T) {
	if err := (stage.Run{}).Validate(); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("empty Run: got %v, want ErrInvalid", err)
	}
	if err := (stage.SandboxRef{ID: "s1", Segment: "forever"}).Validate(); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("bad sandbox segment: got %v, want ErrInvalid", err)
	}
	if err := (stage.FixResult{SandboxID: "s1", Summary: "ok", Branch: "b", HeadCommit: "abc", SubagentCount: -1}).Validate(); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("negative subagent count: got %v, want ErrInvalid", err)
	}
	if err := (stage.ProposalRef{Repository: "acme/app", Number: 0}).Validate(); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("zero proposal number: got %v, want ErrInvalid", err)
	}
}

func ExampleInheritEvidence() {
	trig := &stage.TriggerContext{
		EventID:    "evt-1",
		EventType:  "forge.pipeline.completed",
		Repository: "acme/app",
		Evidence: []stage.Evidence{
			{Kind: stage.EvidenceLog, Title: "deploy job log"},
		},
	}
	fixEvidence := []stage.Evidence{
		{Kind: stage.EvidenceTestResult, Title: "unit tests pass"},
	}

	combined := stage.InheritEvidence(trig, fixEvidence)
	for _, ev := range combined {
		fmt.Printf("%s: %s\n", ev.Kind, ev.Title)
	}
	// Output:
	// log: deploy job log
	// test-result: unit tests pass
}
