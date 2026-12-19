package runner_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func TestDelayedCompletionHoldsSuccessorsAndAdvancesOnce(t *testing.T) {
	bp := loadFixture(t)
	doubles := newTestDoubles()
	doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
		return stage.FixResult{}, runner.Pending("waiting for agent tree (root + 2 sub-agents)")
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp); err != nil {
		t.Fatalf("Register: %v", err)
	}

	results, err := r.Deliver(context.Background(), deployFailureEvent("evt-delayed"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}

	runID := results[0].RunID
	snap := results[0].Snapshot
	if snap.Status != runner.RunWaiting {
		t.Fatalf("status = %s, want waiting", snap.Status)
	}

	promptStage, _ := snap.Stage("investigate-and-fix")
	if promptStage.Status != runner.StageWaiting || promptStage.WaitingReason != "waiting for agent tree (root + 2 sub-agents)" {
		t.Fatalf("prompt stage = %+v", promptStage)
	}

	prStage, _ := snap.Stage("open-fix-pr")
	if prStage.Status != runner.StagePending {
		t.Fatalf("open-fix-pr status = %s, want pending (held)", prStage.Status)
	}
	if doubles.prCallCount() != 0 {
		t.Fatalf("open-fix-pr invoked %d times while prompt is waiting, want 0", doubles.prCallCount())
	}
	if len(doubles.releasedIDs()) != 0 {
		t.Fatalf("sandbox released prematurely while prompt is waiting: %v", doubles.releasedIDs())
	}

	// Wrong output kind fails validation without advancing or changing waiting state.
	wrongOut := stage.PortValue{
		Kind:    blueprint.PortKindSandbox,
		Sandbox: &stage.SandboxRef{ID: "wrong"},
	}
	if _, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", wrongOut); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("CompleteStage(wrong kind) = %v, want stage.ErrInvalid", err)
	}
	if doubles.prCallCount() != 0 {
		t.Fatalf("PR created after invalid completion signal")
	}

	// Fire 16 concurrent identical completion signals; only one advances create_pr.
	fix := stage.FixResult{
		AgentID:       "agent-42",
		SandboxID:     "sbx-" + runID + "-fix-sandbox",
		Summary:       "Add missing status column to migration 042",
		Branch:        "flow/deploy-fix/" + runID,
		HeadCommit:    "abcdef1234567890abcdef1234567890abcdef12",
		SubagentCount: 2,
		Evidence: []stage.Evidence{
			{ID: "tests", Kind: stage.EvidenceTestResult, Title: "unit tests pass"},
		},
	}
	fixVal := stage.PortValue{Kind: blueprint.PortKindFix, Fix: &fix}

	const signals = 16
	start := make(chan struct{})
	resCh := make(chan runner.TransitionResult, signals)
	errCh := make(chan error, signals)

	var wg sync.WaitGroup
	for range signals {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tr, cerr := r.CompleteStage(context.Background(), runID, "investigate-and-fix", fixVal)
			if cerr != nil {
				errCh <- cerr
				return
			}
			resCh <- tr
		}()
	}
	close(start)
	wg.Wait()
	close(resCh)
	close(errCh)

	for cerr := range errCh {
		t.Fatalf("CompleteStage error: %v", cerr)
	}

	appliedCount, dupCount := 0, 0
	for tr := range resCh {
		if tr.Applied {
			appliedCount++
		}
		if tr.Duplicate {
			dupCount++
		}
	}
	if appliedCount != 1 || dupCount != signals-1 {
		t.Fatalf("applied=%d duplicate=%d, want 1 and %d", appliedCount, dupCount, signals-1)
	}

	// Sequential repeated signal after completion is also an idempotent no-op.
	repeat, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", fixVal)
	if err != nil {
		t.Fatalf("repeat CompleteStage: %v", err)
	}
	if repeat.Applied || !repeat.Duplicate || repeat.Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("unexpected repeat result: %+v", repeat)
	}

	if doubles.prCallCount() != 1 {
		t.Fatalf("create_pr invoked %d times, want exactly 1", doubles.prCallCount())
	}
	if len(doubles.releasedIDs()) != 1 {
		t.Fatalf("sandbox released %d times, want exactly 1", len(doubles.releasedIDs()))
	}
	if pr, ok := repeat.Snapshot.Proposal(); !ok || pr.HeadCommit != fix.HeadCommit {
		t.Fatalf("unexpected final proposal: ok=%v %+v", ok, pr)
	}
}

func TestDelayedCompletionWorksForAllBuiltInStageKinds(t *testing.T) {
	bp := loadFixture(t)
	doubles := newTestDoubles()
	doubles.onTrigger = func(_ context.Context, _ stage.TriggerRequest) (stage.TriggerContext, error) {
		return stage.TriggerContext{}, runner.ErrPending
	}
	doubles.onSandbox = func(_ context.Context, _ stage.SandboxRequest) (stage.SandboxRef, error) {
		return stage.SandboxRef{}, runner.Pending("provisioning vm")
	}
	doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
		return stage.FixResult{}, runner.Pending("running agent")
	}
	doubles.onPR = func(_ context.Context, _ stage.CreatePRRequest) (stage.ProposalRef, error) {
		return stage.ProposalRef{}, runner.Pending("opening pr")
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	if err := r.Register(bp); err != nil {
		t.Fatalf("Register: %v", err)
	}

	deliveries, err := r.Deliver(context.Background(), deployFailureEvent("evt-all-async"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	runID := deliveries[0].RunID

	trigOut := deployFailureEvent("evt-all-async")
	trigOut.Evidence = []stage.Evidence{{Kind: stage.EvidenceLog, Title: "async log"}}
	tr1, err := r.CompleteStage(context.Background(), runID, "deploy-failure", stage.PortValue{
		Kind:    blueprint.PortKindTrigger,
		Trigger: &trigOut,
	})
	if err != nil || !tr1.Applied || tr1.Snapshot.Status != runner.RunWaiting {
		t.Fatalf("complete trigger: err=%v tr=%+v", err, tr1)
	}

	sbxOut := stage.SandboxRef{ID: "sbx-async-1", Repository: "acme/app", BaseBranch: "main", BaseCommit: trigOut.Commit}
	tr2, err := r.CompleteStage(context.Background(), runID, "fix-sandbox", stage.PortValue{
		Kind:    blueprint.PortKindSandbox,
		Sandbox: &sbxOut,
	})
	if err != nil || !tr2.Applied || tr2.Snapshot.Status != runner.RunWaiting {
		t.Fatalf("complete sandbox: err=%v tr=%+v", err, tr2)
	}

	fixOut := stage.FixResult{SandboxID: sbxOut.ID, Summary: "fixed", Branch: "fix/1", HeadCommit: "deadbeef"}
	tr3, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", stage.PortValue{
		Kind: blueprint.PortKindFix,
		Fix:  &fixOut,
	})
	if err != nil || !tr3.Applied || tr3.Snapshot.Status != runner.RunWaiting {
		t.Fatalf("complete prompt: err=%v tr=%+v", err, tr3)
	}

	prOut := stage.ProposalRef{Repository: "acme/app", Number: 88, SourceBranch: fixOut.Branch, TargetBranch: "main"}
	tr4, err := r.CompleteStage(context.Background(), runID, "open-fix-pr", stage.PortValue{
		Kind:     blueprint.PortKindProposal,
		Proposal: &prOut,
	})
	if err != nil || !tr4.Applied || tr4.Snapshot.Status != runner.RunSucceeded {
		t.Fatalf("complete create_pr: err=%v tr=%+v", err, tr4)
	}
	if released := doubles.releasedIDs(); len(released) != 1 || released[0] != "sbx-async-1" {
		t.Fatalf("released sandboxes = %v, want [sbx-async-1]", released)
	}
}

func TestFailurePreventsPRAndIdentifiesStage(t *testing.T) {
	t.Run("trigger failure skips sandbox prompt and PR", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onTrigger = func(_ context.Context, _ stage.TriggerRequest) (stage.TriggerContext, error) {
			return stage.TriggerContext{}, errors.New("log fetch failed")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)
		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-fail-trig"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		snap := res[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "deploy-failure" {
			t.Fatalf("unexpected snap: %+v", snap)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 0 {
			t.Fatalf("expected 0 PR calls and 0 releases, got pr=%d rel=%v", doubles.prCallCount(), doubles.releasedIDs())
		}
		for _, id := range []string{"fix-sandbox", "investigate-and-fix", "open-fix-pr"} {
			if st, _ := snap.Stage(id); st.Status != runner.StageSkipped {
				t.Fatalf("stage %s status = %s, want skipped", id, st.Status)
			}
		}
	})

	t.Run("prompt failure skips PR and releases sandbox", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			return stage.FixResult{}, errors.New("agent exceeded budget")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)
		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-fail-prompt"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		snap := res[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "investigate-and-fix" || snap.Error != "agent exceeded budget" {
			t.Fatalf("unexpected snap: %+v", snap)
		}
		if prSt, _ := snap.Stage("open-fix-pr"); prSt.Status != runner.StageSkipped {
			t.Fatalf("open-fix-pr status = %s, want skipped", prSt.Status)
		}
		if doubles.prCallCount() != 0 {
			t.Fatalf("expected 0 PR calls after prompt failure, got %d", doubles.prCallCount())
		}
		if len(doubles.releasedIDs()) != 1 {
			t.Fatalf("expected sandbox release after prompt failure, got %v", doubles.releasedIDs())
		}
	})

	t.Run("invalid stage output fails affected stage without creating PR", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			return stage.FixResult{SandboxID: "s1"}, nil // missing summary, branch, head_commit
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)
		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-invalid-out"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		snap := res[0].Snapshot
		if snap.Status != runner.RunFailed || snap.AffectedStage != "investigate-and-fix" {
			t.Fatalf("unexpected snap: %+v", snap)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 {
			t.Fatalf("pr=%d released=%v, want 0 and 1", doubles.prCallCount(), doubles.releasedIDs())
		}
	})

	t.Run("delayed FailStage prevents PR and ignores late completion", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			return stage.FixResult{}, runner.Pending("agent tree active")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)
		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-fail-delayed"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		runID := res[0].RunID

		failRes, err := r.FailStage(context.Background(), runID, "investigate-and-fix", errors.New("sub-agent crashed"))
		if err != nil {
			t.Fatalf("FailStage: %v", err)
		}
		if !failRes.Applied || failRes.Duplicate || failRes.Snapshot.Status != runner.RunFailed {
			t.Fatalf("unexpected fail result: %+v", failRes)
		}
		if failRes.Snapshot.AffectedStage != "investigate-and-fix" {
			t.Fatalf("AffectedStage = %q, want investigate-and-fix", failRes.Snapshot.AffectedStage)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 {
			t.Fatalf("pr=%d released=%v, want 0 and 1", doubles.prCallCount(), doubles.releasedIDs())
		}

		// Repeated FailStage is idempotent.
		repeatFail, err := r.FailStage(context.Background(), runID, "investigate-and-fix", errors.New("sub-agent crashed"))
		if err != nil || repeatFail.Applied || !repeatFail.Duplicate {
			t.Fatalf("repeat FailStage: err=%v res=%+v", err, repeatFail)
		}

		// Late completion signal must NOT resurrect the run or create a PR.
		fix := stage.FixResult{SandboxID: "sbx-1", Summary: "late", Branch: "late", HeadCommit: "1234"}
		late, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", stage.PortValue{
			Kind: blueprint.PortKindFix,
			Fix:  &fix,
		})
		if err != nil || late.Applied || late.Snapshot.Status != runner.RunFailed {
			t.Fatalf("late CompleteStage: err=%v res=%+v", err, late)
		}
		if doubles.prCallCount() != 0 {
			t.Fatalf("PR created by late completion after failure")
		}
	})
}

func TestCancellationPreventsPRAndIdentifiesStage(t *testing.T) {
	t.Run("cancel waiting stage releases sandbox and ignores late completion", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			return stage.FixResult{}, runner.Pending("waiting on agent")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)
		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-cancel-wait"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		runID := res[0].RunID

		cancelRes, err := r.Cancel(context.Background(), runID, "operator aborted")
		if err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if !cancelRes.Applied || cancelRes.Duplicate || cancelRes.Snapshot.Status != runner.RunCancelled {
			t.Fatalf("unexpected cancel result: %+v", cancelRes)
		}
		if cancelRes.Snapshot.AffectedStage != "investigate-and-fix" || cancelRes.Snapshot.Error != "operator aborted" {
			t.Fatalf("unexpected affected stage/error: %+v", cancelRes.Snapshot)
		}
		if prSt, _ := cancelRes.Snapshot.Stage("open-fix-pr"); prSt.Status != runner.StageSkipped {
			t.Fatalf("open-fix-pr status = %s, want skipped", prSt.Status)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 {
			t.Fatalf("pr=%d released=%v, want 0 and 1", doubles.prCallCount(), doubles.releasedIDs())
		}

		// Repeated Cancel is idempotent.
		again, err := r.Cancel(context.Background(), runID, "operator aborted")
		if err != nil || again.Applied || !again.Duplicate {
			t.Fatalf("repeat Cancel: err=%v res=%+v", err, again)
		}

		// Late completion signal must not advance to create_pr.
		fix := stage.FixResult{SandboxID: "sbx-1", Summary: "late", Branch: "late", HeadCommit: "1234"}
		late, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", stage.PortValue{
			Kind: blueprint.PortKindFix,
			Fix:  &fix,
		})
		if err != nil || late.Applied || doubles.prCallCount() != 0 {
			t.Fatalf("late CompleteStage after cancel: err=%v res=%+v pr=%d", err, late, doubles.prCallCount())
		}
	})

	t.Run("concurrent cancel stops in-flight prompt and releases sandbox after unwind", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()

		promptEntered := make(chan string, 1)
		promptReturned := make(chan struct{})
		releaseObservedPromptDone := false
		var mu sync.Mutex

		doubles.onPrompt = func(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
			promptEntered <- req.Run.ID
			<-ctx.Done()
			close(promptReturned)
			return stage.FixResult{}, ctx.Err()
		}
		doubles.onRelease = func(ctx context.Context, _ stage.Run, _ stage.SandboxRef) error {
			if ctx.Err() != nil {
				return errors.New("release received cancelled context")
			}
			select {
			case <-promptReturned:
				mu.Lock()
				releaseObservedPromptDone = true
				mu.Unlock()
			default:
			}
			return nil
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)

		deliverDone := make(chan []runner.DeliveryResult, 1)
		go func() {
			res, err := r.Deliver(context.Background(), deployFailureEvent("evt-cancel-inflight"))
			if err != nil {
				t.Errorf("Deliver: %v", err)
			}
			deliverDone <- res
		}()

		runID := <-promptEntered
		cancelRes, err := r.Cancel(context.Background(), runID, "stop now")
		if err != nil || !cancelRes.Applied {
			t.Fatalf("Cancel: err=%v res=%+v", err, cancelRes)
		}

		settled, err := r.Wait(context.Background(), runID)
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		<-deliverDone

		if settled.Status != runner.RunCancelled || settled.AffectedStage != "investigate-and-fix" {
			t.Fatalf("settled snapshot = %+v", settled)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 {
			t.Fatalf("pr=%d released=%v, want 0 and 1", doubles.prCallCount(), doubles.releasedIDs())
		}
		mu.Lock()
		releasedAfterPrompt := releaseObservedPromptDone
		mu.Unlock()
		if !releasedAfterPrompt {
			t.Fatal("sandbox was released before in-flight prompt exited")
		}
		if len(settled.CleanupErrors) != 0 {
			t.Fatalf("unexpected cleanup errors: %v", settled.CleanupErrors)
		}
	})

	t.Run("observer cancelling inside EventStageStarted prevents PR without deadlocking", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		var r *runner.Runner

		r = runner.New(doubles.handlers(), runner.Options{
			Observer: runner.ObserverFunc(func(ev runner.Event) {
				if ev.Kind == runner.EventStageStarted && ev.NodeID == "open-fix-pr" {
					_, _ = r.Cancel(context.Background(), ev.Run.ID, "blocked by policy observer")
				}
			}),
		})
		_ = r.Register(bp)

		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-observer-cancel"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		snap := res[0].Snapshot
		if snap.Status != runner.RunCancelled || snap.AffectedStage != "open-fix-pr" {
			t.Fatalf("unexpected snap: %+v", snap)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 {
			t.Fatalf("pr=%d released=%v, want 0 and 1", doubles.prCallCount(), doubles.releasedIDs())
		}
	})

	t.Run("sandbox release error is recorded without dropping PR outcome", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onRelease = func(_ context.Context, _ stage.Run, _ stage.SandboxRef) error {
			return errors.New("provider timeout during destroy")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)

		res, err := r.Deliver(context.Background(), deployFailureEvent("evt-rel-err"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}

		snap := res[0].Snapshot
		if snap.Status != runner.RunSucceeded {
			t.Fatalf("status = %s, want succeeded", snap.Status)
		}
		if len(snap.CleanupErrors) != 1 {
			t.Fatalf("CleanupErrors = %v, want 1 error", snap.CleanupErrors)
		}
		sbxSt, _ := snap.Stage("fix-sandbox")
		if !sbxSt.Released || sbxSt.ReleaseError == "" {
			t.Fatalf("sandbox stage = %+v, want Released=true and ReleaseError set", sbxSt)
		}
	})

	t.Run("caller context cancellation mid-run stops prompt skips PR and releases sandbox", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		deliverCtx, cancelDeliver := context.WithCancel(context.Background())

		doubles.onPrompt = func(ctx context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			cancelDeliver()
			<-ctx.Done()
			return stage.FixResult{}, ctx.Err()
		}
		doubles.onRelease = func(ctx context.Context, _ stage.Run, _ stage.SandboxRef) error {
			if ctx.Err() != nil {
				return errors.New("expected non-cancelled release context")
			}
			return nil
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)

		res, err := r.Deliver(deliverCtx, deployFailureEvent("evt-ctx-cancel"))
		if err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		snap := res[0].Snapshot
		if snap.Status != runner.RunCancelled || snap.AffectedStage != "investigate-and-fix" {
			t.Fatalf("unexpected snap: %+v", snap)
		}
		if doubles.prCallCount() != 0 || len(doubles.releasedIDs()) != 1 || len(snap.CleanupErrors) != 0 {
			t.Fatalf("pr=%d released=%v cleanupErrs=%v", doubles.prCallCount(), doubles.releasedIDs(), snap.CleanupErrors)
		}
	})

	t.Run("cancel racing with sandbox Prepare still releases newly provisioned sandbox", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		inPrepare := make(chan string, 1)
		allowPrepareReturn := make(chan struct{})

		doubles.onSandbox = func(_ context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
			inPrepare <- req.Run.ID
			<-allowPrepareReturn
			// Provider finishes creating the sandbox right after Cancel was requested.
			return defaultSandboxResult(req), nil
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)

		deliverDone := make(chan struct{})
		go func() {
			defer close(deliverDone)
			_, _ = r.Deliver(context.Background(), deployFailureEvent("evt-sbx-race"))
		}()

		runID := <-inPrepare
		if _, err := r.Cancel(context.Background(), runID, "aborted during sandbox prepare"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		close(allowPrepareReturn)
		<-deliverDone

		settled, err := r.Wait(context.Background(), runID)
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if settled.Status != runner.RunCancelled || settled.AffectedStage != "fix-sandbox" {
			t.Fatalf("settled = %+v", settled)
		}
		if doubles.prCallCount() != 0 {
			t.Fatalf("PR calls = %d, want 0", doubles.prCallCount())
		}
		if got := doubles.releasedIDs(); len(got) != 1 {
			t.Fatalf("leaked sandbox: released = %v, want 1 release", got)
		}
	})
}

func TestRepeatedDeliveryDeduplicationAndRunLifetime(t *testing.T) {
	t.Run("concurrent and repeated delivery for same flow and event runs once", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
			return stage.FixResult{}, runner.Pending("waiting")
		}

		r := runner.New(doubles.handlers(), runner.Options{})
		_ = r.Register(bp)

		const deliveries = 16
		start := make(chan struct{})
		resCh := make(chan runner.DeliveryResult, deliveries)
		errCh := make(chan error, deliveries)

		var wg sync.WaitGroup
		for range deliveries {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				list, err := r.Deliver(context.Background(), deployFailureEvent("evt-dup-1"))
				if err != nil {
					errCh <- err
					return
				}
				resCh <- list[0]
			}()
		}
		close(start)
		wg.Wait()
		close(resCh)
		close(errCh)

		for err := range errCh {
			t.Fatalf("Deliver error: %v", err)
		}

		fresh, dup := 0, 0
		var runID string
		for dr := range resCh {
			if runID == "" {
				runID = dr.RunID
			} else if dr.RunID != runID {
				t.Fatalf("got multiple run IDs %q and %q for same event", runID, dr.RunID)
			}
			if dr.Duplicate {
				dup++
			} else {
				fresh++
			}
		}
		if fresh != 1 || dup != deliveries-1 {
			t.Fatalf("fresh=%d dup=%d, want 1 and %d", fresh, dup, deliveries-1)
		}

		// Complete the run and deliver the same event again while retained: still deduplicates.
		fix := stage.FixResult{SandboxID: "sbx-" + runID + "-fix-sandbox", Summary: "ok", Branch: "fix/1", HeadCommit: "abc"}
		if _, err := r.CompleteStage(context.Background(), runID, "investigate-and-fix", stage.PortValue{
			Kind: blueprint.PortKindFix,
			Fix:  &fix,
		}); err != nil {
			t.Fatalf("CompleteStage: %v", err)
		}

		afterDone, err := r.Deliver(context.Background(), deployFailureEvent("evt-dup-1"))
		if err != nil {
			t.Fatalf("Deliver after completion: %v", err)
		}
		if !afterDone[0].Duplicate || afterDone[0].RunID != runID || afterDone[0].Snapshot.Status != runner.RunSucceeded {
			t.Fatalf("unexpected delivery after completion: %+v", afterDone[0])
		}
		if doubles.prCallCount() != 1 {
			t.Fatalf("PR created %d times, want 1", doubles.prCallCount())
		}
	})

	t.Run("bounded MaxCompletedRuns retains active runs and evicts oldest terminal run", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
			if req.Trigger.EventID == "evt-active" {
				return stage.FixResult{}, runner.Pending("keep active")
			}
			return defaultFixResult(req), nil
		}

		r := runner.New(doubles.handlers(), runner.Options{MaxCompletedRuns: 2})
		_ = r.Register(bp)

		activeRes, err := r.Deliver(context.Background(), deployFailureEvent("evt-active"))
		if err != nil {
			t.Fatalf("Deliver(active): %v", err)
		}
		activeID := activeRes[0].RunID

		// Active run cannot be forgotten.
		if err := r.Forget(activeID); !errors.Is(err, runner.ErrRunActive) {
			t.Fatalf("Forget(active) = %v, want ErrRunActive", err)
		}

		done1, _ := r.Deliver(context.Background(), deployFailureEvent("evt-done-1"))
		done2, _ := r.Deliver(context.Background(), deployFailureEvent("evt-done-2"))
		done3, _ := r.Deliver(context.Background(), deployFailureEvent("evt-done-3"))

		// Active run MUST still be retained; done1 evicted; done2 and done3 retained.
		if _, ok := r.Run(activeID); !ok {
			t.Fatal("active run was unexpectedly evicted")
		}
		if _, ok := r.Run(done1[0].RunID); ok {
			t.Fatal("oldest completed run should have been evicted")
		}
		if _, ok := r.Run(done2[0].RunID); !ok {
			t.Fatal("done2 should still be retained")
		}
		if _, ok := r.Run(done3[0].RunID); !ok {
			t.Fatal("done3 should still be retained")
		}
		if len(r.Runs()) != 3 {
			t.Fatalf("Runs() len = %d, want 3 (1 active + 2 completed)", len(r.Runs()))
		}

		// Re-delivering evicted event starts a fresh run.
		redelivered, err := r.Deliver(context.Background(), deployFailureEvent("evt-done-1"))
		if err != nil {
			t.Fatalf("redeliver evicted event: %v", err)
		}
		if redelivered[0].Duplicate || redelivered[0].RunID == done1[0].RunID {
			t.Fatalf("expected fresh run after eviction, got %+v", redelivered[0])
		}

		// ClearCompleted removes only finished runs, preserving the active run.
		removed := r.ClearCompleted()
		if removed != 2 {
			t.Fatalf("ClearCompleted() = %d, want 2", removed)
		}
		if _, ok := r.Run(activeID); !ok {
			t.Fatal("active run removed by ClearCompleted")
		}

		// Cancel and Forget the active run.
		if _, err := r.Cancel(context.Background(), activeID, "cleanup"); err != nil {
			t.Fatalf("Cancel(active): %v", err)
		}
		if err := r.Forget(activeID); err != nil {
			t.Fatalf("Forget(cancelled): %v", err)
		}
		if len(r.Runs()) != 0 {
			t.Fatalf("expected 0 retained runs, got %d", len(r.Runs()))
		}
	})

	t.Run("repeated delivery deduplicates failed and cancelled runs while retained", func(t *testing.T) {
		bp := loadFixture(t)
		doubles := newTestDoubles()
		doubles.onPrompt = func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
			if req.Trigger.EventID == "evt-fail-dup" {
				return stage.FixResult{}, errors.New("agent failed")
			}
			return stage.FixResult{}, runner.Pending("waiting")
		}

		r := runner.New(doubles.handlers(), runner.Options{MaxCompletedRuns: -1})
		_ = r.Register(bp)

		// Failed run deduplicates repeated delivery.
		failRes, err := r.Deliver(context.Background(), deployFailureEvent("evt-fail-dup"))
		if err != nil || failRes[0].Snapshot.Status != runner.RunFailed {
			t.Fatalf("initial failed delivery: err=%v res=%+v", err, failRes)
		}
		callsAfterFail := doubles.totalCalls()
		dupFail, err := r.Deliver(context.Background(), deployFailureEvent("evt-fail-dup"))
		if err != nil || !dupFail[0].Duplicate || dupFail[0].RunID != failRes[0].RunID || doubles.totalCalls() != callsAfterFail {
			t.Fatalf("duplicate failed delivery: err=%v res=%+v calls=%d/%d", err, dupFail, doubles.totalCalls(), callsAfterFail)
		}

		// Cancelled run deduplicates repeated delivery.
		waitRes, err := r.Deliver(context.Background(), deployFailureEvent("evt-cancel-dup"))
		if err != nil {
			t.Fatalf("initial waiting delivery: %v", err)
		}
		if _, err := r.Cancel(context.Background(), waitRes[0].RunID, "cancelled"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		callsAfterCancel := doubles.totalCalls()
		dupCancel, err := r.Deliver(context.Background(), deployFailureEvent("evt-cancel-dup"))
		if err != nil || !dupCancel[0].Duplicate || dupCancel[0].Snapshot.Status != runner.RunCancelled || doubles.totalCalls() != callsAfterCancel {
			t.Fatalf("duplicate cancelled delivery: err=%v res=%+v", err, dupCancel)
		}

		// Wait with cancelled context on a waiting run returns ctx.Err().
		stillWaiting, err := r.Deliver(context.Background(), deployFailureEvent("evt-wait-ctx"))
		if err != nil {
			t.Fatalf("Deliver(wait-ctx): %v", err)
		}
		waitCtx, cancelWait := context.WithCancel(context.Background())
		cancelWait()
		if _, err := r.Wait(waitCtx, stillWaiting[0].RunID); !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait(cancelledCtx) = %v, want context.Canceled", err)
		}
	})
}

func TestSignalAndDeliveryProtocolErrors(t *testing.T) {
	bp := loadFixture(t)
	doubles := newTestDoubles()
	doubles.onPrompt = func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
		return stage.FixResult{}, runner.Pending("waiting")
	}

	r := runner.New(doubles.handlers(), runner.Options{})
	_ = r.Register(bp)

	// Invalid event rejected before touching any flow.
	if _, err := r.Deliver(context.Background(), stage.TriggerContext{}); !errors.Is(err, stage.ErrInvalid) {
		t.Fatalf("Deliver(empty) = %v, want stage.ErrInvalid", err)
	}

	// Pre-cancelled context fails before creating any run.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Deliver(cancelledCtx, deployFailureEvent("evt-precancel")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Deliver(cancelledCtx) = %v, want context.Canceled", err)
	}
	if len(r.Runs()) != 0 {
		t.Fatalf("expected 0 runs after pre-cancelled delivery, got %d", len(r.Runs()))
	}

	// Unknown run errors.
	if _, err := r.CompleteStage(context.Background(), "missing", "p", stage.PortValue{}); !errors.Is(err, runner.ErrRunNotFound) {
		t.Fatalf("CompleteStage(missing) = %v, want ErrRunNotFound", err)
	}
	if _, err := r.FailStage(context.Background(), "missing", "p", errors.New("boom")); !errors.Is(err, runner.ErrRunNotFound) {
		t.Fatalf("FailStage(missing) = %v, want ErrRunNotFound", err)
	}
	if _, err := r.Cancel(context.Background(), "missing", "stop"); !errors.Is(err, runner.ErrRunNotFound) {
		t.Fatalf("Cancel(missing) = %v, want ErrRunNotFound", err)
	}
	if _, err := r.Wait(context.Background(), "missing"); !errors.Is(err, runner.ErrRunNotFound) {
		t.Fatalf("Wait(missing) = %v, want ErrRunNotFound", err)
	}
	if err := r.Forget("missing"); !errors.Is(err, runner.ErrRunNotFound) {
		t.Fatalf("Forget(missing) = %v, want ErrRunNotFound", err)
	}

	// Start a waiting run and test stage-level protocol errors.
	res, err := r.Deliver(context.Background(), deployFailureEvent("evt-proto"))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	runID := res[0].RunID

	if _, err := r.CompleteStage(context.Background(), runID, "no-such-node", stage.PortValue{}); !errors.Is(err, runner.ErrStageNotFound) {
		t.Fatalf("CompleteStage(unknown stage) = %v, want ErrStageNotFound", err)
	}
	if _, err := r.CompleteStage(context.Background(), runID, "open-fix-pr", stage.PortValue{}); !errors.Is(err, runner.ErrStageNotWaiting) {
		t.Fatalf("CompleteStage(pending stage) = %v, want ErrStageNotWaiting", err)
	}
	if _, err := r.FailStage(context.Background(), runID, "investigate-and-fix", nil); !errors.Is(err, runner.ErrInvalid) {
		t.Fatalf("FailStage(nil cause) = %v, want ErrInvalid", err)
	}
	if _, err := r.FailStage(context.Background(), runID, "open-fix-pr", errors.New("boom")); !errors.Is(err, runner.ErrStageNotWaiting) {
		t.Fatalf("FailStage(pending stage) = %v, want ErrStageNotWaiting", err)
	}

	// Bad custom IDGenerator returns ErrInvalid.
	badIDRunner := runner.New(doubles.handlers(), runner.Options{
		IDGenerator: func(_, _ string) string { return "   " },
	})
	_ = badIDRunner.Register(bp)
	if _, err := badIDRunner.Deliver(context.Background(), deployFailureEvent("evt-bad-id")); !errors.Is(err, runner.ErrInvalid) {
		t.Fatalf("Deliver(empty IDGenerator) = %v, want ErrInvalid", err)
	}
}
