package runner_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func ExampleNew() {
	raw, err := os.ReadFile(filepath.Join("..", "blueprint", "testdata", "deployment-failure-fix.yaml"))
	if err != nil {
		panic(err)
	}
	bp, err := blueprint.Parse(raw)
	if err != nil {
		panic(err)
	}

	doubles := newTestDoubles()
	r := runner.New(doubles.handlers(), runner.Options{
		Observer: runner.ObserverFunc(func(ev runner.Event) {
			if ev.Kind == runner.EventStageSucceeded {
				fmt.Printf("stage succeeded: %s\n", ev.NodeID)
			}
		}),
	})
	if err := r.Register(bp); err != nil {
		panic(err)
	}

	results, err := r.Deliver(context.Background(), stage.TriggerContext{
		EventID:       "evt-example-1",
		EventType:     "forge.pipeline.completed",
		Origin:        "webhook",
		Connection:    "github-main",
		Repository:    "acme/app",
		Branch:        "main",
		DefaultBranch: true,
		Commit:        "1111111111111111111111111111111111111111",
		Pipeline:      &stage.PipelineContext{ID: "9001", Name: "deploy", Result: "failure"},
	})
	if err != nil {
		panic(err)
	}

	pr, _ := results[0].Snapshot.Proposal()
	fmt.Printf("status=%s pr=#%d\n", results[0].Snapshot.Status, pr.Number)
	// Output:
	// stage succeeded: deploy-failure
	// stage succeeded: fix-sandbox
	// stage succeeded: investigate-and-fix
	// stage succeeded: open-fix-pr
	// status=succeeded pr=#77
}
