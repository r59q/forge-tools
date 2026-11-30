package agent_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
)

const (
	keyOne     = "synthetic-first-key"
	keyTwo     = "synthetic-second-key"
	envKey     = "synthetic-environment-key"
	aliceLogin = "synthetic-alice-login"
	bobLogin   = "synthetic-bob-login"
)

// The fake reads from the environment and from the native cache independently.
// Its public result identifies the source it actually used.
const credentialCLI = `#!/bin/sh
set -eu
read -r prompt || :
login=""
if test -f "$HOME/login"; then login=$(cat "$HOME/login"); fi
if test -n "${OTHER_KEY:-}${XDG_CONFIG_HOME:-}${CODEX_HOME:-}"; then exit 3; fi
case "${CLIENT_KEY:-}:$login" in
synthetic-first-key:) label=first ;;
synthetic-second-key:) label=second ;;
synthetic-environment-key:) label=deployment ;;
:synthetic-alice-login) label=alice ;;
:synthetic-bob-login) label=bob ;;
*) exit 4 ;;
esac
secret="${CLIENT_KEY:-$login}"
if test "$prompt" = parallel; then
  : > "$TEST_BARRIER/$label"
  until test -f "$TEST_BARRIER/alice" && test -f "$TEST_BARRIER/bob"; do sleep 0.02; done
fi
echo "diagnostic $secret" >&2
case "$prompt" in fail*) exit 5 ;; esac
printf '{"type":"result","subtype":"success","session_id":"session-1","result":"%s %s"}\n' "$label" "$secret"
`

type cliProvider struct {
	login string
	env   []string
}

func (*cliProvider) Check(_ context.Context, m credential.Material) (credential.State, error) {
	if m.Key != "" {
		return credential.Ready, nil
	}
	if _, err := os.Stat(filepath.Join(m.Home, "login")); err != nil {
		return credential.Missing, nil
	}
	return credential.Ready, nil
}

func (p *cliProvider) SignIn(_ context.Context, home string, a credential.Action) (credential.Progress, error) {
	if a == credential.SignOut {
		return credential.Progress{}, os.Remove(filepath.Join(home, "login"))
	}
	return credential.Progress{Phase: credential.Completed}, os.WriteFile(filepath.Join(home, "login"), []byte(p.login), 0o600)
}

func (p *cliProvider) Launch(_ context.Context, m credential.Material) (credential.Launch, error) {
	if m.Source != credential.Account {
		return credential.Launch{Env: p.env}, nil
	}
	b, err := os.ReadFile(filepath.Join(m.Home, "login"))
	if err != nil {
		return credential.Launch{}, errors.New("private diagnostic " + aliceLogin)
	}
	return credential.Launch{Env: p.env, Secrets: []string{string(b)}}, nil
}

type conflictingAdapter struct{ claude.Adapter }

func (a conflictingAdapter) Command(turn adapter.Turn) (adapter.Invocation, error) {
	inv, err := a.Adapter.Command(turn)
	inv.Env = append(inv.Env, "CLIENT_KEY=adapter-key", "HOME=/other", "XDG_CONFIG_HOME=/other")
	return inv, err
}

type installation struct {
	store    *agent.MemoryStore
	root     string
	cli      string
	provider *cliProvider
}

func install(t *testing.T) *installation {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "cli")
	if err := os.WriteFile(path, []byte(credentialCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	return &installation{store: agent.NewMemoryStore(), root: root, cli: path, provider: &cliProvider{}}
}

func (i *installation) open(t *testing.T) (*harness, *credential.Runtime) {
	t.Helper()
	r, err := credential.Open(filepath.Join(i.root, "private"), map[string]credential.Client{
		claude.Name: {Provider: i.provider, KeyEnv: "CLIENT_KEY", Account: true},
	}, func(string) string { return envKey })
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(i.root, "scratch")
	m, err := agent.Open(t.Context(), agent.Config{
		Store: i.store, Clients: map[string]agent.Client{claude.Name: {Adapter: conflictingAdapter{}, Path: i.cli}},
		Workspaces: workspace.Local{ScratchDir: scratch}, Credentials: r, Executor: executor.Local{},
		Env:    []string{"PATH=/usr/bin:/bin", "CLIENT_KEY=base-key", "OTHER_KEY=other", "HOME=/other", "CODEX_HOME=/other"},
		RunDir: filepath.Join(i.root, "run"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return &harness{Manager: m, store: i.store}, r
}

func (h *harness) checkCredentialTurn(t *testing.T, id, result string) agent.Agent {
	t.Helper()
	a := h.wait(t, id, agent.StateIdle)
	if a.Result != result {
		t.Fatalf("turn %d result %q, want %q", a.Turns, a.Result, result)
	}
	out, err := h.Output(t.Context(), id, a.Turns)
	if err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprint(a, h.events(t, id), string(out.Stdout), string(out.Stderr))
	for _, secret := range []string{keyOne, keyTwo, envKey, aliceLogin, bobLogin} {
		if strings.Contains(data, secret) {
			t.Fatal("credential persisted")
		}
	}
	return a
}

func TestTurnResolvesBoundKey(t *testing.T) {
	i := install(t)
	h, r := i.open(t)
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true})
	if err := r.SaveKey(ctx, claude.Name, keyOne); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, agent.Spec{Client: claude.Name})
	h.send(t, a.ID, keyOne)
	h.checkCredentialTurn(t, a.ID, "first [redacted]")
	if err := r.SaveKey(ctx, claude.Name, keyTwo); err != nil {
		t.Fatal(err)
	}
	h.send(t, a.ID, "resume")
	h.checkCredentialTurn(t, a.ID, "second [redacted]")
	h.send(t, a.ID, "fail")
	h.checkCredentialTurn(t, a.ID, "client exited with code 5 without a result: diagnostic [redacted]")
	if err := r.RemoveKey(ctx, claude.Name); err != nil {
		t.Fatal(err)
	}
	h.send(t, a.ID, "no fallback")
	if end := h.wait(t, a.ID, agent.StateIdle); end.Error != credential.ErrUnavailable.Error() {
		t.Fatal(end)
	}
	if _, err := h.Output(ctx, a.ID, 4); !errors.Is(err, agent.ErrNotFound) {
		t.Fatal("unexpected process output", err)
	}
	legacy := a
	legacy.ID, legacy.Root, legacy.Credential = "legacy", "legacy", credential.Binding{}
	if err := i.store.Put(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	h.send(t, legacy.ID, "old record")
	h.checkCredentialTurn(t, legacy.ID, "deployment [redacted]")
}

func TestSubscriberLaunchAndRestart(t *testing.T) {
	i := install(t)
	h, r := i.open(t)
	caller := func(id string) context.Context {
		return credential.WithCaller(t.Context(), credential.Caller{Subscriber: id, Operator: true})
	}
	alice, bob := caller("alice"), caller("bob")
	spec := agent.Spec{Client: claude.Name, Source: credential.Account}
	if _, err := h.Create(t.Context(), spec); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	create := func(ctx context.Context, login string) agent.Agent {
		t.Helper()
		i.provider.login = login
		if _, err := r.SignIn(ctx, claude.Name, credential.Start); err != nil {
			t.Fatal(err)
		}
		a, err := h.Create(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := create(alice, aliceLogin), create(bob, bobLogin)
	i.provider.env = []string{"TEST_BARRIER=" + t.TempDir()}
	if _, err := h.Send(bob, a.ID, "wrong"); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := h.Create(bob, agent.Spec{Parent: a.ID}); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	for _, turn := range []struct {
		ctx context.Context
		id  string
	}{{alice, a.ID}, {bob, b.ID}} {
		if _, err := h.Send(turn.ctx, turn.id, "parallel"); err != nil {
			t.Fatal(err)
		}
	}
	h.checkCredentialTurn(t, a.ID, "alice [redacted]")
	h.checkCredentialTurn(t, b.ID, "bob [redacted]")
	child, err := h.Create(alice, agent.Spec{Parent: a.ID})
	if err != nil || child.Credential != a.Credential {
		t.Fatal(child, err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a durable parent continuation. Startup has no request caller.
	a, err = i.store.Get(alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.State = agent.StateWaitingChildren
	if err := i.store.Put(alice, a); err != nil {
		t.Fatal(err)
	}
	h, r = i.open(t)
	h.checkCredentialTurn(t, a.ID, "alice [redacted]")
	if _, err := h.Send(bob, child.ID, "wrong"); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := r.SignIn(alice, claude.Name, credential.SignOut); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Send(alice, child.ID, "no fallback"); err != nil {
		t.Fatal(err)
	}
	if end := h.wait(t, child.ID, agent.StateIdle); end.Error != credential.ErrUnavailable.Error() {
		t.Fatal(end)
	}
}

func TestScopedMCPDelegation(t *testing.T) {
	i := install(t)
	cli, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	i.cli = cli
	scripts := t.TempDir()
	i.provider.env = []string{fakeEnv + "=1", scriptsEnv + "=" + scripts, "GORACE=atexit_sleep_ms=0"}
	h, r := i.open(t)
	h.scripts = scripts
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})
	i.provider.login = aliceLogin
	if _, err := r.SignIn(ctx, claude.Name, credential.Start); err != nil {
		t.Fatal(err)
	}
	a, err := h.Create(ctx, agent.Spec{Client: claude.Name, Source: credential.Account})
	if err != nil {
		t.Fatal(err)
	}
	h.named(t, "parent", spawn("spawned", "ask", "none"),
		`{"fake":"mcp","tool":"wait_agents","children":["spawned"]}`,
		`{"fake":"mcp","tool":"send_message","alias":"sent","children":["spawned"],"args":{"text":"@fake again"}}`,
		`{"fake":"mcp","tool":"wait_agents","children":["spawned"]}`, result("done"))
	h.named(t, "ask", `{"fake":"ask","question":"`+aliceLogin+`"}`, result("first"))
	h.named(t, "again", result("second"))
	if _, err := h.Send(ctx, a.ID, "@fake parent"); err != nil {
		t.Fatal(err)
	}
	child := h.wait(t, childID(t, h, "spawned"), agent.StateWaitingInput)
	events := h.events(t, child.ID)
	req := events[len(events)-1]
	if child.Credential != a.Credential || req.Text != "[redacted]" {
		t.Fatal("wrong delegated credential or transcript")
	}
	if _, err := h.Answer(t.Context(), child.ID, req.RequestID, "no", false); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := h.Answer(ctx, child.ID, req.RequestID, aliceLogin, false); err != nil {
		t.Fatal(err)
	}
	h.wait(t, a.ID, agent.StateIdle)
	child = h.wait(t, child.ID, agent.StateIdle)
	if child.Turns != 2 || child.Result != "second" || strings.Contains(fmt.Sprint(h.events(t, child.ID)), aliceLogin) {
		t.Fatal("delegated send or redaction failed")
	}
}
