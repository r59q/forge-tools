package flows_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/flows"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

func TestNewConfigValidation(t *testing.T) {
	if _, err := flows.New(flows.Config{}); !errors.Is(err, flows.ErrInvalid) {
		t.Fatalf("empty config err = %v, want ErrInvalid", err)
	}

	if _, err := flows.New(flows.Config{
		Connector: &connector.Client{},
		Sources:   flows.StaticSources(),
	}); !errors.Is(err, flows.ErrInvalid) {
		t.Fatalf("both Connector and Sources err = %v, want ErrInvalid", err)
	}

	revs, err := sandbox.NewLocalSource(map[string]string{"acme/app": t.TempDir()})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}
	coMgr, err := checkouts.New(context.Background(), t.TempDir(), &checkouts.MemoryStore{}, flows.ResolveGitFromSources(flows.StaticSources()))
	if err != nil {
		t.Fatalf("checkouts.Open: %v", err)
	}
	if _, err := flows.New(flows.Config{
		Sources:   flows.StaticSources(),
		Checkouts: coMgr,
		Revisions: revs,
	}); !errors.Is(err, flows.ErrInvalid) {
		t.Fatalf("both Checkouts and Revisions err = %v, want ErrInvalid", err)
	}
}

func TestRegisterMissingStageHandlersRejected(t *testing.T) {
	r, err := flows.New(flows.Config{
		Sources: flows.StaticSources(),
	})
	if err != nil {
		t.Fatalf("flows.New: %v", err)
	}

	if _, err := r.RegisterDeploymentFailureFix(); !errors.Is(err, runner.ErrMissingHandler) {
		t.Fatalf("RegisterDeploymentFailureFix without sandbox/prompt/pr err = %v, want ErrMissingHandler", err)
	}
}

func TestRegisterFileAndBytes(t *testing.T) {
	raw, err := blueprint.DeploymentFailureFixYAML()
	if err != nil {
		t.Fatalf("DeploymentFailureFixYAML: %v", err)
	}

	bpFile := filepath.Join(t.TempDir(), "flow.yaml")
	if err := os.WriteFile(bpFile, raw, 0o600); err != nil {
		t.Fatalf("write blueprint file: %v", err)
	}

	h := newIntegrationHarness(t, "simple-fix")
	// Harness already registered deploy-failure-autofix, so registering the same ID fails.
	if _, err := h.runner.RegisterFile(bpFile); !errors.Is(err, runner.ErrDuplicateBlueprint) {
		t.Fatalf("duplicate RegisterFile err = %v, want ErrDuplicateBlueprint", err)
	}

	if _, err := h.runner.RegisterFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("RegisterFile on missing path should fail")
	}

	if len(h.runner.Blueprints()) != 1 {
		t.Fatalf("Blueprints() len = %d, want 1", len(h.runner.Blueprints()))
	}
}

func TestEventSourcesAndForgetClearCompleted(t *testing.T) {
	ctx := context.Background()

	// ChannelSource reads events until closed and respects context cancellation.
	ch := make(chan reactor.Event, 2)
	ch <- reactor.Event{ID: "e1"}
	ch <- reactor.Event{ID: "e2"}
	close(ch)

	src := flows.NewChannelSource(ch)
	ev1, err := src.Next(ctx)
	if err != nil || ev1.ID != "e1" {
		t.Fatalf("first Next = (%+v, %v), want e1", ev1, err)
	}
	ev2, err := src.Next(ctx)
	if err != nil || ev2.ID != "e2" {
		t.Fatalf("second Next = (%+v, %v), want e2", ev2, err)
	}
	if _, err := src.Next(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("closed channel Next err = %v, want io.EOF", err)
	}

	// Nil channel yields io.EOF immediately.
	if _, err := flows.NewChannelSource(nil).Next(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("nil channel Next err = %v, want io.EOF", err)
	}

	// Cancelled context stops SliceSource and ChannelSource.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := flows.NewSliceSource(reactor.Event{ID: "e1"}).Next(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled SliceSource err = %v, want context.Canceled", err)
	}
	blockCh := make(chan reactor.Event)
	if _, err := flows.NewChannelSource(blockCh).Next(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ChannelSource err = %v, want context.Canceled", err)
	}

	// Consume rejects nil source.
	r, err := flows.New(flows.Config{Sources: flows.StaticSources()})
	if err != nil {
		t.Fatalf("flows.New: %v", err)
	}
	if _, err := r.Consume(ctx, nil); !errors.Is(err, flows.ErrInvalid) {
		t.Fatalf("Consume(nil) err = %v, want ErrInvalid", err)
	}

	// ResolveGitFromSources validates missing connection and missing git remote.
	resolve := flows.ResolveGitFromSources(flows.StaticSources(flows.Source{ID: "rest-only"}))
	if _, err := resolve(ctx, "rest-only"); !errors.Is(err, flows.ErrInvalid) {
		t.Fatalf("ResolveGitFromSources without git err = %v, want ErrInvalid", err)
	}
	if _, err := resolve(ctx, "unknown"); !errors.Is(err, checkouts.ErrNotFound) {
		t.Fatalf("ResolveGitFromSources unknown err = %v, want checkouts.ErrNotFound", err)
	}
}

func TestForgetAndClearCompletedAllowReprocessing(t *testing.T) {
	ctx := context.Background()
	h := newIntegrationHarness(t, "simple-fix")
	ev := makeDeployFailureEvent("evt-forget-9001", "9001")

	out1, err := h.runner.ProcessEvent(ctx, ev)
	if err != nil {
		t.Fatalf("first ProcessEvent: %v", err)
	}
	runID := out1[0].RunID
	if _, ok := h.runner.Run(runID); !ok {
		t.Fatalf("Run(%q) not found", runID)
	}

	if err := h.runner.Forget(runID); err != nil {
		t.Fatalf("Forget(%q): %v", runID, err)
	}
	if _, ok := h.runner.Run(runID); ok {
		t.Fatalf("Run(%q) still present after Forget", runID)
	}

	// Re-delivering after Forget starts a new run; idempotent PR handling reuses the open PR.
	out2, err := h.runner.ProcessEvent(ctx, ev)
	if err != nil {
		t.Fatalf("ProcessEvent after Forget: %v", err)
	}
	if len(out2) != 1 || out2[0].Duplicate || out2[0].RunID == runID {
		t.Fatalf("outcome after Forget = %+v, want fresh run id != %s", out2, runID)
	}
	if removed := h.runner.ClearCompleted(); removed != 1 {
		t.Fatalf("ClearCompleted() = %d, want 1", removed)
	}
	if len(h.runner.Runs()) != 0 {
		t.Fatalf("Runs() after ClearCompleted = %d, want 0", len(h.runner.Runs()))
	}
}
