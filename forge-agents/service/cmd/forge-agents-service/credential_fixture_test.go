package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"google.golang.org/grpc/metadata"
)

const delegate = "synthetic-delegation-bearer"

type processProvider struct{ path string }

func (p processProvider) run(ctx context.Context, action, home string, env ...string) (string, error) {
	cmd := exec.CommandContext(ctx, p.path, action)
	cmd.Env = append([]string{"HOME=" + home, "PATH=/usr/bin:/bin"}, env...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		return "", errors.New(string(data)) // exercise the runtime's diagnostic boundary
	}
	return strings.TrimSpace(string(data)), nil
}

func (p processProvider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
	state, err := p.run(ctx, "check", m.Home, "SOURCE="+string(m.Source), "KEY="+m.Key)
	return credential.State(state), err
}

func (p processProvider) SignIn(ctx context.Context, home string, a credential.Action) (credential.Progress, error) {
	phase, err := p.run(ctx, string(a), home)
	instruction := "synthetic-private-diagnostic"
	if phase == string(credential.Pending) {
		instruction = "Open the verification page"
	}
	return credential.Progress{Phase: credential.Phase(phase), Instruction: instruction}, err
}

func (p processProvider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	if state, err := p.Check(ctx, m); err != nil || state != credential.Ready {
		return credential.Launch{}, credential.ErrUnavailable
	}
	return credential.Launch{Secrets: []string{"synthetic-native-secret"}}, nil
}

func setupInstallation(t *testing.T) installation {
	t.Helper()
	e := newInstallation(t)
	t.Setenv("GEMINI_API_KEY", "")
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "delegate")
	if err := os.WriteFile(tokenPath, []byte(delegate), 0o600); err != nil {
		t.Fatal(err)
	}
	e.args = append(e.args, "--delegation-token-file="+tokenPath, "--clients=codex,claude,gemini", "--codex-device-auth=true")
	script, err := os.ReadFile("testdata/credential-client.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude", "gemini"} {
		path := filepath.Join(dir, name)
		data := script
		if name == "codex" {
			e.codexPath = path
			data, err = os.ReadFile("testdata/codex-credential.sh")
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, data, 0o700); err != nil {
			t.Fatal(err)
		}
		e.args = append(e.args, "--"+name+"-path="+path)
		if name == "claude" {
			original := registrations[name]
			t.Cleanup(func() { registrations[name] = original })
			reg := original
			reg.provider = func(binary string) credential.Provider { return processProvider{binary} }
			reg.setup.Account = true
			registrations[name] = reg
		}
	}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() {
		log.SetOutput(previous)
		checkPublic(t, logs.String())
		if strings.Contains(logs.String(), "ABCD-EFGH") {
			t.Fatal("log disclosed device code")
		}
	})
	return e
}

type actor struct {
	bearer, subject string
	operator        bool
}

func (a actor) fields() []string {
	pairs := []string{"authorization", "Bearer " + a.bearer}
	if a.subject != "" {
		pairs = append(pairs, "x-forge-subscriber", a.subject)
	}
	if a.operator {
		pairs = append(pairs, "x-forge-operator", "true")
	}
	return pairs
}

func (a actor) ctx(t *testing.T) context.Context {
	t.Helper()
	return metadata.NewOutgoingContext(t.Context(), metadata.Pairs(a.fields()...))
}

func (a actor) rest(t *testing.T, addr, method, path, body string, want int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for key, values := range metadata.Pairs(a.fields()...) {
		req.Header.Set(key, values[0])
	}
	// The gateway's metadata escape hatch must grant no authority.
	req.Header.Set("Grpc-Metadata-X-Forge-Subscriber", "alice")
	req.Header.Set("Grpc-Metadata-X-Forge-Operator", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d (read error %v)", method, path, resp.StatusCode, want, err)
	}
	checkPublic(t, string(out))
	return string(out)
}

func checkPublic(t *testing.T, data string) {
	t.Helper()
	for _, secret := range []string{delegate, "synthetic-saved", "synthetic-replacement", "synthetic-invalid",
		"synthetic-native-secret", "synthetic-native-refresh", "synthetic-native-id", "synthetic-private-diagnostic",
		"client-credential", "competing-client", "synthetic-competing-"} {
		if strings.Contains(data, secret) {
			t.Fatal("response or log disclosed a synthetic credential or diagnostic")
		}
	}
}
