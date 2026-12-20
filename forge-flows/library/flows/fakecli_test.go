package flows_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
)

const (
	fakeCodexEnv      = "FORGE_FLOWS_E2E_FAKE_CODEX"
	fakeCodexStateEnv = "FORGE_FLOWS_E2E_STATE_DIR"
	fakeCodexModeEnv  = "FORGE_FLOWS_E2E_MODE"
	fakeChildGateEnv  = "FORGE_FLOWS_E2E_CHILD_GATE"
	fakeChildReadyEnv = "FORGE_FLOWS_E2E_CHILD_READY"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeCodexEnv) != "" {
		os.Exit(runFakeCodexCLI())
	}
	os.Exit(m.Run())
}

// newFakeCodexAgents wires a real forge-agents Manager with the real codex
// adapter, real loopback MCP server and real workspace.Local rooted at
// sandboxBaseDir, replacing only the external codex binary with this test
// binary running runFakeCodexCLI.
func newFakeCodexAgents(
	t testing.TB,
	ctx context.Context,
	sandboxBaseDir string,
	mode string,
	extraEnv ...string,
) (*agent.Manager, string) {
	t.Helper()
	mgr, stateDir, cleanup := newFakeCodexAgentsRaw(ctx, sandboxBaseDir, mode, extraEnv...)
	t.Cleanup(cleanup)
	return mgr, stateDir
}

func newFakeCodexAgentsRaw(
	ctx context.Context,
	sandboxBaseDir string,
	mode string,
	extraEnv ...string,
) (*agent.Manager, string, func()) {
	bin, err := os.Executable()
	if err != nil {
		panic(err)
	}
	stateDir, err := os.MkdirTemp("", "forge-flows-e2e-agent-*")
	if err != nil {
		panic(err)
	}
	runDir := filepath.Join(stateDir, "runs")
	scratchDir := filepath.Join(stateDir, "scratch")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		_ = os.RemoveAll(stateDir)
		panic(err)
	}

	env := append([]string{
		"PATH=" + os.Getenv("PATH"),
		fakeCodexEnv + "=1",
		fakeCodexStateEnv + "=" + stateDir,
		fakeCodexModeEnv + "=" + mode,
	}, extraEnv...)

	mgr, err := agent.Open(ctx, agent.Config{
		Store: agent.NewMemoryStore(),
		Clients: map[string]agent.Client{
			codex.Name: {Adapter: codex.Adapter{}, Path: bin},
		},
		Executor: executor.Local{},
		Workspaces: workspace.Local{
			ScratchDir: scratchDir,
			Roots:      []string{sandboxBaseDir},
		},
		Env:    env,
		RunDir: runDir,
		Bounds: agent.Bounds{
			MaxChildren:   4,
			MaxTreeAgents: 8,
			MaxDepth:      2,
			TurnTimeout:   30 * time.Second,
			TreeTimeout:   60 * time.Second,
		},
	})
	if err != nil {
		_ = os.RemoveAll(stateDir)
		panic(err)
	}

	cleanup := func() {
		_ = mgr.Close()
		_ = os.RemoveAll(stateDir)
	}

	return mgr, stateDir, cleanup
}

func runFakeCodexCLI() int {
	promptBytes, _ := io.ReadAll(os.Stdin)
	promptText := string(promptBytes)
	stateDir := os.Getenv(fakeCodexStateEnv)
	mode := os.Getenv(fakeCodexModeEnv)
	cwd, _ := os.Getwd()

	isContinuation := strings.HasPrefix(promptText, "Your child agents have finished.")
	isChild := strings.HasPrefix(strings.TrimSpace(promptText), "CHILD_FIX:")

	role := "parent"
	if isChild {
		role = "child"
	} else if isContinuation {
		role = "continuation"
	}

	_ = os.WriteFile(filepath.Join(stateDir, role+".prompt"), promptBytes, 0o600)
	_ = os.WriteFile(filepath.Join(stateDir, role+".cwd"), []byte(cwd), 0o600)
	if head := fakeReadGitHead(cwd); head != "" {
		_ = os.WriteFile(filepath.Join(stateDir, role+".head"), []byte(head), 0o600)
	}

	switch {
	case isChild:
		return runFakeChildTurn(stateDir, cwd)
	case isContinuation:
		return runFakeContinuationTurn(cwd)
	default:
		return runFakeParentTurn(mode, cwd)
	}
}

func runFakeParentTurn(mode, cwd string) int {
	emitCodexEvent(map[string]any{"type": "thread.started", "thread_id": "thread-parent-1"})

	switch mode {
	case "fail-turn":
		emitCodexEvent(map[string]any{
			"type":  "turn.failed",
			"error": map[string]any{"message": "simulated agent failure while reproducing deploy issue"},
		})
		return 0

	case "no-edits":
		emitCodexMessage("msg-1", "Investigated deployment logs; no workspace changes made.")
		emitCodexEvent(map[string]any{"type": "turn.completed"})
		return 0

	case "simple-fix":
		if err := applyConfigFix(cwd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		emitCodexMessage("msg-1", "Added missing HEALTHCHECK_TIMEOUT=30s in deploy/config.env.")
		emitCodexEvent(map[string]any{"type": "turn.completed"})
		return 0

	case "delegate-fix", "delegate-async":
		childID, err := callCodexMCP("spawn_agent", map[string]any{
			"prompt":    "CHILD_FIX: add HEALTHCHECK_TIMEOUT=30s to deploy/config.env",
			"workspace": "shared",
		})
		if err != nil {
			emitCodexEvent(map[string]any{"type": "turn.failed", "error": map[string]any{"message": err.Error()}})
			return 0
		}
		var spawned struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(childID), &spawned); err != nil || spawned.ID == "" {
			emitCodexEvent(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "spawn_agent missing child id: " + childID}})
			return 0
		}
		if mode == "delegate-fix" {
			if _, err := callCodexMCP("wait_agents", map[string]any{"ids": []string{spawned.ID}}); err != nil {
				emitCodexEvent(map[string]any{"type": "turn.failed", "error": map[string]any{"message": err.Error()}})
				return 0
			}
			raw, err := os.ReadFile(filepath.Join(cwd, "deploy", "config.env"))
			if err != nil || !strings.Contains(string(raw), "HEALTHCHECK_TIMEOUT=30s") {
				emitCodexEvent(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "expected child fix after wait_agents"}})
				return 0
			}
			emitCodexMessage("msg-parent-1", "Verified child agent "+spawned.ID+" fix in deploy/config.env.")
		} else {
			emitCodexMessage("msg-parent-1", "Delegated deploy/config.env repair to child agent "+spawned.ID+"; waiting for child completion.")
		}
		emitCodexEvent(map[string]any{"type": "turn.completed"})
		return 0

	default:
		emitCodexEvent(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "unknown fake mode: " + mode}})
		return 0
	}
}

func runFakeChildTurn(stateDir, cwd string) int {
	emitCodexEvent(map[string]any{"type": "thread.started", "thread_id": "thread-child-1"})

	if readyPath := os.Getenv(fakeChildReadyEnv); readyPath != "" {
		_ = os.WriteFile(readyPath, []byte("ready\n"), 0o600)
	}
	if gatePath := os.Getenv(fakeChildGateEnv); gatePath != "" {
		if !waitForFile(gatePath, 20*time.Second) {
			fmt.Fprintln(os.Stderr, "child gate timed out")
			return 3
		}
	}

	if err := applyConfigFix(cwd); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	_ = os.WriteFile(filepath.Join(stateDir, "child.done"), []byte("ok\n"), 0o600)

	emitCodexMessage("msg-child-1", "Updated deploy/config.env with HEALTHCHECK_TIMEOUT=30s.")
	emitCodexEvent(map[string]any{"type": "turn.completed"})
	return 0
}

func runFakeContinuationTurn(cwd string) int {
	raw, err := os.ReadFile(filepath.Join(cwd, "deploy", "config.env"))
	if err != nil || !strings.Contains(string(raw), "HEALTHCHECK_TIMEOUT=30s") {
		emitCodexEvent(map[string]any{
			"type":  "turn.failed",
			"error": map[string]any{"message": "expected child fix in deploy/config.env"},
		})
		return 0
	}

	emitCodexMessage("msg-parent-2", "Verified child fix in deploy/config.env; deployment failure resolved.")
	emitCodexEvent(map[string]any{"type": "turn.completed"})
	return 0
}

func applyConfigFix(cwd string) error {
	path := filepath.Join(cwd, "deploy", "config.env")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	updated := strings.TrimRight(string(raw), "\n") + "\nHEALTHCHECK_TIMEOUT=30s\n"
	return os.WriteFile(path, []byte(updated), 0o600)
}

func emitCodexEvent(v map[string]any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func emitCodexMessage(id, text string) {
	emitCodexEvent(map[string]any{
		"type": "item.completed",
		"item": map[string]any{
			"id":   id,
			"type": "agent_message",
			"text": text,
		},
	})
}

func parseCodexMCPConfig() (url, bearer string, err error) {
	prefix := "mcp_servers." + adapter.ServerName + ".url="
	args := os.Args[1:]
	for i := 0; i < len(args)-1; i++ {
		if (args[i] == "--config" || args[i] == "-c") && strings.HasPrefix(args[i+1], prefix) {
			rawVal := strings.TrimPrefix(args[i+1], prefix)
			var unquoted string
			if err := json.Unmarshal([]byte(rawVal), &unquoted); err != nil {
				return "", "", fmt.Errorf("decode mcp url %q: %w", rawVal, err)
			}
			url = unquoted
			break
		}
	}
	if url == "" {
		return "", "", fmt.Errorf("missing %s flag in args", prefix)
	}
	token := os.Getenv(codex.TokenEnv)
	if token == "" {
		return "", "", fmt.Errorf("missing %s env", codex.TokenEnv)
	}
	return url, "Bearer " + token, nil
}

func callCodexMCP(tool string, args map[string]any) (string, error) {
	mcpURL, auth, err := parseCodexMCPConfig()
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodPost, mcpURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	var parsed struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	if parsed.Error != nil {
		return "", fmt.Errorf("mcp %s: %s", tool, parsed.Error.Message)
	}
	var text string
	if len(parsed.Result.Content) > 0 {
		text = parsed.Result.Content[0].Text
	}
	if parsed.Result.IsError {
		return "", fmt.Errorf("mcp %s failed: %s", tool, text)
	}
	return text, nil
}

func fakeReadGitHead(dir string) string {
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func waitForFile(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
