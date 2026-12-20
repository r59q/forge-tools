package flows_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/flows"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

type harness struct {
	forge        *fakeForge
	sbxEnv       *fakeSandboxEnv
	agents       prompt.AgentManager
	agentState   string
	runner       *flows.Runner
	testedCommit string
	newerCommit  string
	mu           sync.Mutex
	events       []runner.Event
}

func newIntegrationHarness(t *testing.T, agentMode string, extraEnv ...string) *harness {
	t.Helper()
	ctx := context.Background()

	forge := newFakeForge(t, "acme/app", "trunk")
	testedCommit := forge.seedCommit("trunk", "seed failing deployment config", map[string]string{
		"deploy/config.env": "APP_ENV=prod\n",
		"README.md":         "# acme/app\n",
	})
	// Advance trunk with a newer commit so tests prove the sandbox checks out
	// the exact tested commit rather than branch tip HEAD.
	newerCommit := forge.seedCommit("trunk", "unrelated docs update after failed deploy", map[string]string{
		"docs/release-notes.md": "v1.4.1 notes\n",
	})

	forge.addPipeline(
		fakeRun{
			ID:         9001,
			WorkflowID: 42,
			Name:       "deploy",
			Title:      "deploy trunk at tested commit",
			HeadBranch: "trunk",
			HeadSHA:    testedCommit,
			Status:     "completed",
			Conclusion: "failure",
			Attempt:    1,
		},
		fakeJob{ID: 101, RunID: 9001, Name: "build", Status: "completed", Conclusion: "success"},
		fakeJob{
			ID:         102,
			RunID:      9001,
			Name:       "deploy-prod",
			Status:     "completed",
			Conclusion: "failure",
			LogBody:    "\x1b[31mERROR\x1b[0m deploy failed: missing HEALTHCHECK_TIMEOUT in deploy/config.env\n",
		},
	)

	sources := flows.StaticSources(forge.source("gh-prod"))
	sbxEnv := newFakeSandboxEnv(t, ctx, sources)
	agents, stateDir := newFakeCodexAgents(t, ctx, sbxEnv.baseDir, agentMode, extraEnv...)

	h := &harness{
		forge:        forge,
		sbxEnv:       sbxEnv,
		agents:       agents,
		agentState:   stateDir,
		testedCommit: testedCommit,
		newerCommit:  newerCommit,
	}

	flowRunner, err := flows.New(flows.Config{
		Sources:   sources,
		Broker:    sbxEnv.broker,
		Checkouts: sbxEnv.checkouts,
		Agents:    agents,
		Trigger: flows.TriggerConfig{
			TrustedSources: []trigger.TrustedSource{
				{ID: "gh-webhooks", Connection: "gh-prod", Forge: forgeauth.GitHub},
			},
		},
		Sandbox: flows.SandboxConfig{
			PollInterval: 5 * time.Millisecond,
		},
		Prompt: flows.PromptConfig{
			PollInterval: 10 * time.Millisecond,
		},
		Runner: runner.Options{
			Observer: runner.ObserverFunc(func(ev runner.Event) {
				h.mu.Lock()
				h.events = append(h.events, ev)
				h.mu.Unlock()
			}),
		},
	})
	if err != nil {
		t.Fatalf("flows.New: %v", err)
	}

	if _, err := flowRunner.RegisterDeploymentFailureFix(); err != nil {
		t.Fatalf("RegisterDeploymentFailureFix: %v", err)
	}
	h.runner = flowRunner

	return h
}

func makeDeployFailureEvent(eventID, pipelineID string) reactor.Event {
	payload, _ := json.Marshal(trigger.PipelineEventData{PipelineID: pipelineID})
	return reactor.Event{
		ID:         eventID,
		Type:       trigger.EventPipelineCompleted,
		Origin:     reactor.OriginWebhook,
		Source:     "gh-webhooks",
		Forge:      forgeauth.GitHub,
		Connection: "gh-prod",
		Repository: "acme/app",
		Data:       payload,
	}
}

func assertSandboxFullyReleased(t *testing.T, ctx context.Context, h *harness, wantCreated int) {
	t.Helper()
	if got := h.runner.Sandbox().ActiveCount(); got != 0 {
		t.Fatalf("Provisioner.ActiveCount() = %d, want 0", got)
	}

	resources, err := h.sbxEnv.broker.List(ctx)
	if err != nil {
		t.Fatalf("broker.List: %v", err)
	}
	if len(resources) != 0 {
		t.Fatalf("broker still holds %d active resource(s), want 0", len(resources))
	}

	created, deleted, active, _ := h.sbxEnv.stats()
	if created != wantCreated || deleted != wantCreated || active != 0 {
		t.Fatalf("sandbox vendor stats: created=%d deleted=%d active=%d, want created=%d deleted=%d active=0",
			created, deleted, active, wantCreated, wantCreated)
	}
}

func TestDeploymentFailureRepairFlowEndToEnd(t *testing.T) {
	ctx := context.Background()
	h := newIntegrationHarness(t, "delegate-fix")

	ev := makeDeployFailureEvent("evt-deploy-fail-9001", "9001")
	summary, err := h.runner.Consume(ctx, flows.NewSliceSource(ev))
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if summary.Events != 1 || summary.Matched != 1 || summary.Duplicates != 0 || len(summary.Outcomes) != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	out := summary.Outcomes[0]
	if !out.Matched || out.Duplicate || out.Snapshot == nil {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	snap := *out.Snapshot
	if snap.Status != runner.RunSucceeded {
		t.Fatalf("run status = %s, want %s (affected=%s err=%s cleanup=%v)",
			snap.Status, runner.RunSucceeded, snap.AffectedStage, snap.Error, snap.CleanupErrors)
	}

	// Verify every stage succeeded automatically in order.
	for _, nodeID := range []string{"deploy-failure", "fix-sandbox", "investigate-and-fix", "open-fix-pr"} {
		st, ok := snap.Stage(nodeID)
		if !ok || st.Status != runner.StageSucceeded {
			t.Fatalf("stage %s = %+v, want succeeded", nodeID, st)
		}
	}

	// Verify trigger resolved default branch "trunk", tested commit, jobs and logs.
	trig, ok := snap.Trigger()
	if !ok {
		t.Fatal("missing trigger output on snapshot")
	}
	if !trig.DefaultBranch || trig.Branch != "trunk" || trig.Commit != h.testedCommit {
		t.Fatalf("trigger context mismatch: default=%v branch=%q commit=%q want commit=%q",
			trig.DefaultBranch, trig.Branch, trig.Commit, h.testedCommit)
	}
	if trig.Pipeline == nil || len(trig.Pipeline.Jobs) != 2 {
		t.Fatalf("trigger jobs = %+v, want 2 jobs", trig.Pipeline)
	}

	// Verify sandbox checked out the exact tested commit (not newerCommit on trunk).
	parentHead, err := os.ReadFile(filepath.Join(h.agentState, "parent.head"))
	if err != nil {
		t.Fatalf("read parent.head: %v", err)
	}
	if got := strings.TrimSpace(string(parentHead)); got != h.testedCommit {
		t.Fatalf("sandbox checkout HEAD = %q, want tested commit %q (newer=%q)", got, h.testedCommit, h.newerCommit)
	}

	// Verify inherited job overview and sanitized failure log reached the agent prompt.
	parentPrompt, err := os.ReadFile(filepath.Join(h.agentState, "parent.prompt"))
	if err != nil {
		t.Fatalf("read parent.prompt: %v", err)
	}
	promptStr := string(parentPrompt)
	for _, want := range []string{
		"BEGIN UNTRUSTED TRIGGER AND EVIDENCE DATA",
		"deploy-prod",
		"HEALTHCHECK_TIMEOUT",
		h.testedCommit,
	} {
		if !strings.Contains(promptStr, want) {
			t.Fatalf("parent prompt missing expected inherited context %q", want)
		}
	}
	if strings.Contains(promptStr, "\x1b[31m") {
		t.Fatal("parent prompt still contained unsanitized ANSI escape sequence")
	}

	// Verify both parent and delegated child completed their work.
	if _, err := os.Stat(filepath.Join(h.agentState, "child.done")); err != nil {
		t.Fatalf("expected child agent to finish work: %v", err)
	}
	promptStage, _ := snap.Stage("investigate-and-fix")
	if promptStage.Output == nil || promptStage.Output.Fix == nil || promptStage.Output.Fix.SubagentCount != 1 {
		t.Fatalf("prompt output fix = %+v, want SubagentCount=1", promptStage.Output)
	}

	// Verify a single PR was opened on the forge without ever merging.
	pr, ok := snap.Proposal()
	if !ok {
		t.Fatal("missing proposal reference on snapshot")
	}
	if pr.Repository != "acme/app" || pr.Number != 1 || pr.TargetBranch != "trunk" || !pr.Draft || pr.State != "open" {
		t.Fatalf("unexpected ProposalRef: %+v", pr)
	}
	if !strings.HasPrefix(pr.SourceBranch, "flow/deploy-fix/") || pr.SourceBranch == "trunk" {
		t.Fatalf("unexpected source branch: %q", pr.SourceBranch)
	}
	if pr.WebURL == "" || pr.HeadCommit == "" || pr.HeadCommit == h.testedCommit {
		t.Fatalf("incomplete proposal ref: %+v", pr)
	}

	prs := h.forge.snapshotPRs()
	if len(prs) != 1 {
		t.Fatalf("forge recorded %d PRs, want 1", len(prs))
	}
	if !strings.Contains(prs[0].Description, "HEALTHCHECK_TIMEOUT") && !strings.Contains(prs[0].Description, "deploy/config.env") {
		t.Fatalf("PR description missing fix/evidence details: %q", prs[0].Description)
	}

	fixedContent, err := h.forge.readFileAtRef("refs/heads/"+pr.SourceBranch, "deploy/config.env")
	if err != nil {
		t.Fatalf("read pushed fix file: %v", err)
	}
	if !strings.Contains(fixedContent, "HEALTHCHECK_TIMEOUT=30s") {
		t.Fatalf("pushed deploy/config.env = %q, want HEALTHCHECK_TIMEOUT=30s", fixedContent)
	}
	if _, err := h.forge.readFileAtRef("refs/heads/"+pr.SourceBranch, "docs/release-notes.md"); err == nil {
		t.Fatal("pushed branch unexpectedly included newer trunk commit file")
	}

	// Verify sandbox was released cleanly.
	sbxStage, _ := snap.Stage("fix-sandbox")
	if !sbxStage.Released || sbxStage.ReleaseError != "" {
		t.Fatalf("sandbox stage release state = %+v, want released without error", sbxStage)
	}
	assertSandboxFullyReleased(t, ctx, h, 1)

	repoCalls1, pipeCalls1, jobCalls1, logCalls1, pushCalls1, prCalls1, mergeCalls1 := h.forge.counts()
	if pushCalls1 != 1 || prCalls1 != 1 || mergeCalls1 != 0 {
		t.Fatalf("forge write counts: pushes=%d prs=%d merges=%d, want 1/1/0", pushCalls1, prCalls1, mergeCalls1)
	}

	// Duplicate delivery after completion must not re-query the forge or create extra work.
	dupOutcomes, err := h.runner.ProcessEvent(ctx, ev)
	if err != nil {
		t.Fatalf("duplicate ProcessEvent: %v", err)
	}
	if len(dupOutcomes) != 1 || !dupOutcomes[0].Duplicate || dupOutcomes[0].RunID != snap.Run.ID {
		t.Fatalf("duplicate outcomes = %+v, want duplicate for %s", dupOutcomes, snap.Run.ID)
	}

	repoCalls2, pipeCalls2, jobCalls2, logCalls2, pushCalls2, prCalls2, mergeCalls2 := h.forge.counts()
	if repoCalls2 != repoCalls1 || pipeCalls2 != pipeCalls1 || jobCalls2 != jobCalls1 ||
		logCalls2 != logCalls1 || pushCalls2 != pushCalls1 || prCalls2 != prCalls1 || mergeCalls2 != 0 {
		t.Fatalf("duplicate delivery performed extra forge calls: before=(%d,%d,%d,%d,%d,%d) after=(%d,%d,%d,%d,%d,%d)",
			repoCalls1, pipeCalls1, jobCalls1, logCalls1, pushCalls1, prCalls1,
			repoCalls2, pipeCalls2, jobCalls2, logCalls2, pushCalls2, prCalls2)
	}
	assertSandboxFullyReleased(t, ctx, h, 1)
}

func TestDeploymentFailureRepairFlowDiscover(t *testing.T) {
	ctx := context.Background()
	h := newIntegrationHarness(t, "simple-fix")

	target := trigger.DiscoveryTarget{Connection: "gh-prod", Repository: "acme/app"}
	outcomes, err := h.runner.Discover(ctx, target)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(outcomes) != 1 || !outcomes[0].Matched || outcomes[0].Duplicate || outcomes[0].Snapshot == nil {
		t.Fatalf("Discover outcomes = %+v, want 1 fresh match", outcomes)
	}
	if outcomes[0].Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("discovered run status = %s, want succeeded (err=%s)",
			outcomes[0].Snapshot.Status, outcomes[0].Snapshot.Error)
	}
	pr, ok := outcomes[0].Snapshot.Proposal()
	if !ok || pr.Number != 1 {
		t.Fatalf("discovered run proposal = %+v, ok=%v", pr, ok)
	}
	assertSandboxFullyReleased(t, ctx, h, 1)

	// Second Discover pass finds the same deterministic EventID and deduplicates.
	dupOutcomes, err := h.runner.Discover(ctx, target)
	if err != nil {
		t.Fatalf("second Discover: %v", err)
	}
	if len(dupOutcomes) != 1 || !dupOutcomes[0].Duplicate || dupOutcomes[0].RunID != outcomes[0].RunID {
		t.Fatalf("second Discover outcomes = %+v, want duplicate for %s", dupOutcomes, outcomes[0].RunID)
	}
	if len(h.forge.snapshotPRs()) != 1 {
		t.Fatalf("forge PR count = %d, want 1", len(h.forge.snapshotPRs()))
	}
	assertSandboxFullyReleased(t, ctx, h, 1)
}

func TestDelayedChildPreventsEarlyPublicationAndDeduplicatesActiveRun(t *testing.T) {
	ctx := context.Background()
	gateDir := t.TempDir()
	readyFile := filepath.Join(gateDir, "child.ready")
	gateFile := filepath.Join(gateDir, "child.gate")

	// Use delegate-async so parent turn 1 finishes while the child is still gated,
	// proving prompt.Stage holds open-fix-pr during waiting_children until both
	// the delayed child and automatic parent continuation complete.
	h := newIntegrationHarness(t, "delegate-async",
		fakeChildReadyEnv+"="+readyFile,
		fakeChildGateEnv+"="+gateFile,
	)

	ev := makeDeployFailureEvent("evt-delayed-child-9001", "9001")

	type result struct {
		outcomes []flows.EventOutcome
		err      error
	}
	done := make(chan result, 1)
	go func() {
		out, err := h.runner.ProcessEvent(ctx, ev)
		done <- result{outcomes: out, err: err}
	}()

	// Wait until the child agent is actively blocked on its gate.
	if !waitForFile(readyFile, 15*time.Second) {
		t.Fatal("timed out waiting for child agent to start")
	}
	// Give prompt polling cycles time to observe the waiting parent + running child.
	time.Sleep(150 * time.Millisecond)

	// While child is still delayed:
	// 1. No branch push and no PR must have been created yet.
	_, _, _, _, pushes, prCalls, _ := h.forge.counts()
	if pushes != 0 || prCalls != 0 || len(h.forge.snapshotPRs()) != 0 {
		t.Fatalf("early publication while child delayed: pushes=%d prCalls=%d prs=%d",
			pushes, prCalls, len(h.forge.snapshotPRs()))
	}
	// 2. Sandbox must still be active and create_pr must still be pending.
	if got := h.runner.Sandbox().ActiveCount(); got != 1 {
		t.Fatalf("active sandboxes while child delayed = %d, want 1", got)
	}
	runs := h.runner.Runs()
	if len(runs) != 1 {
		t.Fatalf("active runs = %d, want 1", len(runs))
	}
	prStage, _ := runs[0].Stage("open-fix-pr")
	if prStage.Status != runner.StagePending {
		t.Fatalf("open-fix-pr status while child delayed = %s, want pending", prStage.Status)
	}

	// 3. A duplicate delivery while the run is active must deduplicate without extra work.
	dupOut, err := h.runner.ProcessEvent(ctx, ev)
	if err != nil {
		t.Fatalf("concurrent duplicate ProcessEvent: %v", err)
	}
	if len(dupOut) != 1 || !dupOut[0].Duplicate || dupOut[0].RunID != runs[0].Run.ID {
		t.Fatalf("concurrent duplicate outcome = %+v, want duplicate for %s", dupOut, runs[0].Run.ID)
	}
	if created, _, _, _ := h.sbxEnv.stats(); created != 1 {
		t.Fatalf("duplicate active delivery created %d sandboxes, want 1", created)
	}

	// Release the delayed child and confirm the flow finishes and publishes once automatically.
	if err := os.WriteFile(gateFile, []byte("go\n"), 0o600); err != nil {
		t.Fatalf("write gate: %v", err)
	}

	res := <-done
	if res.err != nil {
		t.Fatalf("ProcessEvent after releasing child: %v", res.err)
	}
	if len(res.outcomes) != 1 || res.outcomes[0].Snapshot == nil || res.outcomes[0].Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("final outcome = %+v, want succeeded", res.outcomes)
	}

	if _, err := os.Stat(filepath.Join(h.agentState, "continuation.prompt")); err != nil {
		t.Fatalf("expected automatic parent continuation turn after delayed child finished: %v", err)
	}
	pr, ok := res.outcomes[0].Snapshot.Proposal()
	if !ok || pr.Number != 1 {
		t.Fatalf("final proposal = %+v, ok=%v", pr, ok)
	}
	if len(h.forge.snapshotPRs()) != 1 {
		t.Fatalf("total PRs = %d, want 1", len(h.forge.snapshotPRs()))
	}
	assertSandboxFullyReleased(t, ctx, h, 1)
}

func TestNegativeNonmatchesDoNotCreateWork(t *testing.T) {
	ctx := context.Background()
	h := newIntegrationHarness(t, "simple-fix")

	// Seed additional nonmatching pipeline runs on the forge.
	h.forge.addPipeline(fakeRun{
		ID: 9002, WorkflowID: 42, Name: "deploy", HeadBranch: "feature/topic",
		HeadSHA: h.testedCommit, Status: "completed", Conclusion: "failure", Attempt: 1,
	}, fakeJob{ID: 201, RunID: 9002, Name: "deploy", Status: "completed", Conclusion: "failure", LogBody: "nope"})

	h.forge.addPipeline(fakeRun{
		ID: 9003, WorkflowID: 43, Name: "lint", HeadBranch: "trunk",
		HeadSHA: h.testedCommit, Status: "completed", Conclusion: "failure", Attempt: 1,
	}, fakeJob{ID: 202, RunID: 9003, Name: "lint", Status: "completed", Conclusion: "failure", LogBody: "nope"})

	h.forge.addPipeline(fakeRun{
		ID: 9004, WorkflowID: 42, Name: "deploy", HeadBranch: "trunk",
		HeadSHA: h.testedCommit, Status: "completed", Conclusion: "success", Attempt: 1,
	}, fakeJob{ID: 203, RunID: 9004, Name: "deploy", Status: "completed", Conclusion: "success", LogBody: "ok"})

	h.forge.addPipeline(fakeRun{
		ID: 9005, WorkflowID: 42, Name: "deploy", HeadBranch: "trunk",
		HeadSHA: h.testedCommit, Status: "in_progress", Conclusion: "", Attempt: 1,
	})

	publishedPayload, _ := json.Marshal(trigger.PipelineEventData{PipelineID: "9001"})
	nonmatches := []reactor.Event{
		{
			ID: "evt-branch-update", Type: reactor.TypeBranchUpdated, Origin: reactor.OriginWebhook,
			Source: "gh-webhooks", Forge: forgeauth.GitHub, Connection: "gh-prod", Repository: "acme/app",
		},
		{
			// Fixture allows webhook and poll only, not published.
			ID: "evt-published-origin", Type: trigger.EventPipelineCompleted, Origin: reactor.OriginPublished,
			Source: "gh-webhooks", Forge: forgeauth.GitHub, Connection: "gh-prod", Repository: "acme/app",
			Data: publishedPayload,
		},
		{
			ID: "evt-untrusted-source", Type: trigger.EventPipelineCompleted, Origin: reactor.OriginWebhook,
			Source: "rogue-source", Forge: forgeauth.GitHub, Connection: "gh-prod", Repository: "acme/app",
			Data: publishedPayload,
		},
		makeDeployFailureEvent("evt-feature-branch", "9002"),
		makeDeployFailureEvent("evt-wrong-pipeline", "9003"),
		makeDeployFailureEvent("evt-successful-run", "9004"),
		makeDeployFailureEvent("evt-running-run", "9005"),
	}

	summary, err := h.runner.Consume(ctx, flows.NewSliceSource(nonmatches...))
	if err != nil {
		t.Fatalf("Consume nonmatches: %v", err)
	}
	if summary.Events != len(nonmatches) || summary.Matched != 0 || summary.Duplicates != 0 {
		t.Fatalf("unexpected nonmatch summary: %+v", summary)
	}
	if len(h.runner.Runs()) != 0 {
		t.Fatalf("nonmatches started %d runs, want 0", len(h.runner.Runs()))
	}

	_, _, jobCalls, logCalls, pushCalls, prCalls, _ := h.forge.counts()
	if jobCalls != 0 || logCalls != 0 || pushCalls != 0 || prCalls != 0 {
		t.Fatalf("nonmatches triggered extra forge work: jobs=%d logs=%d pushes=%d prs=%d",
			jobCalls, logCalls, pushCalls, prCalls)
	}
	if created, _, _, _ := h.sbxEnv.stats(); created != 0 {
		t.Fatalf("nonmatches created %d sandboxes, want 0", created)
	}
}

func TestNegativeFailuresReleaseResourcesWithoutOpeningPR(t *testing.T) {
	t.Run("agent_turn_failed", func(t *testing.T) {
		ctx := context.Background()
		h := newIntegrationHarness(t, "fail-turn")

		outcomes, err := h.runner.ProcessEvent(ctx, makeDeployFailureEvent("evt-fail-turn", "9001"))
		if err != nil {
			t.Fatalf("ProcessEvent: %v", err)
		}
		snap := outcomes[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "investigate-and-fix" {
			t.Fatalf("status=%s affected=%s, want failed/investigate-and-fix", snap.Status, snap.AffectedStage)
		}
		prStage, _ := snap.Stage("open-fix-pr")
		if prStage.Status != runner.StageSkipped {
			t.Fatalf("open-fix-pr status = %s, want skipped", prStage.Status)
		}
		if len(h.forge.snapshotPRs()) != 0 {
			t.Fatalf("expected 0 PRs on prompt failure, got %d", len(h.forge.snapshotPRs()))
		}
		assertSandboxFullyReleased(t, ctx, h, 1)
	})

	t.Run("agent_no_edits_invalid_fix", func(t *testing.T) {
		ctx := context.Background()
		h := newIntegrationHarness(t, "no-edits")

		outcomes, err := h.runner.ProcessEvent(ctx, makeDeployFailureEvent("evt-no-edits", "9001"))
		if err != nil {
			t.Fatalf("ProcessEvent: %v", err)
		}
		snap := outcomes[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "investigate-and-fix" {
			t.Fatalf("status=%s affected=%s, want failed/investigate-and-fix", snap.Status, snap.AffectedStage)
		}
		if _, ok := snap.Proposal(); ok || len(h.forge.snapshotPRs()) != 0 {
			t.Fatal("no PR should be opened when agent makes no workspace edits")
		}
		assertSandboxFullyReleased(t, ctx, h, 1)
	})

	t.Run("branch_push_rejected", func(t *testing.T) {
		ctx := context.Background()
		h := newIntegrationHarness(t, "simple-fix")
		h.forge.installRejectPushHook("branch rule denied push")

		outcomes, err := h.runner.ProcessEvent(ctx, makeDeployFailureEvent("evt-push-rejected", "9001"))
		if err != nil {
			t.Fatalf("ProcessEvent: %v", err)
		}
		snap := outcomes[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "open-fix-pr" {
			t.Fatalf("status=%s affected=%s, want failed/open-fix-pr", snap.Status, snap.AffectedStage)
		}
		_, _, _, _, _, prCalls, _ := h.forge.counts()
		if prCalls != 0 || len(h.forge.snapshotPRs()) != 0 {
			t.Fatalf("rejected branch push must not call PR API: prCalls=%d prs=%d", prCalls, len(h.forge.snapshotPRs()))
		}
		assertSandboxFullyReleased(t, ctx, h, 1)
	})

	t.Run("pr_api_failure", func(t *testing.T) {
		ctx := context.Background()
		h := newIntegrationHarness(t, "simple-fix")
		h.forge.setFailPRCreate(true)

		outcomes, err := h.runner.ProcessEvent(ctx, makeDeployFailureEvent("evt-pr-api-fail", "9001"))
		if err != nil {
			t.Fatalf("ProcessEvent: %v", err)
		}
		snap := outcomes[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "open-fix-pr" {
			t.Fatalf("status=%s affected=%s, want failed/open-fix-pr", snap.Status, snap.AffectedStage)
		}
		if len(h.forge.snapshotPRs()) != 0 {
			t.Fatalf("expected 0 recorded PRs on PR API failure, got %d", len(h.forge.snapshotPRs()))
		}
		assertSandboxFullyReleased(t, ctx, h, 1)
	})

	t.Run("cancelled_during_delayed_child", func(t *testing.T) {
		ctx := context.Background()
		gateDir := t.TempDir()
		readyFile := filepath.Join(gateDir, "child.ready")
		gateFile := filepath.Join(gateDir, "child.gate")

		h := newIntegrationHarness(t, "delegate-fix",
			fakeChildReadyEnv+"="+readyFile,
			fakeChildGateEnv+"="+gateFile,
		)

		done := make(chan []flows.EventOutcome, 1)
		go func() {
			out, _ := h.runner.ProcessEvent(ctx, makeDeployFailureEvent("evt-cancel-child", "9001"))
			done <- out
		}()

		if !waitForFile(readyFile, 15*time.Second) {
			t.Fatal("timed out waiting for child agent before cancel")
		}
		runs := h.runner.Runs()
		if len(runs) != 1 {
			t.Fatalf("expected 1 active run, got %d", len(runs))
		}
		if _, err := h.runner.Cancel(ctx, runs[0].Run.ID, "operator aborted"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}

		outcomes := <-done
		if len(outcomes) != 1 || outcomes[0].Snapshot == nil {
			t.Fatalf("cancelled outcomes = %+v", outcomes)
		}
		snap, err := h.runner.Wait(ctx, runs[0].Run.ID)
		if err != nil {
			t.Fatalf("Wait after cancel: %v", err)
		}
		if snap.Status != runner.RunCancelled {
			t.Fatalf("cancelled run status = %s, want cancelled", snap.Status)
		}
		prStage, _ := snap.Stage("open-fix-pr")
		if prStage.Status != runner.StageSkipped {
			t.Fatalf("open-fix-pr after cancel = %s, want skipped", prStage.Status)
		}
		if len(h.forge.snapshotPRs()) != 0 {
			t.Fatalf("cancelled run opened %d PRs, want 0", len(h.forge.snapshotPRs()))
		}
		assertSandboxFullyReleased(t, ctx, h, 1)
	})
}

func TestMultiBlueprintDiscoverAndProcessEventIsolation(t *testing.T) {
	ctx := context.Background()
	h := newIntegrationHarness(t, "simple-fix")

	// Register a second blueprint matching the same deployment failure with
	// distinct collection settings (no pipeline logs) and branch prefix.
	second, err := blueprint.DeploymentFailureFix()
	if err != nil {
		t.Fatalf("DeploymentFailureFix: %v", err)
	}
	second.ID = "deploy-failure-jobs-only"
	second.Nodes[0].Trigger.Collect.PipelineLogs = false
	second.Nodes[3].CreatePR.BranchPrefix = "flow/deploy-secondary/"
	if err := h.runner.Register(second); err != nil {
		t.Fatalf("Register second blueprint: %v", err)
	}

	// First Discover must match both blueprints freshly without false duplicates.
	target := trigger.DiscoveryTarget{Connection: "gh-prod", Repository: "acme/app"}
	outcomes, err := h.runner.Discover(ctx, target)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("Discover outcomes len = %d, want 2", len(outcomes))
	}
	for i, out := range outcomes {
		if !out.Matched || out.Duplicate || out.Snapshot == nil || out.Snapshot.Status != runner.RunSucceeded {
			t.Fatalf("Discover outcome[%d] = %+v, want fresh succeeded match", i, out)
		}
	}
	if outcomes[0].RunID == outcomes[1].RunID {
		t.Fatalf("expected distinct run IDs, got %q and %q", outcomes[0].RunID, outcomes[1].RunID)
	}

	// Verify each blueprint kept its own collected evidence (logs vs jobs-only).
	trig1, _ := outcomes[0].Snapshot.Trigger()
	trig2, _ := outcomes[1].Snapshot.Trigger()
	if len(trig1.Evidence) == 0 {
		t.Fatal("first blueprint expected collected pipeline log evidence")
	}
	if len(trig2.Evidence) != 0 {
		t.Fatalf("second blueprint disabled pipeline_logs, got %d evidence entries", len(trig2.Evidence))
	}

	// Second Discover pass deduplicates both blueprints cleanly.
	dupOutcomes, err := h.runner.Discover(ctx, target)
	if err != nil {
		t.Fatalf("second Discover: %v", err)
	}
	if len(dupOutcomes) != 2 || !dupOutcomes[0].Duplicate || !dupOutcomes[1].Duplicate {
		t.Fatalf("second Discover outcomes = %+v, want both duplicates", dupOutcomes)
	}
	assertSandboxFullyReleased(t, ctx, h, 2)

	// ProcessEvent with a new event also isolates each blueprint's own collected context.
	ev := makeDeployFailureEvent("evt-multi-bp-9001", "9001")
	evOutcomes, err := h.runner.ProcessEvent(ctx, ev)
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}
	if len(evOutcomes) != 2 || evOutcomes[0].Duplicate || evOutcomes[1].Duplicate {
		t.Fatalf("ProcessEvent outcomes = %+v, want 2 fresh matches", evOutcomes)
	}
	evTrig1, _ := evOutcomes[0].Snapshot.Trigger()
	evTrig2, _ := evOutcomes[1].Snapshot.Trigger()
	if len(evTrig1.Evidence) == 0 || len(evTrig2.Evidence) != 0 {
		t.Fatalf("ProcessEvent evidence isolation failed: bp1=%d bp2=%d", len(evTrig1.Evidence), len(evTrig2.Evidence))
	}
	assertSandboxFullyReleased(t, ctx, h, 4)
}

func TestFrontendExportedJSONBlueprintRunsEndToEnd(t *testing.T) {
	ctx := context.Background()

	fixturePath := filepath.Join("..", "..", "frontend", "test", "fixtures", "deployment-failure-fix.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read frontend fixture: %v", err)
	}

	// Simulate an editor export by attaching canvas positions to every node and
	// giving the flow a distinct ID so it registers cleanly via RegisterBytes.
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal frontend fixture: %v", err)
	}
	doc["id"] = "frontend-exported-autofix"
	nodes, _ := doc["nodes"].([]any)
	for i, item := range nodes {
		nodeMap, _ := item.(map[string]any)
		nodeMap["position"] = map[string]int{"x": 40 + i*310, "y": 120}
	}
	exportedJSON, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal frontend fixture with positions: %v", err)
	}

	// Build a fresh runner without pre-registering the YAML fixture and load
	// both the raw frontend fixture file and the positioned JSON export.
	h := newIntegrationHarness(t, "simple-fix")
	freshRunner, err := flows.New(flows.Config{
		Sources:   flows.StaticSources(h.forge.source("gh-prod")),
		Broker:    h.sbxEnv.broker,
		Checkouts: h.sbxEnv.checkouts,
		Agents:    h.agents,
		Trigger: flows.TriggerConfig{
			TrustedSources: []trigger.TrustedSource{
				{ID: "gh-webhooks", Connection: "gh-prod", Forge: forgeauth.GitHub},
			},
		},
		Sandbox: flows.SandboxConfig{PollInterval: 5 * time.Millisecond},
		Prompt:  flows.PromptConfig{PollInterval: 10 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("flows.New: %v", err)
	}

	if _, err := freshRunner.RegisterFile(fixturePath); err != nil {
		t.Fatalf("RegisterFile frontend fixture: %v", err)
	}
	if _, err := freshRunner.RegisterBytes(exportedJSON); err != nil {
		t.Fatalf("RegisterBytes positioned frontend JSON: %v", err)
	}

	// Run a matching event against the positioned frontend-exported blueprint.
	outcomes, err := freshRunner.ProcessEvent(ctx, makeDeployFailureEvent("evt-frontend-json-9001", "9001"))
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("outcomes len = %d, want 2", len(outcomes))
	}
	for i, out := range outcomes {
		if !out.Matched || out.Duplicate || out.Snapshot == nil || out.Snapshot.Status != runner.RunSucceeded {
			t.Fatalf("outcome[%d] = %+v, want succeeded", i, out)
		}
		if pr, ok := out.Snapshot.Proposal(); !ok || pr.TargetBranch != "trunk" {
			t.Fatalf("outcome[%d] proposal = %+v, ok=%v", i, pr, ok)
		}
	}
	if got := freshRunner.Sandbox().ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount = %d, want 0", got)
	}
}
