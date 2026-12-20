package runner_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func TestMatchingEventStartsAppropriateFlowInOrder(t *testing.T) {
	deployBP := loadFixture(t)
	lintBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "ci-lint-autofix",
		Nodes: []blueprint.Node{
			{
				ID:   "lint-trigger",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event: "forge.pipeline.completed",
					Filter: blueprint.EventFilter{
						Branches:  []string{"release/**"},
						Pipelines: []string{"lint"},
						Results:   []string{"failure"},
					},
				},
			},
		},
	}

	doubles := newTestDoubles()
	recorder := &eventRecorder{}
	clock := newFakeClock()

	r := runner.New(doubles.handlers(), runner.Options{
		Observer: recorder,
		Clock:    clock.Now,
	})
	if err := r.Register(deployBP); err != nil {
		t.Fatalf("Register(deployBP): %v", err)
	}
	if err := r.Register(lintBP); err != nil {
		t.Fatalf("Register(lintBP): %v", err)
	}

	// Non-matching event (pipeline succeeded) causes zero side effects.
	successEvent := deployFailureEvent("evt-success")
	successEvent.Pipeline.Result = "success"
	results, err := r.Deliver(context.Background(), successEvent)
	if err != nil {
		t.Fatalf("Deliver(successEvent): %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 matched flows for success event, got %d", len(results))
	}
	if doubles.totalCalls() != 0 {
		t.Fatalf("expected 0 stage calls for non-matching event, got %d", doubles.totalCalls())
	}

	// Matching failed deployment on default branch starts deploy-failure-autofix only.
	results, err = r.Deliver(context.Background(), deployFailureEvent("evt-100"))
	if err != nil {
		t.Fatalf("Deliver(evt-100): %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("matched %d flows, want 1", len(results))
	}

	res := results[0]
	if res.BlueprintID != "deploy-failure-autofix" || res.RunID != "run-1" || res.Duplicate {
		t.Fatalf("unexpected delivery result: %+v", res)
	}

	wantCalls := []string{
		"deploy-failure:trigger",
		"fix-sandbox:sandbox",
		"investigate-and-fix:prompt",
		"open-fix-pr:create_pr",
		"sbx-run-1-fix-sandbox:release",
	}
	if got := doubles.callOrder(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("call order = %v, want %v", got, wantCalls)
	}

	snap, ok := r.Run(res.RunID)
	if !ok {
		t.Fatal("Run(run-1) not found")
	}
	if snap.Status != runner.RunSucceeded {
		t.Fatalf("status = %q, want succeeded", snap.Status)
	}
	if snap.Run.BlueprintID != "deploy-failure-autofix" || snap.Run.BlueprintVersion != blueprint.Version || snap.Run.Attempt != 1 {
		t.Fatalf("unexpected run identity: %+v", snap.Run)
	}
	if snap.FinishedAt.IsZero() || snap.AffectedStage != "" || snap.Error != "" {
		t.Fatalf("unexpected terminal metadata: %+v", snap)
	}

	wantStageOrder := []string{"deploy-failure", "fix-sandbox", "investigate-and-fix", "open-fix-pr"}
	gotStageOrder := make([]string, len(snap.Stages))
	for i, st := range snap.Stages {
		gotStageOrder[i] = st.NodeID
		if st.Status != runner.StageSucceeded || st.Output == nil {
			t.Fatalf("stage %s not succeeded with output: %+v", st.NodeID, st)
		}
	}
	if !reflect.DeepEqual(gotStageOrder, wantStageOrder) {
		t.Fatalf("stage order = %v, want %v", gotStageOrder, wantStageOrder)
	}

	sbxStage, _ := snap.Stage("fix-sandbox")
	if !sbxStage.Released || sbxStage.ReleaseError != "" {
		t.Fatalf("sandbox stage release status = %+v", sbxStage)
	}

	trig, ok := snap.Trigger()
	if !ok || trig.Pipeline == nil || len(trig.Pipeline.Jobs) != 2 || len(trig.Evidence) != 1 {
		t.Fatalf("unexpected resolved trigger: ok=%v %+v", ok, trig)
	}

	pr, ok := snap.Proposal()
	if !ok || pr.Number != 77 || pr.TargetBranch != "main" || !pr.Draft {
		t.Fatalf("unexpected proposal: ok=%v %+v", ok, pr)
	}

	wantEvents := []runner.EventKind{
		runner.EventRunStarted,
		runner.EventStageStarted,
		runner.EventStageSucceeded,
		runner.EventStageStarted,
		runner.EventStageSucceeded,
		runner.EventStageStarted,
		runner.EventStageSucceeded,
		runner.EventStageStarted,
		runner.EventStageSucceeded,
		runner.EventSandboxReleased,
		runner.EventRunFinished,
	}
	gotEvents := make([]runner.EventKind, 0, len(recorder.snapshot()))
	for _, ev := range recorder.snapshot() {
		gotEvents = append(gotEvents, ev.Kind)
	}
	if !reflect.DeepEqual(gotEvents, wantEvents) {
		t.Fatalf("observer events = %v, want %v", gotEvents, wantEvents)
	}
}

func TestInheritedContextAndEvidence(t *testing.T) {
	t.Run("default inheritance across all stages", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		r := runner.New(doubles.handlers(), runner.Options{})
		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		results, err := r.Deliver(context.Background(), deployFailureEvent("evt-inherit"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		if results[0].Snapshot.Status != runner.RunSucceeded {
			t.Fatalf("status = %s, err = %s", results[0].Snapshot.Status, results[0].Snapshot.Error)
		}

		if len(doubles.sandboxReqs) != 1 || len(doubles.sandboxReqs[0].Evidence) != 1 {
			t.Fatalf("sandbox evidence = %+v, want 1 trigger evidence item", doubles.sandboxReqs[0].Evidence)
		}

		promptReq := doubles.promptReqs[0]
		if promptReq.Trigger == nil || promptReq.Trigger.Pipeline == nil || len(promptReq.Trigger.Pipeline.Jobs) != 2 {
			t.Fatalf("prompt did not inherit enriched trigger context: %+v", promptReq.Trigger)
		}
		if len(promptReq.Evidence) != 1 || promptReq.Evidence[0].ID != "job-9003-log" {
			t.Fatalf("prompt evidence = %+v, want trigger log evidence", promptReq.Evidence)
		}

		prReq := doubles.prReqs[0]
		if prReq.Trigger == nil || prReq.Trigger.Repository != "acme/app" {
			t.Fatalf("create_pr did not inherit trigger context: %+v", prReq.Trigger)
		}
		if len(prReq.Evidence) != 2 {
			t.Fatalf("create_pr received %d evidence items, want 2 (trigger + fix)", len(prReq.Evidence))
		}
		if prReq.Evidence[0].Kind != stage.EvidenceLog || prReq.Evidence[1].Kind != stage.EvidenceTestResult {
			t.Fatalf("create_pr evidence order = %+v", prReq.Evidence)
		}
	})

	t.Run("prompt opts out of trigger inheritance while create_pr still inherits", func(t *testing.T) {
		bp := loadFixture(t)
		inheritFalse := false
		for i := range bp.Nodes {
			if bp.Nodes[i].ID == "investigate-and-fix" {
				bp.Nodes[i].Prompt.InheritTriggerContext = &inheritFalse
			}
		}

		doubles := newTestDoubles()
		r := runner.New(doubles.handlers(), runner.Options{})
		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		if _, err := r.Deliver(context.Background(), deployFailureEvent("evt-optout")); err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		promptReq := doubles.promptReqs[0]
		if promptReq.Trigger != nil || len(promptReq.Evidence) != 0 {
			t.Fatalf("expected prompt trigger=nil and evidence=empty, got trigger=%+v evidence=%+v", promptReq.Trigger, promptReq.Evidence)
		}

		prReq := doubles.prReqs[0]
		if prReq.Trigger == nil || len(prReq.Evidence) != 2 {
			t.Fatalf("expected create_pr to still inherit trigger and 2 evidence items, got trigger=%+v evidence=%d", prReq.Trigger, len(prReq.Evidence))
		}
	})

	t.Run("explicit trigger port wire supplies trigger even when inherit_trigger_context is false", func(t *testing.T) {
		bp := loadFixture(t)
		inheritFalse := false
		for i := range bp.Nodes {
			if bp.Nodes[i].ID == "investigate-and-fix" {
				bp.Nodes[i].Prompt.InheritTriggerContext = &inheritFalse
			}
		}
		bp.Connections = append(bp.Connections,
			blueprint.Connection{
				ID:   "trigger-to-prompt",
				From: blueprint.Endpoint{Node: "deploy-failure", Port: blueprint.PortContext},
				To:   blueprint.Endpoint{Node: "investigate-and-fix", Port: blueprint.PortTrigger},
			},
			blueprint.Connection{
				ID:   "trigger-to-pr",
				From: blueprint.Endpoint{Node: "deploy-failure", Port: blueprint.PortContext},
				To:   blueprint.Endpoint{Node: "open-fix-pr", Port: blueprint.PortTrigger},
			},
		)

		doubles := newTestDoubles()
		r := runner.New(doubles.handlers(), runner.Options{})
		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		if _, err := r.Deliver(context.Background(), deployFailureEvent("evt-explicit")); err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		if doubles.promptReqs[0].Trigger == nil || len(doubles.promptReqs[0].Evidence) != 1 {
			t.Fatalf("expected explicit trigger wire to populate prompt trigger & evidence: %+v", doubles.promptReqs[0])
		}
		if doubles.prReqs[0].Trigger == nil || len(doubles.prReqs[0].Evidence) != 2 {
			t.Fatalf("expected explicit trigger wire to populate create_pr trigger & evidence: %+v", doubles.prReqs[0])
		}
	})
}

func TestRunIsolationAndDefinitionImmutability(t *testing.T) {
	bp := loadFixture(t)
	doubles := newTestDoubles()

	// Synchronize two concurrent runs inside prompt so both are in flight simultaneously.
	var entered sync.WaitGroup
	entered.Add(2)
	releasePrompts := make(chan struct{})

	doubles.onTrigger = func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
		// Mutate config slice in handler to confirm saved blueprint is unaffected.
		req.Config.Filter.Pipelines[0] = "mutated-by-trigger"
		out := defaultTriggerResult(req)
		out.Evidence[0].Title = "log-" + req.Event.Repository + "-" + req.Event.Commit
		return out, nil
	}
	doubles.onSandbox = func(_ context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
		ref := defaultSandboxResult(req)
		// Mutate inputs after building ref to verify neither saved blueprint nor
		// upstream trigger evidence are affected.
		req.Config.Labels["flow"] = "mutated-by-sandbox"
		req.Trigger.Evidence[0].Title = "mutated-trigger-evidence"
		req.Evidence[0].Title = "mutated-inherited-evidence"
		return ref, nil
	}
	doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
		if req.Run.ID == "run-1" || req.Run.ID == "run-2" {
			entered.Done()
			<-releasePrompts
		}
		if req.Trigger == nil {
			return stage.FixResult{}, errors.New("missing inherited trigger")
		}
		wantTitle := "log-" + req.Sandbox.Repository + "-" + req.Sandbox.BaseCommit
		if req.Evidence[0].Title != wantTitle || req.Trigger.Evidence[0].Title != wantTitle {
			return stage.FixResult{}, errors.New("prompt saw mutated or cross-run evidence: " + req.Evidence[0].Title)
		}
		if req.Sandbox.Labels["flow"] != "deploy-failure-autofix" {
			return stage.FixResult{}, errors.New("sandbox label mutated: " + req.Sandbox.Labels["flow"])
		}

		// Aggressively mutate inputs after capturing fix output.
		fix := defaultFixResult(req)
		req.Trigger.Evidence[0].Title = "mutated-by-prompt"
		req.Trigger.Pipeline.Jobs[0].Name = "mutated-job"
		req.Sandbox.Labels["flow"] = "mutated-by-prompt"
		*req.Sandbox.ExpiresAt = time.Time{}
		req.Evidence[0].Title = "mutated-by-prompt"

		return fix, nil
	}
	doubles.onPR = func(_ context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
		wantTitle := "log-" + req.Trigger.Repository + "-" + req.Trigger.Commit
		if req.Evidence[0].Title != wantTitle {
			return stage.ProposalRef{}, errors.New("create_pr saw mutated trigger evidence: " + req.Evidence[0].Title)
		}
		if req.Trigger.Pipeline.Jobs[0].Name != "build" {
			return stage.ProposalRef{}, errors.New("create_pr saw mutated job name: " + req.Trigger.Pipeline.Jobs[0].Name)
		}
		req.Fix.ChangedFiles[0] = "mutated-file"
		req.Fix.Evidence[0].Title = "mutated-fix-evidence"
		return defaultProposalResult(req), nil
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Mutate caller's blueprint after registration.
	bp.Nodes[0].Trigger.Filter.Pipelines[0] = "caller-mutated"
	bp.Nodes[1].Sandbox.Labels["flow"] = "caller-mutated"
	bp.Nodes[2].Prompt.Prompt = "caller-mutated"
	bp.Nodes = nil

	evA := deployFailureEvent("evt-alpha")
	evA.Repository = "acme/alpha"
	evA.Commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	evB := deployFailureEvent("evt-beta")
	evB.Repository = "acme/beta"
	evB.Commit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	var (
		wg         sync.WaitGroup
		resA, resB []runner.DeliveryResult
		errA, errB error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		resA, errA = r.Deliver(context.Background(), evA)
	}()
	go func() {
		defer wg.Done()
		resB, errB = r.Deliver(context.Background(), evB)
	}()

	entered.Wait()
	close(releasePrompts)
	wg.Wait()

	if errA != nil || errB != nil {
		t.Fatalf("concurrent Deliver errors: A=%v B=%v", errA, errB)
	}
	if resA[0].Snapshot.Status != runner.RunSucceeded || resB[0].Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("concurrent run outcomes: A=%+v B=%+v", resA[0].Snapshot, resB[0].Snapshot)
	}

	prA, _ := resA[0].Snapshot.Proposal()
	prB, _ := resB[0].Snapshot.Proposal()
	if prA.Repository != "acme/alpha" || prB.Repository != "acme/beta" {
		t.Fatalf("cross-run contamination: prA=%+v prB=%+v", prA, prB)
	}

	// Mutating returned snapshots and Blueprints() must not affect stored state.
	resA[0].Snapshot.Stages[0].Output.Trigger.Repository = "mutated-snap"
	storedSnap, _ := r.Run(resA[0].RunID)
	storedTrig, _ := storedSnap.Trigger()
	if storedTrig.Repository != "acme/alpha" {
		t.Fatalf("snapshot mutation leaked into runner: %q", storedTrig.Repository)
	}

	savedBPs := r.Blueprints()
	if len(savedBPs) != 1 || savedBPs[0].Nodes[0].Trigger.Filter.Pipelines[0] != "deploy" {
		t.Fatalf("saved blueprint was mutated: %+v", savedBPs)
	}
	if savedBPs[0].Nodes[1].Sandbox.Labels["flow"] != "deploy-failure-autofix" {
		t.Fatalf("saved sandbox labels mutated: %+v", savedBPs[0].Nodes[1].Sandbox.Labels)
	}
	savedBPs[0].Nodes[1].Sandbox.Labels["flow"] = "mutated-copy"

	// A third run still observes the pristine blueprint definition.
	resC, err := r.Deliver(context.Background(), deployFailureEvent("evt-gamma"))
	if err != nil || resC[0].Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("third run failed: err=%v snap=%+v", err, resC)
	}
}

func TestFanOutTreeAndConcurrentBranchCompletion(t *testing.T) {
	bp := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "dual-branch-fix",
		Nodes: []blueprint.Node{
			{
				ID:   "trigger",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event: "forge.pipeline.completed",
				},
			},
			{ID: "sandbox-a", Kind: blueprint.KindSandbox, Sandbox: &blueprint.SandboxConfig{Image: "img:a"}},
			{ID: "prompt-a", Kind: blueprint.KindPrompt, Prompt: &blueprint.PromptConfig{Prompt: "fix a"}},
			{ID: "pr-a", Kind: blueprint.KindCreatePR, CreatePR: &blueprint.CreatePRConfig{Title: "fix a"}},
			{ID: "sandbox-b", Kind: blueprint.KindSandbox, Sandbox: &blueprint.SandboxConfig{Image: "img:b"}},
			{ID: "prompt-b", Kind: blueprint.KindPrompt, Prompt: &blueprint.PromptConfig{Prompt: "fix b"}},
			{ID: "pr-b", Kind: blueprint.KindCreatePR, CreatePR: &blueprint.CreatePRConfig{Title: "fix b"}},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "trigger", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "sandbox-a", Port: blueprint.PortTrigger}},
			{From: blueprint.Endpoint{Node: "sandbox-a", Port: blueprint.PortSandbox}, To: blueprint.Endpoint{Node: "prompt-a", Port: blueprint.PortSandbox}},
			{From: blueprint.Endpoint{Node: "prompt-a", Port: blueprint.PortFix}, To: blueprint.Endpoint{Node: "pr-a", Port: blueprint.PortFix}},
			{From: blueprint.Endpoint{Node: "trigger", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "sandbox-b", Port: blueprint.PortTrigger}},
			{From: blueprint.Endpoint{Node: "sandbox-b", Port: blueprint.PortSandbox}, To: blueprint.Endpoint{Node: "prompt-b", Port: blueprint.PortSandbox}},
			{From: blueprint.Endpoint{Node: "prompt-b", Port: blueprint.PortFix}, To: blueprint.Endpoint{Node: "pr-b", Port: blueprint.PortFix}},
		},
	}

	doubles := newTestDoubles()
	doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
		return stage.FixResult{}, runner.Pending("waiting for " + req.NodeID)
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp); err != nil {
		t.Fatalf("Register(fan-out): %v", err)
	}

	results, err := r.Deliver(context.Background(), deployFailureEvent("evt-fanout"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	runID := results[0].RunID
	if results[0].Snapshot.Status != runner.RunWaiting {
		t.Fatalf("status = %s, want waiting", results[0].Snapshot.Status)
	}
	if doubles.prCallCount() != 0 {
		t.Fatalf("expected 0 PR calls while prompts wait, got %d", doubles.prCallCount())
	}

	// Complete both waiting prompt branches concurrently under -race.
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, branch := range []struct {
		promptID  string
		sandboxID string
	}{
		{"prompt-a", "sbx-" + runID + "-sandbox-a"},
		{"prompt-b", "sbx-" + runID + "-sandbox-b"},
	} {
		wg.Add(1)
		go func(promptID, sandboxID string) {
			defer wg.Done()
			<-start
			fix := stage.FixResult{
				SandboxID:  sandboxID,
				Summary:    "fixed " + promptID,
				Branch:     "fix/" + promptID,
				HeadCommit: "commit-" + promptID,
			}
			_, cerr := r.CompleteStage(context.Background(), runID, promptID, stage.PortValue{
				Kind: blueprint.PortKindFix,
				Fix:  &fix,
			})
			errs <- cerr
		}(branch.promptID, branch.sandboxID)
	}
	close(start)
	wg.Wait()
	close(errs)

	for cerr := range errs {
		if cerr != nil {
			t.Fatalf("CompleteStage error: %v", cerr)
		}
	}

	finalSnap, err := r.Wait(context.Background(), runID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if finalSnap.Status != runner.RunSucceeded {
		t.Fatalf("final status = %s, want succeeded", finalSnap.Status)
	}
	if doubles.prCallCount() != 2 {
		t.Fatalf("PR calls = %d, want 2", doubles.prCallCount())
	}
	if got := doubles.releasedIDs(); len(got) != 2 {
		t.Fatalf("released sandboxes = %v, want 2", got)
	}
}

func TestMultipleMatchingFlowsStayIsolatedWhenOneFails(t *testing.T) {
	flowA := loadFixture(t)
	flowA.ID = "flow-a"

	flowB := loadFixture(t)
	flowB.ID = "flow-b"

	doubles := newTestDoubles()
	doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
		if req.Run.BlueprintID == "flow-a" {
			return stage.FixResult{}, errors.New("flow-a agent error")
		}
		return defaultFixResult(req), nil
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(flowA); err != nil {
		t.Fatalf("Register(flowA): %v", err)
	}
	if err := r.Register(flowB); err != nil {
		t.Fatalf("Register(flowB): %v", err)
	}

	results, err := r.Deliver(context.Background(), deployFailureEvent("evt-two-flows"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("matched %d flows, want 2", len(results))
	}
	if results[0].BlueprintID != "flow-a" || results[0].Snapshot.Status != runner.RunFailed || results[0].Snapshot.AffectedStage != "investigate-and-fix" {
		t.Fatalf("flow-a result = %+v", results[0])
	}
	if results[1].BlueprintID != "flow-b" || results[1].Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("flow-b result = %+v", results[1])
	}
	if doubles.prCallCount() != 1 {
		t.Fatalf("PR calls = %d, want 1 (flow-b only)", doubles.prCallCount())
	}
}

func TestAgentTreeHoldsPRUntilAllSubagentsComplete(t *testing.T) {
	bp := loadFixture(t)
	doubles := newTestDoubles()

	// Simulate a root agent spawning two sub-agents; the prompt handler returns
	// ErrPending while sub-agents are still running and only completes once the
	// full tree finishes.
	type agentTree struct {
		runID     string
		nodeID    string
		sandboxID string
		remaining int
	}
	var tree agentTree
	doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
		if !req.Config.WaitsForSubagents() {
			return stage.FixResult{}, errors.New("expected prompt to wait for sub-agents")
		}
		tree = agentTree{
			runID:     req.Run.ID,
			nodeID:    req.NodeID,
			sandboxID: req.Sandbox.ID,
			remaining: 2,
		}
		return stage.FixResult{}, runner.Pending("waiting for 2 sub-agents")
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp); err != nil {
		t.Fatalf("Register: %v", err)
	}

	res, err := r.Deliver(context.Background(), deployFailureEvent("evt-agent-tree"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if res[0].Snapshot.Status != runner.RunWaiting || doubles.prCallCount() != 0 {
		t.Fatalf("expected waiting run with 0 PRs, got status=%s pr=%d", res[0].Snapshot.Status, doubles.prCallCount())
	}

	// First sub-agent finishes; one remains, so prompt stays waiting and PR stays held.
	tree.remaining--
	snap, _ := r.Run(tree.runID)
	if snap.Status != runner.RunWaiting || doubles.prCallCount() != 0 {
		t.Fatalf("PR should remain held while sub-agent still runs: status=%s pr=%d", snap.Status, doubles.prCallCount())
	}

	// Final sub-agent and root agent finish; signal completion to advance to create_pr.
	tree.remaining--
	fix := stage.FixResult{
		AgentID:       "root-agent",
		SandboxID:     tree.sandboxID,
		Summary:       "Root and sub-agents resolved migration failure",
		Branch:        "flow/deploy-fix/" + tree.runID,
		HeadCommit:    "fedcba0987654321fedcba0987654321fedcba09",
		SubagentCount: 2,
		Evidence: []stage.Evidence{
			{ID: "sub-1", Kind: stage.EvidenceTestResult, Title: "sub-agent test suite passed"},
		},
	}
	tr, err := r.CompleteStage(context.Background(), tree.runID, tree.nodeID, stage.PortValue{
		Kind: blueprint.PortKindFix,
		Fix:  &fix,
	})
	if err != nil || !tr.Applied || tr.Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("CompleteStage after agent tree finished: err=%v tr=%+v", err, tr)
	}
	if doubles.prCallCount() != 1 {
		t.Fatalf("PR calls = %d, want 1", doubles.prCallCount())
	}
	if pr, ok := tr.Snapshot.Proposal(); !ok || pr.HeadCommit != fix.HeadCommit {
		t.Fatalf("unexpected proposal: ok=%v %+v", ok, pr)
	}
}

func TestDeliverToTargetsSingleBlueprint(t *testing.T) {
	bp1 := loadFixture(t)
	bp2 := loadFixture(t)
	bp2.ID = "deploy-failure-secondary"

	doubles := newTestDoubles()
	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp1); err != nil {
		t.Fatalf("Register bp1: %v", err)
	}
	if err := r.Register(bp2); err != nil {
		t.Fatalf("Register bp2: %v", err)
	}

	ev := deployFailureEvent("evt-targeted-1")

	// Empty and unknown blueprint IDs fail cleanly before running stages.
	if _, _, err := r.DeliverTo(context.Background(), " ", ev); !errors.Is(err, runner.ErrInvalid) {
		t.Fatalf("DeliverTo empty id err = %v, want ErrInvalid", err)
	}
	if _, _, err := r.DeliverTo(context.Background(), "missing", ev); !errors.Is(err, runner.ErrBlueprintNotFound) {
		t.Fatalf("DeliverTo unknown id err = %v, want ErrBlueprintNotFound", err)
	}

	// Nonmatching event returns matched=false without starting a run.
	nonMatch := deployFailureEvent("evt-nonmatch")
	nonMatch.DefaultBranch = false
	if _, matched, err := r.DeliverTo(context.Background(), bp1.ID, nonMatch); err != nil || matched {
		t.Fatalf("DeliverTo nonmatch = (matched=%v, err=%v), want (false, nil)", matched, err)
	}

	// Delivering to bp1 must run only bp1 and leave bp2 untouched.
	res1, matched, err := r.DeliverTo(context.Background(), bp1.ID, ev)
	if err != nil || !matched || res1.Duplicate {
		t.Fatalf("DeliverTo bp1 = (%+v, matched=%v, err=%v), want fresh match", res1, matched, err)
	}
	if res1.BlueprintID != bp1.ID || res1.Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("unexpected bp1 result: %+v", res1)
	}
	if len(r.Runs()) != 1 {
		t.Fatalf("Runs() len = %d, want 1 (bp2 must not run)", len(r.Runs()))
	}

	// Repeated targeted delivery deduplicates bp1 without starting bp2.
	dup, matched, err := r.DeliverTo(context.Background(), bp1.ID, ev)
	if err != nil || !matched || !dup.Duplicate || dup.RunID != res1.RunID {
		t.Fatalf("duplicate DeliverTo bp1 = (%+v, matched=%v, err=%v), want duplicate for %s", dup, matched, err, res1.RunID)
	}

	// Delivering the same event to bp2 now starts a fresh isolated run for bp2.
	res2, matched, err := r.DeliverTo(context.Background(), bp2.ID, ev)
	if err != nil || !matched || res2.Duplicate {
		t.Fatalf("DeliverTo bp2 = (%+v, matched=%v, err=%v), want fresh match", res2, matched, err)
	}
	if res2.BlueprintID != bp2.ID || res2.RunID == res1.RunID || res2.Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("unexpected bp2 result: %+v", res2)
	}
}
