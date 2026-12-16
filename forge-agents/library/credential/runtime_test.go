package credential_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const good = "synthetic-good"

type delayedProvider struct {
	provider
	delay time.Duration
}

func (p delayedProvider) Check(ctx context.Context, _ credential.Material) (credential.State, error) {
	select {
	case <-ctx.Done():
		return credential.Attention, ctx.Err()
	case <-time.After(p.delay):
		return credential.Ready, nil
	}
}

func TestSlowProviderDoesNotHideReadyClient(t *testing.T) {
	r, err := credential.Open(filepath.Join(t.TempDir(), "private"), map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: delayedProvider{delay: time.Minute}},
		"b": {KeyEnv: "B", Provider: delayedProvider{delay: time.Second}},
	}, func(string) string { return good })
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		status := r.List(t.Context(), nil)
		if len(status) != 2 || status[0].Client != "a" || status[0].State != credential.Attention ||
			status[1].Client != "b" || status[1].State != credential.Ready {
			t.Fatal(status)
		}
		if elapsed := time.Since(start); elapsed >= 15*time.Second {
			t.Fatalf("readiness exceeded the setup probe deadline: %s", elapsed)
		}
	})
}

type provider struct{}

func (provider) Check(_ context.Context, m credential.Material) (credential.State, error) {
	if m.Source == credential.Account {
		if _, err := os.Stat(filepath.Join(m.Home, "login")); err != nil {
			return credential.Missing, nil
		}
		return credential.Ready, nil
	}
	if !strings.HasPrefix(m.Key, good) {
		return "", errors.New(m.Key)
	}
	return credential.Ready, nil
}

func (p provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	if s, err := p.Check(ctx, m); s != credential.Ready || err != nil {
		return credential.Launch{}, fmt.Errorf("unavailable %s", m.Key)
	}
	return credential.Launch{Env: []string{"A=unexpected", "HOME=/competing"}}, nil
}

func (provider) SignIn(_ context.Context, home string, a credential.Action) (credential.Progress, error) {
	switch a {
	case credential.Start:
		return credential.Progress{Phase: credential.Pending, Instruction: "approved instruction"}, nil
	case credential.Cancel:
		return credential.Progress{Phase: credential.Cancelled}, nil
	case credential.SignOut:
		return credential.Progress{}, os.Remove(filepath.Join(home, "login"))
	default:
		return credential.Progress{Phase: credential.Completed}, os.WriteFile(filepath.Join(home, "login"), []byte(good), 0o600)
	}
}

func TestLifecycle(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	clients := map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: provider{}, Account: true},
		"b": {KeyEnv: "B", Provider: provider{}},
	}
	env := map[string]string{"A": good + "-env"}
	open := func() *credential.Runtime {
		r, err := credential.Open(root, clients, func(name string) string { return env[name] })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "../alice"})
	status := func(source credential.Source, want credential.State) {
		t.Helper()
		list := r.List(ctx, map[string]credential.Source{"a": source})
		if len(list) != 2 || list[0].State != want || !list[0].DeploymentKey || list[1].State != credential.Missing {
			t.Fatalf("status: %+v", list)
		}
		if strings.Contains(fmt.Sprint(list), good) {
			t.Fatal("status disclosed a key")
		}
	}
	status("", credential.Ready)
	if err := r.SaveKey(t.Context(), "a", good); !errors.Is(err, credential.ErrDenied) {
		t.Fatalf("unprivileged save: %v", err)
	}
	if err := r.SaveKey(ctx, "a", good); err != nil {
		t.Fatal(err)
	}
	b, err := r.Bind(ctx, "a", "")
	if err != nil || b.Source != credential.Saved {
		t.Fatal(b, err)
	}
	if err := r.SaveKey(ctx, "a", "candidate-secret"); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("invalid key: %v", err)
	}
	r = open()
	l, err := r.Prepare(ctx, "a", "session", b)
	if err != nil || !slices.Contains(l.Env, "A="+good) || slices.Contains(l.Env, "A=unexpected") {
		t.Fatal("working key lost", err)
	}
	if err := r.RemoveSession("a", "session"); err != nil {
		t.Fatal(err)
	}
	for _, kv := range l.Env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("deleted session home survived", err)
			}
		}
	}
	if err := r.RemoveKey(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	status("", credential.Missing)
	if _, err := r.Prepare(ctx, "a", "session", b); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatal("removed key fell back", err)
	}
	status(credential.Environment, credential.Ready)
	if err := r.SelectKeySource(ctx, "a", credential.Environment); err != nil {
		t.Fatal(err)
	}
	r = open()
	status("", credential.Ready)
	if _, err := r.Prepare(ctx, "a", "session", b); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatal("changing the default changed an existing selection", err)
	}
	env["A"] = "expired-test-key"
	status(credential.Environment, credential.Attention)
	if _, err := r.Prepare(ctx, "a", "session", credential.Binding{Source: credential.Environment}); !errors.Is(err, credential.ErrUnavailable) || strings.Contains(err.Error(), env["A"]) {
		t.Fatal("unsafe provider failure", err)
	}
}

func TestAccount(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	open := func() *credential.Runtime {
		r, err := credential.Open(root, map[string]credential.Client{"a": {KeyEnv: "A", Provider: provider{}, Account: true}},
			func(string) string { return good })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})
	account := map[string]credential.Source{"a": credential.Account}
	if status := r.List(ctx, account)[0]; status.State != credential.Missing || status.Source != credential.Account || !status.CanSignIn {
		t.Fatal(status)
	}
	for _, step := range []struct {
		a     credential.Action
		phase credential.Phase
	}{
		{credential.Start, credential.Pending}, {credential.Cancel, credential.Cancelled},
		{credential.Start, credential.Pending}, {credential.Poll, credential.Completed},
	} {
		s, err := r.SignIn(ctx, "a", step.a)
		if err != nil || s.Phase != step.phase {
			t.Fatal(s, err)
		}
	}
	r = open()
	if status := r.List(ctx, account)[0]; status.State != credential.Ready || !status.DeploymentKey {
		t.Fatal(status)
	}
	b, err := r.Bind(ctx, "a", credential.Account)
	if err != nil {
		t.Fatal(err)
	}
	l, err := r.Prepare(ctx, "a", "one", b)
	if err != nil || len(l.Env) != 1 || !strings.HasPrefix(l.Env[0], "HOME="+root) {
		t.Fatal("wrong account launch", err)
	}
	other := credential.WithCaller(ctx, credential.Caller{Operator: true, Subscriber: "bob"})
	if status := r.List(other, account)[0]; status.State != credential.Missing {
		t.Fatal("account status crossed subscriber boundaries", status)
	}
	if _, err := r.Prepare(other, "a", "one", b); !errors.Is(err, credential.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := r.SignIn(ctx, "a", credential.SignOut); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Prepare(ctx, "a", "one", b); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatal("lost login fell back", err)
	}
}

func TestPrivateDirectories(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "private")
	r, err := credential.Open(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, parent, link} {
		if err := r.CheckDirectory(path); !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("allowed overlapping path %q", path)
		}
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := credential.Open(root, nil, nil); !errors.Is(err, credential.ErrStorage) {
		t.Fatal(err)
	}
}

func TestListScope(t *testing.T) {
	r, err := credential.Open(filepath.Join(t.TempDir(), "private"), map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: provider{}, Account: true}, "b": {KeyEnv: "B"},
	}, func(string) string { return good })
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := r.ListScope(ctx, credential.Account); !errors.Is(err, credential.ErrDenied) {
		t.Fatal("account listing without subscriber", err)
	}
	if _, err := r.ListScope(ctx, "unknown"); !errors.Is(err, credential.ErrUnsupported) {
		t.Fatal("unknown scope", err)
	}
	scoped := credential.WithCaller(ctx, credential.Caller{Subscriber: "alice"})
	got, err := r.ListScope(scoped, credential.Account)
	if err != nil || len(got) != 2 || got[0].Source != credential.Account || got[0].State != credential.Missing ||
		got[1].CanSignIn || got[1].Source != "" {
		t.Fatal(got, err)
	}
}

func TestKeySetupRequirements(t *testing.T) {
	r, err := credential.Open(filepath.Join(t.TempDir(), "private"), map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: provider{}}, "b": {KeyEnv: "B"},
	}, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true})
	if err := r.VerifyKey(ctx, "a", " "); !errors.Is(err, credential.ErrMissingKey) {
		t.Fatalf("missing candidate: %v", err)
	}
	if _, err := r.Bind(ctx, "b", credential.Saved); !errors.Is(err, credential.ErrUnsupported) {
		t.Fatalf("unsupported selection: %v", err)
	}
	if err := r.SelectKeySource(ctx, "b", credential.Saved); !errors.Is(err, credential.ErrUnsupported) {
		t.Fatalf("unsupported default: %v", err)
	}
	if err := r.SelectKeySource(t.Context(), "b", "unknown"); !errors.Is(err, credential.ErrDenied) {
		t.Fatalf("unprivileged selection: %v", err)
	}
}

func TestRemoveKeyAfterProviderRemoval(t *testing.T) {
	root := filepath.Join(t.TempDir(), "credentials")
	open := func(p credential.Provider) *credential.Runtime {
		t.Helper()
		r, err := credential.Open(root, map[string]credential.Client{"a": {KeyEnv: "A", Provider: p}}, func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true})
	if err := open(provider{}).SaveKey(ctx, "a", good); err != nil {
		t.Fatal(err)
	}
	if err := open(nil).RemoveKey(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if s := open(provider{}).List(ctx, nil)[0]; s.Source != credential.Saved || s.State != credential.Missing {
		t.Fatal(s)
	}
}

func TestSharedKeyEnvClientsRemainIsolated(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	env := map[string]string{"GEMINI_API_KEY": good + "-deploy", "OPENAI_API_KEY": good + "-openai"}
	r, err := credential.Open(root, map[string]credential.Client{
		"agy":    {KeyEnv: "GEMINI_API_KEY", Provider: provider{}},
		"codex":  {KeyEnv: "OPENAI_API_KEY", Provider: provider{}, Account: true},
		"gemini": {KeyEnv: "GEMINI_API_KEY", Provider: provider{}},
	}, func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	op := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})

	list, err := r.ListScope(op, "")
	if err != nil || len(list) != 3 {
		t.Fatalf("ListScope shared: %+v %v", list, err)
	}
	if list[0].Client != "agy" || !list[0].CanSaveKey || list[0].CanSignIn || !list[0].DeploymentKey || list[0].State != credential.Ready ||
		list[1].Client != "codex" || !list[1].CanSaveKey || !list[1].CanSignIn || list[1].State != credential.Ready ||
		list[2].Client != "gemini" || !list[2].CanSaveKey || list[2].CanSignIn || !list[2].DeploymentKey || list[2].State != credential.Ready {
		t.Fatalf("unexpected shared capabilities: %+v", list)
	}

	if err := r.SaveKey(op, "agy", good+"-agy-saved"); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveKey(op, "gemini", good+"-gemini-saved"); err != nil {
		t.Fatal(err)
	}

	agyBind, err := r.Bind(op, "agy", "")
	if err != nil || agyBind.Source != credential.Saved {
		t.Fatalf("agy bind: %+v %v", agyBind, err)
	}
	gemBind, err := r.Bind(op, "gemini", "")
	if err != nil || gemBind.Source != credential.Saved {
		t.Fatalf("gemini bind: %+v %v", gemBind, err)
	}

	agyLaunch, err := r.Prepare(op, "agy", "agent-1", agyBind)
	if err != nil || !slices.Contains(agyLaunch.Env, "GEMINI_API_KEY="+good+"-agy-saved") {
		t.Fatalf("agy launch env: %v %v", agyLaunch.Env, err)
	}
	gemLaunch, err := r.Prepare(op, "gemini", "agent-1", gemBind)
	if err != nil || !slices.Contains(gemLaunch.Env, "GEMINI_API_KEY="+good+"-gemini-saved") {
		t.Fatalf("gemini launch env: %v %v", gemLaunch.Env, err)
	}
	if homeOf(agyLaunch.Env) == "" || homeOf(agyLaunch.Env) == homeOf(gemLaunch.Env) {
		t.Fatalf("session homes collided: agy=%q gemini=%q", homeOf(agyLaunch.Env), homeOf(gemLaunch.Env))
	}

	// Removing agy's saved key must not affect gemini's saved key or fall back to deployment.
	if err := r.RemoveKey(op, "agy"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Prepare(op, "agy", "agent-1", agyBind); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("removed agy key fell back: %v", err)
	}
	if _, err := r.Prepare(op, "gemini", "agent-1", gemBind); err != nil {
		t.Fatalf("removing agy key affected gemini: %v", err)
	}

	// Account scope reports key-only clients as unsupported while preserving account-capable clients.
	acct, err := r.ListScope(op, credential.Account)
	if err != nil || len(acct) != 3 {
		t.Fatalf("ListScope account: %+v %v", acct, err)
	}
	if acct[0].Client != "agy" || acct[0].CanSignIn || acct[0].Source != "" || acct[0].State != credential.Attention ||
		acct[1].Client != "codex" || !acct[1].CanSignIn || acct[1].Source != credential.Account || acct[1].State != credential.Missing ||
		acct[2].Client != "gemini" || acct[2].CanSignIn || acct[2].Source != "" || acct[2].State != credential.Attention {
		t.Fatalf("unexpected account capabilities: %+v", acct)
	}
}

func homeOf(env []string) string {
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			return home
		}
	}
	return ""
}
