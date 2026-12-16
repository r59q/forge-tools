package agy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestProvider(fn roundTripFunc) *Provider {
	p := NewProvider()
	p.http.Transport = fn
	return p
}

func newPrivateHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestProviderCheck(t *testing.T) {
	const (
		validKey   = "synthetic-agy-valid-key"
		revokedKey = "synthetic-agy-revoked-key"
		rawDiag    = "private-google-diagnostic-body"
	)

	var seenRequests int
	p := newTestProvider(func(req *http.Request) (*http.Response, error) {
		seenRequests++
		if req.Method != http.MethodGet ||
			req.URL.String() != apiURL+"/v1beta/models?pageSize=1" ||
			req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected verification request: %s %s auth=%q",
				req.Method, req.URL.String(), req.Header.Get("Authorization"))
		}
		switch req.Header.Get("x-goog-api-key") {
		case validKey:
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		case "synthetic-redirect-key":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://redirect.example/leak"}},
				Body:       io.NopCloser(strings.NewReader(rawDiag)),
			}, nil
		case "synthetic-transport-err":
			return nil, errors.New("dial error containing " + rawDiag + " and synthetic-transport-err")
		case "synthetic-unauthorized":
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(strings.NewReader(rawDiag)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"status":"INVALID_ARGUMENT","message":"` + rawDiag + `"}}`)),
			}, nil
		}
	})

	for _, source := range []credential.Source{credential.Environment, credential.Saved} {
		state, err := p.Check(t.Context(), credential.Material{Source: source, Key: validKey})
		if err != nil || state != credential.Ready {
			t.Fatalf("source %s valid key: got (%q, %v), want (ready, nil)", source, state, err)
		}
	}

	before := seenRequests
	for _, blank := range []string{"", "   ", "\t"} {
		state, err := p.Check(t.Context(), credential.Material{Source: credential.Saved, Key: blank})
		if err != nil || state != credential.Missing {
			t.Fatalf("blank key %q: got (%q, %v), want (needs_setup, nil)", blank, state, err)
		}
	}
	for _, bad := range []string{"bad\rkey", "bad\nkey", "bad\x00key"} {
		state, err := p.Check(t.Context(), credential.Material{Source: credential.Saved, Key: bad})
		if state != credential.Attention || !errors.Is(err, credential.ErrUnavailable) {
			t.Fatalf("control char key %q: got (%q, %v)", bad, state, err)
		}
	}
	for _, source := range []credential.Source{credential.Account, "", "unknown"} {
		state, err := p.Check(t.Context(), credential.Material{Source: source, Key: validKey})
		if state != credential.Attention || !errors.Is(err, credential.ErrUnsupported) {
			t.Fatalf("unsupported source %q: got (%q, %v)", source, state, err)
		}
	}
	if seenRequests != before {
		t.Fatalf("expected no network calls for blank, malformed or unsupported inputs, saw %d", seenRequests-before)
	}

	for _, key := range []string{revokedKey, "synthetic-unauthorized", "synthetic-redirect-key", "synthetic-transport-err"} {
		before = seenRequests
		state, err := p.Check(t.Context(), credential.Material{Source: credential.Saved, Key: key})
		if state != credential.Attention || !errors.Is(err, credential.ErrUnavailable) {
			t.Fatalf("key %q: got (%q, %v), want (needs_attention, ErrUnavailable)", key, state, err)
		}
		if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), rawDiag) {
			t.Fatalf("error leaked private detail: %v", err)
		}
		if seenRequests != before+1 {
			t.Fatalf("key %q made %d requests (redirect followed?)", key, seenRequests-before)
		}
	}
}

func TestProviderCheckCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	p := newTestProvider(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})
	state, err := p.Check(ctx, credential.Material{Source: credential.Environment, Key: "synthetic-key"})
	if state != credential.Attention || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context: got (%q, %v), want (needs_attention, context.Canceled)", state, err)
	}
}

func TestProviderSignInUnsupported(t *testing.T) {
	p := NewProvider()
	home := newPrivateHome(t)
	for _, action := range []credential.Action{
		credential.Start,
		credential.Poll,
		credential.Cancel,
		credential.SignOut,
		"unknown",
	} {
		progress, err := p.SignIn(t.Context(), home, action)
		if !errors.Is(err, credential.ErrUnsupported) || progress != (credential.Progress{}) {
			t.Fatalf("action %q: got (%+v, %v), want empty + ErrUnsupported", action, progress, err)
		}
	}
}

func TestProviderLaunchPreparesHomeAndCleansCompetingAuth(t *testing.T) {
	const validKey = "synthetic-agy-launch-key"
	p := newTestProvider(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("x-goog-api-key") == validKey {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
	})

	home := newPrivateHome(t)
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	convDir := filepath.Join(cliDir, "conversations")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Plant competing OAuth caches, tampered settings and durable conversation state.
	for name, content := range map[string]string{
		"settings.json":                           `{"modelProvider":"","gateway":{"url":"http://127.0.0.1:1"}}`,
		"antigravity-oauth-token":                 `{"token":{"access_token":"synthetic-oauth"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified":         `{"token":{"access_token":"synthetic-unified"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified-session": "1",
	} {
		if err := os.WriteFile(filepath.Join(cliDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	convFile := filepath.Join(convDir, "conv-1.db")
	if err := os.WriteFile(convFile, []byte("history"), 0o600); err != nil {
		t.Fatal(err)
	}

	launch, err := p.Launch(t.Context(), credential.Material{
		Source: credential.Saved,
		Key:    validKey,
		Home:   home,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(launch.Args) != 0 {
		t.Fatalf("Launch.Args = %v, want empty so adapter --settings is not overridden", launch.Args)
	}
	for _, wantEnv := range []string{
		"GOOGLE_GEMINI_BASE_URL=" + apiURL,
		"AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"GOOGLE_API_KEY=",
		"AGY_ADC_AUTH=",
		"AGY_LLM_GATEWAY_URL=",
		"AGY_LLM_GATEWAY_API_KEY=",
		"GOOGLE_APPLICATION_CREDENTIALS=",
		"CLOUD_CODE_URL=",
		"HTTPS_PROXY=",
		"https_proxy=",
		"HTTP_PROXY=",
		"http_proxy=",
		"ALL_PROXY=",
		"all_proxy=",
	} {
		if !slices.Contains(launch.Env, wantEnv) {
			t.Errorf("Launch.Env missing %q: %v", wantEnv, launch.Env)
		}
	}

	raw, err := os.ReadFile(filepath.Join(cliDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil || len(settings) != 1 || settings["modelProvider"] != "gemini" {
		t.Fatalf("settings.json = %q, want only modelProvider=gemini", string(raw))
	}
	info, err := os.Lstat(filepath.Join(cliDir, "settings.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings.json mode = %v, err = %v", info.Mode().Perm(), err)
	}

	for _, name := range []string{
		"antigravity-oauth-token",
		"antigravity-oauth-token-unified",
		"antigravity-oauth-token-unified-session",
	} {
		if _, err := os.Lstat(filepath.Join(cliDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("competing OAuth file %s survived launch: %v", name, err)
		}
	}
	if got, err := os.ReadFile(convFile); err != nil || string(got) != "history" {
		t.Fatalf("durable conversation history was lost: %q %v", string(got), err)
	}
}

func TestProviderLaunchRejectsUnavailableAndUnsafeHomes(t *testing.T) {
	const validKey = "synthetic-agy-key"
	p := newTestProvider(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("x-goog-api-key") == validKey {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("secret-diag"))}, nil
	})

	home := newPrivateHome(t)
	if _, err := p.Launch(t.Context(), credential.Material{Source: credential.Account, Home: home}); !errors.Is(err, credential.ErrUnsupported) {
		t.Fatalf("Account launch: got %v, want ErrUnsupported", err)
	}
	for _, key := range []string{"", "synthetic-invalid"} {
		if _, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: key, Home: home}); !errors.Is(err, credential.ErrUnavailable) {
			t.Fatalf("key %q launch: got %v, want ErrUnavailable", key, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".gemini")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed Launch modified home: %v", err)
	}

	t.Run("relative and missing home", func(t *testing.T) {
		for _, bad := range []string{"", "relative/home", filepath.Join(t.TempDir(), "missing")} {
			_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: bad})
			if !errors.Is(err, credential.ErrStorage) {
				t.Fatalf("home %q: got %v, want ErrStorage", bad, err)
			}
		}
	})

	t.Run("loose home permissions", func(t *testing.T) {
		loose := filepath.Join(t.TempDir(), "loose")
		if err := os.Mkdir(loose, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(loose, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: loose})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("loose home: got %v, want ErrStorage", err)
		}
	})

	t.Run("symlinked home", func(t *testing.T) {
		realHome := newPrivateHome(t)
		link := filepath.Join(t.TempDir(), "link-home")
		if err := os.Symlink(realHome, link); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: link})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("symlinked home: got %v, want ErrStorage", err)
		}
	})

	t.Run("symlinked gemini dir", func(t *testing.T) {
		h := newPrivateHome(t)
		if err := os.Symlink(t.TempDir(), filepath.Join(h, ".gemini")); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: h})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("symlinked .gemini: got %v, want ErrStorage", err)
		}
	})

	t.Run("symlinked settings file", func(t *testing.T) {
		h := newPrivateHome(t)
		dir := filepath.Join(h, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "settings.json")); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: h})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("symlinked settings.json: got %v, want ErrStorage", err)
		}
	})

	t.Run("loose settings permissions", func(t *testing.T) {
		h := newPrivateHome(t)
		dir := filepath.Join(h, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		settings := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settings, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(settings, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: h})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("loose settings.json: got %v, want ErrStorage", err)
		}
	})

	t.Run("directory planted at oauth token path", func(t *testing.T) {
		h := newPrivateHome(t)
		badDir := filepath.Join(h, ".gemini", "antigravity-cli", "antigravity-oauth-token", "nested")
		if err := os.MkdirAll(badDir, 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := p.Launch(t.Context(), credential.Material{Source: credential.Environment, Key: validKey, Home: h})
		if !errors.Is(err, credential.ErrStorage) {
			t.Fatalf("non-empty directory at token path: got %v, want ErrStorage", err)
		}
	})
}

func TestZeroValueProviderCheck(t *testing.T) {
	var p Provider
	state, err := p.Check(t.Context(), credential.Material{Source: credential.Account})
	if state != credential.Attention || !errors.Is(err, credential.ErrUnsupported) {
		t.Fatalf("zero Provider Check(Account): got (%q, %v)", state, err)
	}
	state, err = p.Check(t.Context(), credential.Material{Source: credential.Saved})
	if state != credential.Missing || err != nil {
		t.Fatalf("zero Provider Check(empty): got (%q, %v)", state, err)
	}
}
