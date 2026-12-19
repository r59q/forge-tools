package prompt_test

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

	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
)

const (
	fakeClientEnv  = "FORGE_FLOWS_PROMPT_FAKE_CLIENT"
	fakeScriptsEnv = "FORGE_FLOWS_PROMPT_FAKE_SCRIPTS"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeClientEnv) != "" {
		os.Exit(runFakeCLI())
	}
	os.Exit(m.Run())
}

type fakeDirective struct {
	Fake     string          `json:"fake"`
	Tag      string          `json:"tag"`
	Question string          `json:"question"`
	Tool     string          `json:"tool"`
	Alias    string          `json:"alias"`
	Args     map[string]any  `json:"args"`
	Children []string        `json:"children"`
	Gate     string          `json:"gate"`
	File     string          `json:"file"`
	Content  string          `json:"content"`
	Branch   string          `json:"branch"`
	Message  string          `json:"message"`
	MS       int             `json:"ms"`
	Code     int             `json:"code"`
	Text     string          `json:"text"`
	Input    json.RawMessage `json:"input"`
}

func runFakeCLI() int {
	stdinBytes, _ := io.ReadAll(os.Stdin)
	promptText := string(stdinBytes)
	scriptsDir := os.Getenv(fakeScriptsEnv)

	scriptName := resolveScriptName(promptText)
	if scriptName == "" {
		fmt.Fprintln(os.Stderr, "no script tag found in prompt")
		return 2
	}

	cwd, _ := os.Getwd()
	_ = os.WriteFile(filepath.Join(scriptsDir, scriptName+".cwd"), []byte(cwd), 0o600)
	_ = os.WriteFile(filepath.Join(scriptsDir, scriptName+".prompt"), stdinBytes, 0o600)
	_ = os.WriteFile(filepath.Join(scriptsDir, scriptName+".args"), []byte(strings.Join(os.Args[1:], "\n")), 0o600)

	raw, err := os.ReadFile(filepath.Join(scriptsDir, scriptName+".jsonl"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var d fakeDirective
		if json.Unmarshal([]byte(line), &d) != nil || d.Fake == "" {
			fmt.Println(line)
			continue
		}
		if code, done := execFakeDirective(scriptsDir, d); done {
			return code
		}
	}

	return 0
}

func resolveScriptName(promptText string) string {
	if strings.HasPrefix(promptText, "Your child agents have finished.") {
		return "continuation"
	}
	for line := range strings.SplitSeq(promptText, "\n") {
		trimmed := strings.TrimSpace(line)
		if tag, ok := strings.CutPrefix(trimmed, "@script:"); ok {
			return strings.TrimSpace(tag)
		}
	}
	return "root"
}

func execFakeDirective(scriptsDir string, d fakeDirective) (int, bool) {
	switch d.Fake {
	case "gate":
		waitFileGate(filepath.Join(scriptsDir, d.Gate))
	case "touch":
		_ = os.WriteFile(filepath.Join(scriptsDir, d.File), []byte(d.Content), 0o600)
	case "write_file":
		if err := os.MkdirAll(filepath.Dir(d.File), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3, true
		}
		if err := os.WriteFile(d.File, []byte(d.Content), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3, true
		}
	case "git_commit":
		if err := fakeGitCommit(d.Branch, d.Message); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 4, true
		}
	case "ask":
		ans := callFakeMCP("ask_user", map[string]any{"question": d.Question})
		if d.Alias != "" {
			_ = os.WriteFile(filepath.Join(scriptsDir, d.Alias+".answer"), []byte(ans), 0o600)
		}
	case "mcp":
		args := map[string]any{}
		for k, v := range d.Args {
			args[k] = v
		}
		if len(d.Children) > 0 {
			ids := make([]string, 0, len(d.Children))
			for _, alias := range d.Children {
				ids = append(ids, readChildAlias(scriptsDir, alias))
			}
			switch d.Tool {
			case "wait_agents":
				args["ids"] = ids
			default:
				args["id"] = ids[0]
			}
		}
		resp := callFakeMCP(d.Tool, args)
		if d.Alias != "" {
			_ = os.WriteFile(filepath.Join(scriptsDir, d.Alias+".response"), []byte(resp), 0o600)
		}
	case "sleep":
		time.Sleep(time.Duration(d.MS) * time.Millisecond)
	case "stderr":
		fmt.Fprintln(os.Stderr, d.Text)
	case "exit":
		return d.Code, true
	}

	return 0, false
}

func fakeGitCommit(branch, msg string) error {
	if msg == "" {
		msg = "agent fix"
	}
	runGit := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.TempDir(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
		return nil
	}
	if branch != "" {
		if err := runGit("checkout", "-q", "-B", branch); err != nil {
			return err
		}
	}
	if err := runGit("add", "-A"); err != nil {
		return err
	}
	return runGit("-c", "user.name=FakeAgent", "-c", "user.email=agent@local", "-c", "commit.gpgsign=false", "commit", "-q", "-m", msg)
}

func waitFileGate(path string) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readChildAlias(scriptsDir, alias string) string {
	path := filepath.Join(scriptsDir, alias+".response")
	waitFileGate(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		return alias
	}
	var parsed map[string]string
	if json.Unmarshal(raw, &parsed) == nil && parsed["id"] != "" {
		return parsed["id"]
	}
	return alias
}

func fakeMCPServer() (string, string) {
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	args := os.Args[1:]
	for i, a := range args {
		if a == "--mcp-config" && i+1 < len(args) {
			data, _ := os.ReadFile(args[i+1])
			_ = json.Unmarshal(data, &cfg)
		}
	}
	s := cfg.MCPServers["forge-agents"]
	return s.URL, s.Headers["Authorization"]
}

func callFakeMCP(name string, args map[string]any) string {
	url, auth := fakeMCPServer()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Authorization", auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer func() { _ = resp.Body.Close() }()

	var out struct {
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
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "error: " + resp.Status
	}
	if out.Error != nil {
		return "error: " + out.Error.Message
	}
	if len(out.Result.Content) == 0 {
		return ""
	}
	if out.Result.IsError {
		return "error: " + out.Result.Content[0].Text
	}
	return out.Result.Content[0].Text
}

type agentHarness struct {
	manager *agent.Manager
	rootDir string
	scripts string
}

func startAgentHarness(t *testing.T, roots []string, bounds agent.Bounds) *agentHarness {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	base := t.TempDir()
	scripts := filepath.Join(base, "scripts")
	if err := os.MkdirAll(scripts, 0o700); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}

	m, err := agent.Open(context.Background(), agent.Config{
		Store: agent.NewMemoryStore(),
		Clients: map[string]agent.Client{
			claude.Name: {Adapter: claude.Adapter{}, Path: bin},
		},
		Executor: executor.Local{},
		Workspaces: workspace.Local{
			ScratchDir: filepath.Join(base, "scratch"),
			Roots:      roots,
		},
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			fakeClientEnv + "=1",
			fakeScriptsEnv + "=" + scripts,
		},
		RunDir: filepath.Join(base, "run"),
		Bounds: bounds,
	})
	if err != nil {
		t.Fatalf("agent.Open: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	return &agentHarness{
		manager: m,
		rootDir: base,
		scripts: scripts,
	}
}

func (h *agentHarness) script(t *testing.T, name string, lines ...string) {
	t.Helper()
	path := filepath.Join(h.scripts, name+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
}

func (h *agentHarness) openGate(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.scripts, name), []byte("ok"), 0o600); err != nil {
		t.Fatalf("open gate %s: %v", name, err)
	}
}

func (h *agentHarness) waitFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(h.scripts, name)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			return string(raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for fake file %s", name)
	return ""
}

func (h *agentHarness) childID(t *testing.T, alias string) string {
	t.Helper()
	raw := h.waitFile(t, alias+".response")
	var parsed map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed["id"] == "" {
		t.Fatalf("alias %s response = %q", alias, raw)
	}
	return parsed["id"]
}

func (h *agentHarness) waitAgentState(t *testing.T, id string, want agent.State) agent.Agent {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		a, err := h.manager.Get(context.Background(), id)
		if err == nil && a.State == want {
			return a
		}
		time.Sleep(10 * time.Millisecond)
	}
	a, _ := h.manager.Get(context.Background(), id)
	t.Fatalf("agent %s state = %s (result=%q status=%q err=%q), want %s", id, a.State, a.Result, a.ResultStatus, a.Error, want)
	return agent.Agent{}
}

func initGitSandbox(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir sandbox: %v", err)
	}
	mustGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + dir,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	mustGit("init", "-q", "-b", "main")
	mustGit("config", "user.name", "Tester")
	mustGit("config", "user.email", "tester@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), []byte("version: broken\n"), 0o600); err != nil {
		t.Fatalf("write deploy.yaml: %v", err)
	}
	mustGit("add", "deploy.yaml")
	mustGit("commit", "-q", "-m", "initial commit")
	commit := mustGit("rev-parse", "HEAD")
	// Match sandbox.Provisioner: detached HEAD at triggered commit.
	mustGit("checkout", "-q", "--detach", commit)
	return commit
}

func cliResult(text string) string {
	return fmt.Sprintf(`{"type":"result","subtype":"success","result":%q,"session_id":"sess-1"}`, text)
}

func cliErrorResult(text string) string {
	return fmt.Sprintf(`{"type":"result","subtype":"error","is_error":true,"result":%q,"session_id":"sess-1"}`, text)
}

func cliAssistant(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`, text)
}

func cliSpawn(alias, script, ws string) string {
	return fmt.Sprintf(`{"fake":"mcp","tool":"spawn_agent","alias":%q,"args":{"prompt":"@script:%s","workspace":%q}}`,
		alias, script, ws)
}
