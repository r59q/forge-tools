package daytona

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

func newBrokerEnvWithClock(t *testing.T, now func() time.Time, change func(*Config)) (brokerEnv, *Provider) {
	t.Helper()

	fake := newFakeDaytona(t)
	cfg := fake.config()
	if change != nil {
		change(&cfg)
	}

	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	store := &environments.MemoryStore{}
	b, err := environments.New(context.Background(), environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{Vendor: p},
		Now:       now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	return brokerEnv{broker: b, store: store, fake: fake}, p
}

func TestWorkloadTargetsSelectedRentalNotBrokerHost(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res1, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	res2, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	localCanary := filepath.Join(t.TempDir(), "must-not-run-locally")
	out, err := e.broker.RunWorkload(ctx, res2.ID, environments.WorkloadInput{
		WorkDir: "app",
		Files: map[string][]byte{
			"go.mod":          []byte("module example.com/app\n\ngo 1.27\n"),
			"cmd/app/main.go": []byte("package main\nfunc main() {}\n"),
		},
		Command: []string{"sh", "-c", "touch " + localCanary + " && go test ./..."},
		Env:     map[string]string{"CGO_ENABLED": "0", "GOFLAGS": "-v"},
		Stdin:   []byte("test-input"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.ResourceID != res2.ID || out.ExitCode != 0 || string(out.Stdout) != "ok\n" || out.Background {
		t.Fatalf("unexpected result: %+v", out)
	}
	if out.StartedAt.IsZero() || out.FinishedAt.IsZero() {
		t.Fatalf("missing timestamps: %+v", out)
	}

	// Execution must never run on the broker host.
	if _, statErr := os.Stat(localCanary); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("workload touched broker host filesystem: %v", statErr)
	}

	// Staged files must land only in sb-2, in sorted order, never in sb-1.
	if len(e.fake.sandboxFiles("sb-1")) != 0 {
		t.Fatalf("unselected rental sb-1 received files: %v", e.fake.sandboxFiles("sb-1"))
	}
	uploads := e.fake.uploadLog()
	if len(uploads) != 2 || uploads[0].sandboxID != "sb-2" || uploads[1].sandboxID != "sb-2" {
		t.Fatalf("uploads = %+v", uploads)
	}
	if uploads[0].path != "app/cmd/app/main.go" || uploads[1].path != "app/go.mod" {
		t.Fatalf("upload paths = %q, %q", uploads[0].path, uploads[1].path)
	}

	// Exec must target only sb-2 and clean up its ephemeral session.
	execs := e.fake.execLog()
	if len(execs) != 1 || execs[0].sandboxID != "sb-2" || execs[0].req.RunAsync {
		t.Fatalf("execs = %+v", execs)
	}
	wantCmd := "cd 'app' && printf '%s' 'test-input' | env 'CGO_ENABLED=0' 'GOFLAGS=-v' 'sh' '-c' 'touch " +
		localCanary + " && go test ./...'"
	if execs[0].req.Command != wantCmd {
		t.Fatalf("command = %q\nwant      %q", execs[0].req.Command, wantCmd)
	}
	if e.fake.activeSessionCount("sb-1") != 0 || e.fake.activeSessionCount("sb-2") != 0 {
		t.Fatalf("ephemeral session leaked: sb-1=%d sb-2=%d", e.fake.activeSessionCount("sb-1"), e.fake.activeSessionCount("sb-2"))
	}
	if deleted := e.fake.deletedSessionLog(); len(deleted) != 1 || deleted[0] != "sb-2/"+execs[0].sessionID {
		t.Fatalf("deleted sessions = %v", deleted)
	}
	_ = res1
}

func TestWorkloadOutcomesDistinguishable(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Nonzero exit is a completed workload, not an error.
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			code := 2
			return SessionExecuteResponse{ExitCode: &code, Stdout: "FAIL\n", Stderr: "test failed\n"}, 0, ""
		}
	})
	failOut, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"go", "test"}})
	if err != nil {
		t.Fatalf("nonzero exit returned error: %v", err)
	}
	if failOut.ExitCode != 2 || string(failOut.Stdout) != "FAIL\n" || string(failOut.Stderr) != "test failed\n" {
		t.Fatalf("unexpected nonzero result: %+v", failOut)
	}

	// 2. Fallback to combined output field when stdout/stderr are omitted.
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			code := 0
			return SessionExecuteResponse{ExitCode: &code, Output: "combined log\n"}, 0, ""
		}
	})
	comb, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"go", "build"}})
	if err != nil || comb.ExitCode != 0 || string(comb.Stdout) != "combined log\n" || len(comb.Stderr) != 0 {
		t.Fatalf("combined output: %+v err=%v", comb, err)
	}

	// 3. Timeout via WorkloadInput.Timeout interrupts exec and cleans up remote session.
	execStarted := make(chan struct{}, 1)
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(reqCtx context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			select {
			case execStarted <- struct{}{}:
			default:
			}
			<-reqCtx.Done()
			return SessionExecuteResponse{}, 0, ""
		}
	})
	deletedBefore := len(e.fake.deletedSessionLog())
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"sleep", "60"},
		Timeout: 30 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, environments.ErrProvider) || errors.Is(err, context.Canceled) {
		t.Fatalf("timeout err = %v", err)
	}
	if len(e.fake.deletedSessionLog()) != deletedBefore+1 || e.fake.activeSessionCount("sb-1") != 0 {
		t.Fatalf("timed-out session not cleaned up: deleted=%v active=%d", e.fake.deletedSessionLog(), e.fake.activeSessionCount("sb-1"))
	}

	// 4. Caller cancellation interrupts exec and cleans up remote session.
	cancelReady := make(chan struct{}, 1)
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(reqCtx context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			cancelReady <- struct{}{}
			<-reqCtx.Done()
			return SessionExecuteResponse{}, 0, ""
		}
	})
	cancelCtx, cancel := context.WithCancel(ctx)
	go func() {
		<-cancelReady
		cancel()
	}()
	deletedBefore = len(e.fake.deletedSessionLog())
	_, err = e.broker.RunWorkload(cancelCtx, res.ID, environments.WorkloadInput{Command: []string{"sleep", "60"}})
	if !errors.Is(err, context.Canceled) || errors.Is(err, environments.ErrProvider) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel err = %v", err)
	}
	if len(e.fake.deletedSessionLog()) != deletedBefore+1 || e.fake.activeSessionCount("sb-1") != 0 {
		t.Fatalf("canceled session not cleaned up: deleted=%v active=%d", e.fake.deletedSessionLog(), e.fake.activeSessionCount("sb-1"))
	}

	// 5. Vendor 503 failure returns *APIError wrapping ErrProvider and cleans up session.
	e.fake.update(func(f *fakeDaytona) { f.onExec = nil })
	e.fake.fail("POST /toolbox/{h}/process/session/{sid}/exec", http.StatusServiceUnavailable)
	deletedBefore = len(e.fake.deletedSessionLog())
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("vendor 503 err = %v", err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("vendor 503 misclassified as context error: %v", err)
	}
	if len(e.fake.deletedSessionLog()) != deletedBefore+1 {
		t.Fatalf("failed exec session not cleaned up: %v", e.fake.deletedSessionLog())
	}

	// 6. Upload and session-create vendor failures wrap ErrProvider.
	e.fake.fail("POST /toolbox/{h}/files/upload", http.StatusBadGateway)
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"true"},
		Files:   map[string][]byte{"a.txt": []byte("x")},
	})
	if !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("upload 502 err = %v", err)
	}

	e.fake.fail("POST /toolbox/{h}/process/session", http.StatusInternalServerError)
	if _, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("session create 500 err = %v", err)
	}

	// 7. Missing exitCode or malformed JSON or oversized response -> ErrProvider (never false success).
	e.fake.update(func(f *fakeDaytona) { f.rawExecResponse = `{"cmdId":"c1"}` })
	if _, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("missing exitCode err = %v", err)
	}

	e.fake.update(func(f *fakeDaytona) { f.rawExecResponse = `{not json` })
	if _, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("malformed json err = %v", err)
	}

	// 8. Resource remains running after all workload failures and interruptions.
	got, err := e.broker.Get(ctx, res.ID)
	if err != nil || got.State != environments.StateRunning {
		t.Fatalf("resource state corrupted: %+v err=%v", got, err)
	}
}

func TestWorkloadTransportAndResponseSizeFailures(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// Oversized wire response (> maxWorkloadResponseBytes) fails with ErrProvider.
	huge := `{"cmdId":"c1","exitCode":0,"stdout":"` + strings.Repeat("a", int(maxWorkloadResponseBytes)+64) + `"}`
	e.fake.update(func(f *fakeDaytona) { f.rawExecResponse = huge })
	if _, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("oversized response err = %v", err)
	}

	// Closed toolbox server yields a transport error wrapping ErrProvider.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.ToolboxProxyURL = deadURL })

	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}})
	if !errors.Is(err, environments.ErrProvider) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("transport err = %v", err)
	}
	e.assertNoSecrets(t, err)
}

func TestWorkloadBoundedOutputAndInvalidUTF8(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// Exact 1 MiB output is not truncated.
	exact := strings.Repeat("x", environments.MaxWorkloadOutputBytes)
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			code := 0
			return SessionExecuteResponse{ExitCode: &code, Stdout: exact}, 0, ""
		}
	})
	out, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"exact"}})
	if err != nil || out.StdoutTruncated || len(out.Stdout) != environments.MaxWorkloadOutputBytes {
		t.Fatalf("exact output: len=%d trunc=%v err=%v", len(out.Stdout), out.StdoutTruncated, err)
	}

	// Over 1 MiB stdout with a multi-byte UTF-8 rune crossing the boundary and
	// invalid UTF-8 bytes, plus over 1 MiB stderr.
	prefix := strings.Repeat("a", environments.MaxWorkloadOutputBytes-4)
	overOut := "\xff" + prefix + "€tail"
	overErr := strings.Repeat("e", environments.MaxWorkloadOutputBytes+128)
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			code := 1
			return SessionExecuteResponse{ExitCode: &code, Stdout: overOut, Stderr: overErr}, 0, ""
		}
	})

	trunc, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"noisy"}})
	if err != nil {
		t.Fatal(err)
	}
	if trunc.ExitCode != 1 || !trunc.StdoutTruncated || !trunc.StderrTruncated {
		t.Fatalf("truncation flags: exit=%d stdout=%v stderr=%v", trunc.ExitCode, trunc.StdoutTruncated, trunc.StderrTruncated)
	}
	if len(trunc.Stdout) > environments.MaxWorkloadOutputBytes || !utf8.Valid(trunc.Stdout) {
		t.Fatalf("invalid bounded stdout: len=%d valid=%v", len(trunc.Stdout), utf8.Valid(trunc.Stdout))
	}
	if !strings.HasPrefix(string(trunc.Stdout), "\ufffd") {
		t.Fatalf("expected invalid UTF-8 replacement rune at start of stdout")
	}
	if len(trunc.Stderr) != environments.MaxWorkloadOutputBytes {
		t.Fatalf("stderr len = %d, want %d", len(trunc.Stderr), environments.MaxWorkloadOutputBytes)
	}
}

func TestWorkloadExcludesAndRedactsSecrets(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	// Host env containing provider and connector secrets must never reach the workload.
	const connectorSecret = "forge-connector-secret-canary"
	t.Setenv("DAYTONA_API_KEY", testKey)
	t.Setenv("FORGE_CONNECTOR_TOKEN", connectorSecret)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Workload inputs carrying the configured provider API key are rejected before vendor calls.
	callsBefore := len(e.fake.callLog())
	for name, bad := range map[string]environments.WorkloadInput{
		"command":   {Command: []string{"echo", testKey}},
		"workdir":   {Command: []string{"true"}, WorkDir: "/tmp/" + testKey},
		"env_key":   {Command: []string{"true"}, Env: map[string]string{testKey: "1"}},
		"env_val":   {Command: []string{"true"}, Env: map[string]string{"TOKEN": testKey}},
		"stdin":     {Command: []string{"cat"}, Stdin: []byte("key=" + testKey)},
		"file_name": {Command: []string{"true"}, Files: map[string][]byte{testKey + ".txt": []byte("ok")}},
		"file_body": {Command: []string{"true"}, Files: map[string][]byte{"cfg.txt": []byte(testKey)}},
	} {
		t.Run("reject_"+name, func(t *testing.T) {
			_, runErr := e.broker.RunWorkload(ctx, res.ID, bad)
			if !errors.Is(runErr, environments.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s, got %v", name, runErr)
			}
			if strings.Contains(runErr.Error(), testKey) {
				t.Fatalf("error leaked secret: %v", runErr)
			}
		})
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("rejected secret inputs reached vendor: %v", e.fake.callLog()[callsBefore:])
	}

	// 2. Vendor outputs echoing the provider key (including across the 1 MiB boundary) are redacted.
	boundary := strings.Repeat("b", environments.MaxWorkloadOutputBytes-5) + testKey + "after"
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			code := 0
			return SessionExecuteResponse{
				CmdID:    "cmd-" + testKey,
				ExitCode: &code,
				Stdout:   boundary,
				Stderr:   "warn " + testKey,
			}, 0, ""
		}
	})
	out, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"go", "test"},
		Files:   map[string][]byte{"main.go": []byte("package main\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.StdoutTruncated || strings.Contains(string(out.Stdout), testKey[:8]) {
		t.Fatalf("secret or partial secret survived truncation: trunc=%v tail=%q", out.StdoutTruncated, string(out.Stdout[len(out.Stdout)-20:]))
	}
	if !strings.Contains(string(out.Stderr), redacted) {
		t.Fatalf("expected redacted stderr, got %q", string(out.Stderr))
	}
	e.assertNoSecrets(t, out)

	// Outgoing exec and upload payloads never carry provider or connector secrets.
	execs := e.fake.execLog()
	if strings.Contains(execs[0].raw, testKey) || strings.Contains(execs[0].raw, connectorSecret) || strings.Contains(execs[0].raw, envCanary) {
		t.Fatalf("exec request carried secret: %s", execs[0].raw)
	}
	for _, up := range e.fake.uploadLog() {
		if bytes.Contains(up.content, []byte(testKey)) || bytes.Contains(up.content, []byte(connectorSecret)) {
			t.Fatalf("upload carried secret: %s", up.path)
		}
	}

	// 3. Background service ProcessID also redacts echoed key.
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			return SessionExecuteResponse{CmdID: "cmd-" + testKey}, 0, ""
		}
	})
	svc, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command:    []string{"./server"},
		Background: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.assertNoSecrets(t, svc)

	// 4. Vendor error message echoing the provider key is redacted.
	e.fake.update(func(f *fakeDaytona) {
		f.onExec = func(_ context.Context, _, _ string, _ SessionExecuteRequest) (SessionExecuteResponse, int, string) {
			return SessionExecuteResponse{}, http.StatusInternalServerError, "boom " + testKey
		}
	})
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}})
	if err == nil {
		t.Fatal("expected vendor error")
	}
	e.assertNoSecrets(t, err)
}

func TestWorkloadBackgroundServiceContinuesDuringPreview(t *testing.T) {
	ctx := context.Background()
	e, p := newBrokerEnvWithClock(t, nil, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// Start a temporary HTTP service in the rental.
	svc, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		WorkDir: "demo",
		Files: map[string][]byte{
			"server.py": []byte("import http.server; http.server.test(port=8080)\n"),
		},
		Command:    []string{"python3", "server.py"},
		Background: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.Background || svc.ProcessID == "" || svc.StartedAt.IsZero() || !svc.FinishedAt.IsZero() {
		t.Fatalf("unexpected service result: %+v", svc)
	}

	sessionID := strings.Split(svc.ProcessID, "/")[0]
	if !e.fake.sessionRunning("sb-1", sessionID) {
		t.Fatalf("service session %q is not running", sessionID)
	}

	// Request a preview URL for the running service while it stays alive.
	sb, err := p.Resolve(ctx, e.record(t).ProviderHandle)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err = p.Client().API(ctx, http.MethodGet, "/sandbox/"+sb.ID+"/ports/8080/preview-url", nil, &preview); err != nil {
		t.Fatal(err)
	}
	if preview.URL != "https://8080-sb-1.proxy.daytona.example" {
		t.Fatalf("preview = %+v", preview)
	}
	if !e.fake.sessionRunning("sb-1", sessionID) {
		t.Fatalf("service session stopped during preview request")
	}

	// A separate foreground health check succeeds while the background service keeps running.
	check, err := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"curl", "-sf", "http://127.0.0.1:8080/health"},
	})
	if err != nil || check.ExitCode != 0 {
		t.Fatalf("health check: %+v err=%v", check, err)
	}
	if !e.fake.sessionRunning("sb-1", sessionID) || e.fake.activeSessionCount("sb-1") != 1 {
		t.Fatalf("expected only service session running, active=%d", e.fake.activeSessionCount("sb-1"))
	}

	// Startup failure cleans up its session so none leaks.
	e.fake.fail("POST /toolbox/{h}/process/session/{sid}/exec", http.StatusInternalServerError)
	if _, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command:    []string{"bad-service"},
		Background: true,
	}); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("expected vendor failure on bad service start, got %v", err)
	}
	if e.fake.activeSessionCount("sb-1") != 1 {
		t.Fatalf("failed service start leaked session: active=%d", e.fake.activeSessionCount("sb-1"))
	}

	// Stopping the rental ends the background service.
	if _, err = e.broker.Stop(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if e.fake.sessionRunning("sb-1", sessionID) {
		t.Fatalf("service still running after Stop")
	}
}

func TestWorkloadRejectsStoppedExpiredAndDeletedResources(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	e, _ := newBrokerEnvWithClock(t, clock, nil)

	// 1. Stopped resource in broker: rejected with ErrInactive and zero vendor calls.
	stoppedRes, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.broker.Stop(ctx, stoppedRes.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := len(e.fake.callLog())
	if _, err = e.broker.RunWorkload(ctx, stoppedRes.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("stopped resource err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("stopped resource triggered vendor call")
	}

	// 2. Expired on-demand resource in broker: rejected with ErrExpired and zero vendor calls.
	deadline := clock().Add(10 * time.Minute)
	expIn := onDemand()
	expIn.ExpiresAt = &deadline
	expRes, err := e.broker.Create(ctx, expIn)
	if err != nil {
		t.Fatal(err)
	}
	advance(10 * time.Minute)
	callsBefore = len(e.fake.callLog())
	if _, err = e.broker.RunWorkload(ctx, expRes.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expired resource err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("expired resource triggered vendor call")
	}

	// 3. Deleted resource in broker: rejected with ErrNotFound and zero vendor calls.
	delRes, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	if err = e.broker.Delete(ctx, delRes.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore = len(e.fake.callLog())
	if _, err = e.broker.RunWorkload(ctx, delRes.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("deleted resource err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("deleted resource triggered vendor call")
	}

	// 4. Out-of-band stopped and deleted sandboxes on Daytona fail before staging or exec.
	liveRes, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	uploadsBefore := len(e.fake.uploadLog())
	execsBefore := len(e.fake.execLog())

	e.fake.set("sb-4", func(sb *fakeSandbox) { sb.State = StateStopped })
	_, err = e.broker.RunWorkload(ctx, liveRes.ID, environments.WorkloadInput{
		Command: []string{"true"},
		Files:   map[string][]byte{"a.go": []byte("package a\n")},
	})
	if !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("vendor-stopped err = %v", err)
	}

	e.fake.set("sb-4", func(sb *fakeSandbox) { sb.State = StateDestroyed })
	_, err = e.broker.RunWorkload(ctx, liveRes.ID, environments.WorkloadInput{
		Command: []string{"true"},
		Files:   map[string][]byte{"a.go": []byte("package a\n")},
	})
	if !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("vendor-deleted err = %v", err)
	}
	if len(e.fake.uploadLog()) != uploadsBefore || len(e.fake.execLog()) != execsBefore {
		t.Fatalf("unavailable vendor sandbox received upload or exec calls")
	}
}

func TestWorkloadShellEncodingStdinLimitsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// Oversized stdin fails validation before any vendor call.
	callsBefore := len(e.fake.callLog())
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"cat"},
		Stdin:   make([]byte, maxStdinBytes+1),
	})
	if !errors.Is(err, environments.ErrInvalid) || len(e.fake.callLog()) != callsBefore {
		t.Fatalf("oversized stdin: err=%v calls=%d", err, len(e.fake.callLog())-callsBefore)
	}

	// Binary stdin with NUL and invalid UTF-8 is octal-escaped and args are single-quoted.
	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"echo", "it's $HOME `id`"},
		Stdin:   []byte{0x00, '%', '\\', '\'', 'A', 0xff},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := e.fake.execLog()[0].req.Command
	want := `printf '\000\045\134\047A\377' | 'echo' 'it'\''s $HOME ` + "`id`" + `'`
	if got != want {
		t.Fatalf("binary stdin cmd = %q\nwant               %q", got, want)
	}

	// Concurrent workloads on the same running rental are race-free.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, runErr := e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
				Command: []string{"go", "test", "./..."},
				Files:   map[string][]byte{"main.go": []byte("package main\n")},
			})
			if runErr != nil {
				errs <- runErr
			}
		}()
	}
	wg.Wait()
	close(errs)
	for runErr := range errs {
		t.Fatalf("concurrent workload failed: %v", runErr)
	}
}
