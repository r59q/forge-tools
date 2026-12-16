package agent_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/adapter/agy"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
)

const (
	agyDeployKey      = "synthetic-agy-deploy-key"
	agySavedKey       = "synthetic-agy-saved-key"
	agyReplacementKey = "synthetic-agy-replacement-key"
	agyRevokedKey     = "synthetic-agy-revoked-key"
	agyRawDiag        = "synthetic-private-google-diagnostic"
)

// fakeAgyCredentialCLI simulates the pinned agy 1.5.31 binary's auth checks:
// it verifies modelProvider=gemini in $HOME/.gemini/antigravity-cli/settings.json,
// rejects competing env vars or cached OAuth tokens, verifies per-turn adapter
// files, records the private HOME path, and echoes secrets so tests can assert
// full redaction in transcripts, errors and raw output.
const fakeAgyCredentialCLI = `#!/bin/sh
set -eu
read -r prompt || :
settings="$HOME/.gemini/antigravity-cli/settings.json"
if ! test -f "$settings" || ! grep -q '"modelProvider":"gemini"' "$settings"; then
  echo "missing modelProvider=gemini" >&2
  exit 11
fi
for oauth in antigravity-oauth-token antigravity-oauth-token-unified antigravity-oauth-token-unified-session; do
  if test -e "$HOME/.gemini/antigravity-cli/$oauth"; then
    echo "competing oauth cache $oauth survived" >&2
    exit 12
  fi
done
if test "${GOOGLE_GEMINI_BASE_URL:-}" != "https://generativelanguage.googleapis.com"; then
  echo "unexpected base url: ${GOOGLE_GEMINI_BASE_URL:-}" >&2
  exit 13
fi
if test "${AGY_CLI_DISABLE_AUTO_UPDATE:-}" != "1" || test "${AGY_CLI_FORCE_FILE_TOKEN_STORAGE:-}" != "1"; then
  echo "missing agy headless flags" >&2
  exit 14
fi
if test -n "${GOOGLE_API_KEY:-}${AGY_ADC_AUTH:-}${AGY_LLM_GATEWAY_URL:-}${AGY_LLM_GATEWAY_API_KEY:-}${GOOGLE_APPLICATION_CREDENTIALS:-}${CLOUD_CODE_URL:-}${HTTPS_PROXY:-}${https_proxy:-}${HTTP_PROXY:-}${http_proxy:-}${ALL_PROXY:-}${all_proxy:-}${ANTHROPIC_API_KEY:-}${OPENAI_API_KEY:-}${OTHER_KEY:-}${XDG_CONFIG_HOME:-}"; then
  echo "competing env leaked into agy" >&2
  exit 15
fi
run_settings=""
run_dir=""
conv_arg=""
while test $# -gt 0; do
  case "$1" in
    --settings) run_settings="$2"; shift 2 ;;
    --add-dir) run_dir="$2"; shift 2 ;;
    --conversation) conv_arg="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if ! test -f "$run_settings" || ! test -f "$run_dir/.agents/mcp_config.json"; then
  echo "missing per-turn adapter files" >&2
  exit 16
fi
case "${GEMINI_API_KEY:-}" in
  synthetic-agy-deploy-key) label="deployment" ;;
  synthetic-agy-saved-key) label="saved" ;;
  synthetic-agy-replacement-key) label="replacement" ;;
  *) echo "unexpected key ${GEMINI_API_KEY:-}" >&2; exit 17 ;;
esac
mkdir -p "$HOME/.gemini/antigravity-cli/conversations"
conv_id="${conv_arg:-agy-conv-1}"
printf '%s\n' "$label" >> "$HOME/.gemini/antigravity-cli/conversations/$conv_id.log"
printf '%s\n' "$HOME" > "$PWD/last-home"
printf 'diag %s %s\n' "$GEMINI_API_KEY" "$HOME" >&2
case "$prompt" in
  fail*) exit 18 ;;
esac
printf '{"event":"init","conversation_id":"%s"}\n' "$conv_id"
printf '{"event":"step_update","step_update":{"conversation_id":"%s","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"%s %s %s"}}\n' "$conv_id" "$label" "$GEMINI_API_KEY" "$HOME"
printf '{"event":"result","result":{"conversation_id":"%s","status":"SUCCESS","response":"%s %s %s","num_turns":1}}\n' "$conv_id" "$label" "$GEMINI_API_KEY" "$HOME"
`

type fakeGoogleModels struct {
	mu    sync.Mutex
	valid map[string]bool
	next  http.RoundTripper
}

func (f *fakeGoogleModels) setValid(key string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.valid[key] = ok
}

func (f *fakeGoogleModels) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "generativelanguage.googleapis.com" {
		return f.next.RoundTrip(req)
	}
	f.mu.Lock()
	ok := f.valid[req.Header.Get("x-goog-api-key")]
	f.mu.Unlock()
	if ok && req.Method == http.MethodGet &&
		req.URL.Scheme == "https" &&
		req.URL.RequestURI() == "/v1beta/models?pageSize=1" &&
		req.Header.Get("Authorization") == "" {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(agyRawDiag)),
	}, nil
}

func installFakeGoogleModels(t *testing.T, initial ...string) *fakeGoogleModels {
	t.Helper()
	valid := make(map[string]bool, len(initial))
	for _, k := range initial {
		valid[k] = true
	}
	rt := &fakeGoogleModels{valid: valid, next: http.DefaultTransport}
	actual := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = actual })
	return rt
}

type agyHarness struct {
	*harness
	runtime *credential.Runtime
	root    string
	credDir string
	env     map[string]string
	models  *fakeGoogleModels
}

func openAgyCredentialHarness(t *testing.T) *agyHarness {
	t.Helper()
	models := installFakeGoogleModels(t, agyDeployKey, agySavedKey, agyReplacementKey)
	root := t.TempDir()
	cliPath := filepath.Join(root, "fake-agy")
	if err := os.WriteFile(cliPath, []byte(fakeAgyCredentialCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	credDir := filepath.Join(root, "credentials")
	env := map[string]string{
		agy.KeyEnv:          agyDeployKey,
		"ANTHROPIC_API_KEY": "synthetic-claude-deploy",
		"OPENAI_API_KEY":    "synthetic-codex-deploy",
	}
	r, err := credential.Open(credDir, map[string]credential.Client{
		agy.Name:    {KeyEnv: agy.KeyEnv, Provider: agy.NewProvider()},
		claude.Name: {KeyEnv: "ANTHROPIC_API_KEY"},
		codex.Name:  {KeyEnv: "OPENAI_API_KEY", Provider: &cliProvider{}, Account: true},
	}, func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	store := agent.NewMemoryStore()
	m, err := agent.Open(t.Context(), agent.Config{
		Store: store,
		Clients: map[string]agent.Client{
			agy.Name: {Adapter: agy.Adapter{}, Path: cliPath},
		},
		Workspaces:  workspace.Local{ScratchDir: filepath.Join(root, "scratch")},
		Credentials: r,
		Executor:    executor.Local{},
		Env: []string{
			"PATH=/usr/bin:/bin",
			"GEMINI_API_KEY=competing-base-gemini-key",
			"GOOGLE_API_KEY=competing-google-key",
			"AGY_ADC_AUTH=1",
			"AGY_LLM_GATEWAY_URL=http://127.0.0.1:1",
			"AGY_LLM_GATEWAY_API_KEY=competing-gateway-key",
			"GOOGLE_APPLICATION_CREDENTIALS=/competing/adc.json",
			"CLOUD_CODE_URL=http://127.0.0.1:2",
			"HTTPS_PROXY=http://127.0.0.1:3",
			"HTTP_PROXY=http://127.0.0.1:4",
			"ALL_PROXY=http://127.0.0.1:5",
			"ANTHROPIC_API_KEY=competing-claude-key",
			"OPENAI_API_KEY=competing-openai-key",
			"OTHER_KEY=competing-other-key",
			"XDG_CONFIG_HOME=/competing/xdg",
			"HOME=/competing/home",
		},
		RunDir: filepath.Join(root, "run"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return &agyHarness{
		harness: &harness{Manager: m, store: store},
		runtime: r,
		root:    root,
		credDir: credDir,
		env:     env,
		models:  models,
	}
}

func (ah *agyHarness) sessionHome(agentID string) string {
	return filepath.Join(
		ah.credDir,
		fmt.Sprintf("%x", sha256.Sum256([]byte(agy.Name))),
		fmt.Sprintf("session-%x", sha256.Sum256([]byte(agentID))),
	)
}

func (ah *agyHarness) plantCompetingWorkspaceFiles(t *testing.T, dir string) {
	t.Helper()
	for rel, content := range map[string]string{
		".env":                                  "GEMINI_API_KEY=competing-dotenv\nGOOGLE_GEMINI_BASE_URL=http://127.0.0.1:1\n",
		".gemini/.env":                          "GEMINI_API_KEY=competing-gemini-dotenv\n",
		".gemini/antigravity-cli/settings.json": `{"modelProvider":""}`,
		".gemini/settings.json":                 `{"modelProvider":""}`,
	} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (ah *agyHarness) plantCompetingOAuthCache(t *testing.T, home string) {
	t.Helper()
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"settings.json":                           `{"modelProvider":""}`,
		"antigravity-oauth-token":                 `{"token":{"access_token":"synthetic-oauth-secret"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified":         `{"token":{"access_token":"synthetic-unified-secret"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified-session": "1",
	} {
		if err := os.WriteFile(filepath.Join(cliDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (ah *agyHarness) checkTurn(t *testing.T, id, wantLabel string) agent.Agent {
	t.Helper()
	a := ah.wait(t, id, agent.StateIdle)
	want := wantLabel + " [redacted] [redacted]"
	if a.Error != "" || a.Result != want {
		t.Fatalf("turn %d: result=%q error=%q, want result=%q", a.Turns, a.Result, a.Error, want)
	}
	out, err := ah.Output(t.Context(), id, a.Turns)
	if err != nil {
		t.Fatal(err)
	}
	blob := fmt.Sprint(a, ah.events(t, id), string(out.Stdout), string(out.Stderr))
	for _, secret := range []string{
		agyDeployKey,
		agySavedKey,
		agyReplacementKey,
		agyRevokedKey,
		agyRawDiag,
		ah.sessionHome(id),
		"synthetic-oauth-secret",
		"synthetic-unified-secret",
	} {
		if strings.Contains(blob, secret) {
			t.Fatalf("secret %q leaked into transcript or output", secret)
		}
	}
	return a
}

func TestAgyCredentialLifecycleAndIsolation(t *testing.T) {
	ah := openAgyCredentialHarness(t)
	op := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})

	// Verify capabilities alongside existing clients.
	list, err := ah.runtime.ListScope(op, "")
	if err != nil || len(list) != 3 {
		t.Fatalf("ListScope: %+v %v", list, err)
	}
	if list[0].Client != agy.Name || list[0].Source != credential.Environment ||
		list[0].State != credential.Ready || !list[0].DeploymentKey || !list[0].CanSaveKey || list[0].CanSignIn {
		t.Fatalf("unexpected agy status: %+v", list[0])
	}
	if list[1].Client != claude.Name || list[1].CanSaveKey || list[1].CanSignIn || list[1].State != credential.Ready ||
		list[2].Client != codex.Name || !list[2].CanSaveKey || !list[2].CanSignIn || list[2].State != credential.Ready {
		t.Fatalf("existing client capabilities regressed: %+v", list)
	}

	// Deployment-key agent runs isolated from competing env and workspace files.
	deployAgent := ah.create(t, agent.Spec{Client: agy.Name, Source: credential.Environment})
	ah.plantCompetingWorkspaceFiles(t, deployAgent.Workspace.Path)
	ah.send(t, deployAgent.ID, "turn one")
	deployAgent = ah.checkTurn(t, deployAgent.ID, "deployment")
	if deployAgent.Session != "agy-conv-1" {
		t.Fatalf("session = %q", deployAgent.Session)
	}

	// Verify and save a distinct key; invalid replacement must leave saved key intact.
	if err := ah.runtime.VerifyKey(t.Context(), agy.Name, agySavedKey); !errors.Is(err, credential.ErrDenied) {
		t.Fatalf("unprivileged verify: %v", err)
	}
	if err := ah.runtime.VerifyKey(op, agy.Name, " "); !errors.Is(err, credential.ErrMissingKey) {
		t.Fatalf("blank verify: %v", err)
	}
	if err := ah.runtime.VerifyKey(op, agy.Name, agySavedKey); err != nil {
		t.Fatalf("valid verify: %v", err)
	}
	if err := ah.runtime.SaveKey(op, agy.Name, agySavedKey); err != nil {
		t.Fatalf("save key: %v", err)
	}
	if err := ah.runtime.SaveKey(op, agy.Name, agyRevokedKey); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("invalid save: %v", err)
	}

	// Default source is now Saved; new agent uses saved key in its own private session home.
	savedAgent := ah.create(t, agent.Spec{Client: agy.Name})
	if savedAgent.Credential.Source != credential.Saved {
		t.Fatalf("default binding = %+v, want saved", savedAgent.Credential)
	}
	ah.plantCompetingWorkspaceFiles(t, savedAgent.Workspace.Path)
	ah.send(t, savedAgent.ID, "first saved turn")
	savedAgent = ah.checkTurn(t, savedAgent.ID, "saved")

	deployHome := strings.TrimSpace(read(t, filepath.Join(deployAgent.Workspace.Path, "last-home")))
	savedHome := strings.TrimSpace(read(t, filepath.Join(savedAgent.Workspace.Path, "last-home")))
	if deployHome == savedHome || !strings.HasPrefix(savedHome, ah.credDir) {
		t.Fatalf("homes not isolated: deploy=%q saved=%q", deployHome, savedHome)
	}

	// Plant competing OAuth caches and tampered settings before resuming with replacement key.
	ah.plantCompetingOAuthCache(t, savedHome)
	if err := ah.runtime.SaveKey(op, agy.Name, agyReplacementKey); err != nil {
		t.Fatalf("replace key: %v", err)
	}
	ah.send(t, savedAgent.ID, "second saved turn")
	savedAgent = ah.checkTurn(t, savedAgent.ID, "replacement")
	if hist := read(t, filepath.Join(savedHome, ".gemini", "antigravity-cli", "conversations", "agy-conv-1.log")); hist != "saved\nreplacement\n" {
		t.Fatalf("conversation history = %q", hist)
	}

	// Failing CLI stderr must still redact the key and private HOME path.
	ah.send(t, savedAgent.ID, "fail now")
	failed := ah.wait(t, savedAgent.ID, agent.StateIdle)
	if !strings.Contains(failed.Error, "diag [redacted] [redacted]") ||
		strings.Contains(failed.Error, agyReplacementKey) || strings.Contains(failed.Error, savedHome) {
		t.Fatalf("error did not redact CLI stderr: %q", failed.Error)
	}

	// Revoking the active saved key surfaces needs_attention and blocks launch before spawning CLI.
	ah.models.setValid(agyReplacementKey, false)
	if got := ah.runtime.List(op, nil)[0]; got.State != credential.Attention || got.Source != credential.Saved {
		t.Fatalf("revoked saved key status = %+v", got)
	}
	ah.send(t, savedAgent.ID, "revoked")
	revoked := ah.wait(t, savedAgent.ID, agent.StateIdle)
	if revoked.Error != credential.ErrUnavailable.Error() {
		t.Fatalf("revoked key error = %q, want %q", revoked.Error, credential.ErrUnavailable.Error())
	}
	if _, err := ah.Output(t.Context(), savedAgent.ID, revoked.Turns); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("revoked key unexpectedly launched CLI: %v", err)
	}

	// Removing the saved key reports needs_setup and never falls back to deployment key.
	if err := ah.runtime.RemoveKey(op, agy.Name); err != nil {
		t.Fatal(err)
	}
	if got := ah.runtime.List(op, nil)[0]; got.State != credential.Missing || got.Source != credential.Saved {
		t.Fatalf("removed saved key status = %+v", got)
	}
	ah.send(t, savedAgent.ID, "no fallback")
	removed := ah.wait(t, savedAgent.ID, agent.StateIdle)
	if removed.Error != credential.ErrUnavailable.Error() {
		t.Fatalf("removed key error = %q", removed.Error)
	}

	// Deployment-bound agent still uses deployment key until revoked, then fails explicitly.
	ah.send(t, deployAgent.ID, "still deployment")
	ah.checkTurn(t, deployAgent.ID, "deployment")
	ah.models.setValid(agyDeployKey, false)
	if err := ah.runtime.SelectKeySource(op, agy.Name, credential.Environment); err != nil {
		t.Fatal(err)
	}
	if got := ah.runtime.List(op, nil)[0]; got.State != credential.Attention || got.Source != credential.Environment {
		t.Fatalf("revoked deployment key status = %+v", got)
	}
	ah.send(t, deployAgent.ID, "revoked deployment")
	deployRevoked := ah.wait(t, deployAgent.ID, agent.StateIdle)
	if deployRevoked.Error != credential.ErrUnavailable.Error() {
		t.Fatalf("revoked deployment error = %q", deployRevoked.Error)
	}
}

func TestAgyAccountSignInUnavailable(t *testing.T) {
	ah := openAgyCredentialHarness(t)
	alice := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})

	// Plant a synthetic OAuth cache under alice's hypothetical account profile.
	accountHome := filepath.Join(
		ah.credDir,
		fmt.Sprintf("%x", sha256.Sum256([]byte(agy.Name))),
		fmt.Sprintf("account-%x", sha256.Sum256([]byte("alice"))),
	)
	ah.plantCompetingOAuthCache(t, accountHome)

	acct, err := ah.runtime.ListScope(alice, credential.Account)
	if err != nil || len(acct) != 3 {
		t.Fatalf("ListScope account: %+v %v", acct, err)
	}
	if acct[0].Client != agy.Name || acct[0].CanSignIn || acct[0].Source != "" || acct[0].State != credential.Attention {
		t.Fatalf("unexpected agy account status: %+v", acct[0])
	}
	if acct[2].Client != codex.Name || !acct[2].CanSignIn || acct[2].Source != credential.Account || acct[2].State != credential.Missing {
		t.Fatalf("existing account client regressed: %+v", acct[2])
	}

	for _, action := range []credential.Action{credential.Start, credential.Poll, credential.Cancel, credential.SignOut} {
		if _, err := ah.runtime.SignIn(alice, agy.Name, action); !errors.Is(err, credential.ErrUnsupported) {
			t.Fatalf("SignIn(%s): got %v, want ErrUnsupported", action, err)
		}
		if _, err := ah.runtime.SignIn(t.Context(), agy.Name, action); !errors.Is(err, credential.ErrDenied) {
			t.Fatalf("unprivileged SignIn(%s): got %v, want ErrDenied", action, err)
		}
	}

	if _, err := ah.Create(alice, agent.Spec{Client: agy.Name, Source: credential.Account}); !errors.Is(err, credential.ErrUnsupported) {
		t.Fatalf("Create(Account): got %v, want ErrUnsupported", err)
	}

	// Missing deployment key must report needs_setup and never fall back to the planted OAuth cache.
	ah.env[agy.KeyEnv] = ""
	if got := ah.runtime.List(alice, nil)[0]; got.State != credential.Missing || got.DeploymentKey {
		t.Fatalf("missing deployment key status: %+v", got)
	}
	a := ah.create(t, agent.Spec{Client: agy.Name, Source: credential.Environment})
	ah.send(t, a.ID, "no account fallback")
	end := ah.wait(t, a.ID, agent.StateIdle)
	if end.Error != credential.ErrUnavailable.Error() {
		t.Fatalf("missing key error = %q, want %q", end.Error, credential.ErrUnavailable.Error())
	}
}
