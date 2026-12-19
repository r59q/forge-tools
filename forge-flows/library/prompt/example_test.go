package prompt_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func ExampleStage() {
	ctx := context.Background()
	baseCommit := strings.Repeat("1", 40)
	headCommit := strings.Repeat("2", 40)

	// Simulate forge-agents sessions without a model account.
	agents := newFakeAgentManager()

	st, err := prompt.New(prompt.Options{
		Agents:       agents,
		PollInterval: 5 * time.Millisecond,
		Inspector: prompt.FixInspectorFunc(func(_ context.Context, req stage.PromptRequest, _ agent.Agent) (prompt.FixInspection, error) {
			return prompt.FixInspection{
				Branch:       "forge-flows/fix/run-1",
				BaseCommit:   req.Sandbox.BaseCommit,
				HeadCommit:   headCommit,
				ChangedFiles: []string{"deploy.yaml"},
			}, nil
		}),
	})
	if err != nil {
		panic(err)
	}

	req := stage.PromptRequest{
		Run:    stage.Run{ID: "run-1", BlueprintID: "deploy-failure-autofix"},
		NodeID: "investigate-and-fix",
		Config: blueprint.PromptConfig{
			Prompt:     "Inspect the failed deployment logs and fix deploy.yaml.",
			Client:     claude.Name,
			PolicyMode: adapter.ModeEdit,
		},
		Sandbox: stage.SandboxRef{
			ID:         "sbx-1",
			WorkDir:    "/workspace/run-1",
			Repository: "acme/app",
			BaseBranch: "main",
			BaseCommit: baseCommit,
		},
		Trigger: sampleTrigger(baseCommit),
	}

	execHandle, err := st.Start(ctx, req)
	if err != nil {
		panic(err)
	}

	// Complete the simulated root agent turn successfully.
	root, _ := agents.Get(ctx, execHandle.AgentID())
	root.State = agent.StateIdle
	root.ResultStatus = transcript.StatusSuccess
	root.Result = "Fixed deploy.yaml migration config"
	agents.appendEvent(root.ID, transcript.Event{Kind: transcript.KindResult, Turn: 1, Status: transcript.StatusSuccess, Text: root.Result})
	agents.setAgent(root)

	fix, err := execHandle.Wait(ctx)
	if err != nil {
		panic(err)
	}

	fmt.Printf("sandbox=%s branch=%s changed=%v summary=%s\n", fix.SandboxID, fix.Branch, fix.ChangedFiles, fix.Summary)

	// Output:
	// sandbox=sbx-1 branch=forge-flows/fix/run-1 changed=[deploy.yaml] summary=Fixed deploy.yaml migration config
}
