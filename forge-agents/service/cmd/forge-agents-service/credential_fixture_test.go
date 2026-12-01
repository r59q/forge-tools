package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/metadata"
)

const delegate = "synthetic-delegation-bearer"

func setupInstallation(t *testing.T) installation {
	t.Helper()
	e := newInstallation(t)
	fakeAnthropic(t)
	fakeGemini(t)
	t.Setenv("GEMINI_API_KEY", "")
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "delegate")
	if err := os.WriteFile(tokenPath, []byte(delegate), 0o600); err != nil {
		t.Fatal(err)
	}
	e.args = append(e.args, "--delegation-token-file="+tokenPath, "--clients=codex,claude,gemini", "--codex-device-auth=true", "--claude-assisted-login=true")
	// The fake CLI checks the launch contract. The image probe reads the actual template.
	e.args = append(e.args, "--gemini-settings-file=/etc/hosts")
	for _, name := range []string{"codex", "claude", "gemini"} {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile("testdata/" + name + "-credential.sh")
		if err != nil {
			t.Fatal(err)
		}
		if name == "codex" {
			e.codexPath = path
		}
		if err := os.WriteFile(path, data, 0o700); err != nil {
			t.Fatal(err)
		}
		e.args = append(e.args, "--"+name+"-path="+path)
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
