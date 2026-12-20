package flows_test

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/flows"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

// ExampleRunner demonstrates loading the shared deployment-failure-fix
// blueprint fixture, wiring real stage implementations with fakes only at the
// external forge, compute vendor and agent CLI boundaries, and processing an
// incoming event source offline without manually advancing stages.
func ExampleRunner() {
	ctx := context.Background()

	// 1. External forge boundary (fake GitHub REST API + bare Git smart HTTP).
	forge, closeForge := newFakeForgeRaw(nil, "acme/app", "trunk")
	defer closeForge()

	testedCommit := forge.seedCommit("trunk", "seed broken deploy config", map[string]string{
		"deploy/config.env": "APP_ENV=prod\n",
	})
	forge.addPipeline(
		fakeRun{
			ID:         9001,
			WorkflowID: 42,
			Name:       "deploy",
			Title:      "deploy trunk",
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
			LogBody:    "deploy failed: missing HEALTHCHECK_TIMEOUT in deploy/config.env\n",
		},
	)

	// 2. Tool access, sandbox broker + checkouts and forge-agents manager.
	sources := flows.StaticSources(forge.source("gh-prod"))
	sbxEnv, closeEnv := newFakeSandboxEnvRaw(ctx, sources)
	defer closeEnv()

	agents, _, closeAgents := newFakeCodexAgentsRaw(ctx, sbxEnv.baseDir, "simple-fix")
	defer closeAgents()

	// 3. Construct the runnable flows.Runner and register the shared #317 fixture.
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
	})
	if err != nil {
		panic(err)
	}

	bp, err := flowRunner.RegisterDeploymentFailureFix()
	if err != nil {
		panic(err)
	}

	// 4. Supply an event source and consume incoming events automatically.
	payload, _ := json.Marshal(trigger.PipelineEventData{PipelineID: "9001"})
	source := flows.NewSliceSource(reactor.Event{
		ID:         "evt-deploy-fail-9001",
		Type:       trigger.EventPipelineCompleted,
		Origin:     reactor.OriginWebhook,
		Source:     "gh-webhooks",
		Forge:      forgeauth.GitHub,
		Connection: "gh-prod",
		Repository: "acme/app",
		Data:       payload,
	})

	summary, err := flowRunner.Consume(ctx, source)
	if err != nil {
		panic(err)
	}

	snap := summary.Outcomes[0].Snapshot
	pr, _ := snap.Proposal()
	sbxStage, _ := snap.Stage("fix-sandbox")

	fmt.Printf("blueprint=%s status=%s pr=%s#%d target=%s draft=%t sandbox_released=%t active_sandboxes=%d\n",
		bp.ID, snap.Status, pr.Repository, pr.Number, pr.TargetBranch, pr.Draft,
		sbxStage.Released, flowRunner.Sandbox().ActiveCount())

	// Output:
	// blueprint=deploy-failure-autofix status=succeeded pr=acme/app#1 target=trunk draft=true sandbox_released=true active_sandboxes=0
}
