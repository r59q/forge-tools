package agent_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/agy"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/mcp"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

func agyResult(convID, text string) string {
	return fmt.Sprintf(
		`{"event":"result","result":{"conversation_id":%q,"status":"SUCCESS","response":%q,"num_turns":1}}`,
		convID, text,
	)
}

func TestAgyScopedMCPAskAndChildDelegation(t *testing.T) {
	h := start(t, agent.Bounds{})
	parent := h.create(t, agent.Spec{
		Client: agy.Name,
		Model:  "gemini-4-neon",
		Effort: "high",
		Policy: adapter.Policy{Mode: adapter.ModeEdit},
	})
	h.named(t, "agy-child",
		`{"fake":"ask","question":"Confirm child step?"}`,
		`{"fake":"approve","tool":"run_command","input":{"CommandLine":"rm -rf /"}}`,
		agyResult("child-conv-1", "child done"),
	)
	h.named(t, "agy-parent",
		`{"fake":"ask","question":"Which target?"}`,
		spawn("child-1", "agy-child", "none"),
		`{"fake":"mcp","tool":"list_agents","alias":"listed"}`,
		`{"fake":"mcp","tool":"wait_agents","alias":"waited","children":["child-1"]}`,
		`{"fake":"mcp","tool":"stop_agent","alias":"stopped","children":["child-1"]}`,
		agyResult("parent-conv-1", "parent done"),
	)

	h.send(t, parent.ID, "@fake agy-parent")
	h.wait(t, parent.ID, agent.StateWaitingInput)
	parentReq := last(h.events(t, parent.ID))
	if parentReq.Kind != transcript.KindInputRequest ||
		parentReq.RequestKind != transcript.RequestQuestion ||
		parentReq.Text != "Which target?" {
		t.Fatalf("parent request = %+v", parentReq)
	}
	if _, err := h.Answer(t.Context(), parent.ID, parentReq.RequestID, "staging", false); err != nil {
		t.Fatal(err)
	}

	child := h.wait(t, childID(t, h, "child-1"), agent.StateWaitingInput)
	if child.Client != agy.Name || child.Model != "gemini-4-neon" || child.Effort != "high" {
		t.Fatalf("child inherited config = %+v", child)
	}
	childReq := last(h.events(t, child.ID))
	if childReq.RequestKind != transcript.RequestQuestion || childReq.Text != "Confirm child step?" {
		t.Fatalf("child request = %+v", childReq)
	}
	if _, err := h.Answer(t.Context(), child.ID, childReq.RequestID, "proceed", false); err != nil {
		t.Fatal(err)
	}

	parent = h.wait(t, parent.ID, agent.StateIdle)
	if parent.Session != "parent-conv-1" || parent.Result != "parent done" || parent.Error != "" {
		t.Fatalf("parent finished = %+v", parent)
	}
	if got := response[mcp.Wait](t, h, "waited"); len(got.Children) != 1 || got.Children[0].Result != "child done" {
		t.Fatalf("waited = %+v", got)
	}
	if listed := response[[]mcp.Child](t, h, "listed"); len(listed) != 1 || listed[0].ID != child.ID {
		t.Fatalf("listed = %+v", listed)
	}
	if got := response[mcp.Child](t, h, "stopped"); got.State != string(agent.StateStopped) {
		t.Fatalf("stopped = %+v", got)
	}
	if answers := read(t, filepath.Join(parent.Workspace.Path, "answers")); answers != "staging\n" {
		t.Errorf("parent answers = %q, want %q", answers, "staging\n")
	}
	// Permission approval tool must not be exposed when Policy.Ask is unsupported.
	if answers := read(t, filepath.Join(child.Workspace.Path, "answers")); !strings.Contains(answers, "proceed\n") ||
		!strings.Contains(answers, "error: unknown tool") {
		t.Errorf("child answers = %q", answers)
	}
	// Secrets and per-turn MCP files must never be written inside the workspace.
	for _, dir := range []string{parent.Workspace.Path, child.Workspace.Path} {
		if _, err := os.Stat(filepath.Join(dir, ".agents")); !os.IsNotExist(err) {
			t.Errorf("workspace %s unexpectedly contains .agents: %v", dir, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
			t.Errorf("workspace %s unexpectedly contains settings.json: %v", dir, err)
		}
	}
}

func TestAgyMalformedOutputPreservedInRaw(t *testing.T) {
	h := start(t, agent.Bounds{})
	h.fixture(t, 1, agy.Name, "error")
	a := h.create(t, agent.Spec{Client: agy.Name, Policy: adapter.Policy{Mode: adapter.ModeReadOnly}})
	h.send(t, a.ID, "check error")
	a = h.wait(t, a.ID, agent.StateIdle)
	if a.Session != "7a8b9c0d-1e2f-4a3b-8c4d-5e6f7a8b9c0e" || a.ResultStatus != transcript.StatusError ||
		!strings.Contains(a.Error, "API key not valid") {
		t.Fatalf("agent after error = %+v", a)
	}
	if k := kinds(h.events(t, a.ID)); k != "message error result" {
		t.Errorf("events = %s", k)
	}
	out, err := h.Output(t.Context(), a.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out.Stdout), "warning: --mode auto is not available") {
		t.Errorf("malformed stdout line not preserved in raw output: %q", out.Stdout)
	}
	// Turn 1 invocation must never pass --conversation or --continue.
	if args := read(t, filepath.Join(a.Workspace.Path, "args-1")); strings.Contains(args, "--conversation") ||
		strings.Contains(args, "--continue") {
		t.Errorf("turn 1 unexpectedly resumed:\n%s", args)
	}
}
