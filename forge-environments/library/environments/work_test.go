package environments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

func TestWorkloadInputResultsAndTimeout(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC))
	store := &environments.MemoryStore{}

	var captured environments.WorkloadInput
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		Now:  clock.Now,
		OnRunWorkload: func(callCtx context.Context, _ string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			captured = in
			if len(in.Command) > 0 && in.Command[0] == "hang" {
				<-callCtx.Done()
				return environments.WorkloadResult{}, callCtx.Err()
			}
			return environments.WorkloadResult{
				ExitCode:   0,
				Stdout:     []byte("tests passed"),
				Stderr:     []byte("warn"),
				StartedAt:  clock.Now(),
				FinishedAt: clock.Now().Add(2 * time.Second),
			}, nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	res, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}

	// Input validation.
	tooManyFiles := make(map[string][]byte, environments.MaxWorkloadFiles+1)
	for i := range environments.MaxWorkloadFiles + 1 {
		tooManyFiles[fmt.Sprintf("f%d.txt", i)] = []byte("x")
	}
	for name, bad := range map[string]environments.WorkloadInput{
		"empty_command":   {},
		"blank_cmd_0":     {Command: []string{""}},
		"nul_in_arg":      {Command: []string{"echo", "a\x00b"}},
		"bad_env_key":     {Command: []string{"env"}, Env: map[string]string{"A=B": "1"}},
		"negative_timers": {Command: []string{"echo"}, Timeout: -time.Second},
		"empty_file_path": {Command: []string{"echo"}, Files: map[string][]byte{"": []byte("x")}},
		"abs_file_path":   {Command: []string{"echo"}, Files: map[string][]byte{"/etc/passwd": []byte("x")}},
		"parent_traverse": {Command: []string{"echo"}, Files: map[string][]byte{"../escape": []byte("x")}},
		"nested_traverse": {Command: []string{"echo"}, Files: map[string][]byte{"a/../b": []byte("x")}},
		"dot_file_path":   {Command: []string{"echo"}, Files: map[string][]byte{".": []byte("x")}},
		"backslash_path":  {Command: []string{"echo"}, Files: map[string][]byte{`a\b`: []byte("x")}},
		"trailing_slash":  {Command: []string{"echo"}, Files: map[string][]byte{"dir/": []byte("x")}},
		"newline_path":    {Command: []string{"echo"}, Files: map[string][]byte{"a\nb": []byte("x")}},
		"too_many_files":  {Command: []string{"echo"}, Files: tooManyFiles},
		"files_too_large": {Command: []string{"echo"}, Files: map[string][]byte{"big.bin": make([]byte, environments.MaxWorkloadFileBytes+1)}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err = broker.RunWorkload(ctx, res.ID, bad); !errors.Is(err, environments.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s, got %v", name, err)
			}
		})
	}

	files := map[string][]byte{"cmd/main.go": []byte("package main")}
	out, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"go", "test", "./..."},
		WorkDir: "/workspace",
		Env:     map[string]string{"CI": "1"},
		Stdin:   []byte("input"),
		Files:   files,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	files["cmd/main.go"][0] = 'X'
	if out.ResourceID != res.ID || out.ExitCode != 0 || string(out.Stdout) != "tests passed" || string(out.Stderr) != "warn" {
		t.Fatalf("unexpected workload result: %+v", out)
	}
	if captured.WorkDir != "/workspace" || captured.Env["CI"] != "1" || string(captured.Stdin) != "input" ||
		string(captured.Files["cmd/main.go"]) != "package main" {
		t.Fatalf("provider did not receive isolated workload input: %+v", captured)
	}

	// Timeout cancels provider context without corrupting resource state.
	if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"hang"},
		Timeout: 20 * time.Millisecond,
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	got, err := broker.Get(ctx, res.ID)
	if err != nil || got.State != environments.StateRunning {
		t.Fatalf("workload timeout should not break running resource: %+v err=%v", got, err)
	}
}

func TestWorkloadOutputBoundingAndBackground(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}

	utf8Out := append(bytes.Repeat([]byte("a"), environments.MaxWorkloadOutputBytes-1), []byte("€end")...)
	bigErr := bytes.Repeat([]byte("e"), environments.MaxWorkloadOutputBytes+32)

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnRunWorkload: func(_ context.Context, _ string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			if in.Background {
				return environments.WorkloadResult{Background: true, ProcessID: "svc-1"}, nil
			}
			if in.Command[0] == "pre-truncated" {
				return environments.WorkloadResult{
					Stdout:          []byte("short"),
					StdoutTruncated: true,
				}, nil
			}
			return environments.WorkloadResult{
				ExitCode: 2,
				Stdout:   utf8Out,
				Stderr:   bigErr,
			}, nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	res, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}

	out, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"build"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 2 || !out.StdoutTruncated || !out.StderrTruncated {
		t.Fatalf("expected truncated nonzero output: exit=%d trunc=%v/%v", out.ExitCode, out.StdoutTruncated, out.StderrTruncated)
	}
	if len(out.Stdout) != environments.MaxWorkloadOutputBytes-1 || !utf8.Valid(out.Stdout) {
		t.Fatalf("stdout len=%d valid=%v", len(out.Stdout), utf8.Valid(out.Stdout))
	}
	if len(out.Stderr) != environments.MaxWorkloadOutputBytes {
		t.Fatalf("stderr len=%d, want %d", len(out.Stderr), environments.MaxWorkloadOutputBytes)
	}

	pre, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"pre-truncated"}})
	if err != nil || !pre.StdoutTruncated {
		t.Fatalf("provider truncation flag lost: %+v err=%v", pre, err)
	}

	bg, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command:    []string{"server"},
		Background: true,
	})
	if err != nil || !bg.Background || bg.ProcessID != "svc-1" {
		t.Fatalf("unexpected background result: %+v err=%v", bg, err)
	}
}

func TestDemoLifecycleExpirationAndCleanupOnStopAndDelete(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC))
	store := &environments.MemoryStore{}
	provider := fakeprovider.New(fakeprovider.Config{Name: "alpha", Now: clock.Now})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	resExp := clock.Now().Add(time.Hour)
	res, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &resExp,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Invalid demo inputs.
	past := clock.Now().Add(-time.Minute)
	tooLate := resExp.Add(time.Minute)
	for name, bad := range map[string]environments.DemoInput{
		"port_zero":       {Port: 0},
		"port_high":       {Port: 70000},
		"bad_protocol":    {Port: 8080, Protocol: "ftp"},
		"past_expiry":     {Port: 8080, ExpiresAt: &past},
		"exceeds_vm_exp":  {Port: 8080, ExpiresAt: &tooLate},
		"newline_in_name": {Port: 8080, Name: "bad\nname"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err = broker.RequestDemo(ctx, res.ID, bad); !errors.Is(err, environments.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s, got %v", name, err)
			}
		})
	}

	// Default protocol is http and omitted expiration inherits on-demand resource deadline.
	d1, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if d1.ResourceID != res.ID || d1.Protocol != "http" || d1.URL == "" || d1.ExpiresAt == nil || !d1.ExpiresAt.Equal(resExp) {
		t.Fatalf("unexpected demo endpoint: %+v", d1)
	}

	// Second demo with explicit earlier expiration and https protocol.
	d2Exp := clock.Now().Add(15 * time.Minute)
	d2, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8443, Protocol: "https", ExpiresAt: &d2Exp})
	if err != nil {
		t.Fatal(err)
	}

	demos, err := broker.ListDemos(ctx, res.ID)
	if err != nil || len(demos) != 2 {
		t.Fatalf("expected 2 demos, got %+v err=%v", demos, err)
	}
	insp, err := broker.Inspect(ctx, res.ID)
	if err != nil || len(insp.Demos) != 2 {
		t.Fatalf("expected 2 demos in inspection, got %+v err=%v", insp.Demos, err)
	}

	// Explicit CloseDemo cleans up d1.
	if err = broker.CloseDemo(ctx, res.ID, d1.ID); err != nil {
		t.Fatal(err)
	}
	if err = broker.CloseDemo(ctx, res.ID, d1.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second CloseDemo, got %v", err)
	}

	// Stop closes remaining active demo d2 before stopping the VM.
	if _, err = broker.Stop(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if provider.DemoCount("alpha-vm-1") != 0 {
		t.Fatalf("expected Stop to clean up active demos, remaining=%d", provider.DemoCount("alpha-vm-1"))
	}
	demos, err = broker.ListDemos(ctx, res.ID)
	if err != nil || len(demos) != 0 {
		t.Fatalf("expected 0 tracked demos after Stop, got %+v err=%v", demos, err)
	}
	_ = d2

	// Restart, open another demo, and verify Delete cleans up both demo and VM.
	if _, err = broker.Restart(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 9000, Protocol: "tcp"}); err != nil {
		t.Fatal(err)
	}
	if provider.DemoCount("alpha-vm-1") != 1 {
		t.Fatalf("expected 1 active demo before Delete")
	}
	if err = broker.Delete(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if provider.InstanceCount() != 0 {
		t.Fatalf("expected provider instance deleted")
	}
}

func TestDemoRedactionMetadataRestartAndIdempotentClose(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	store := &environments.MemoryStore{}

	const secretURL = "https://8080-signed-secret-token.preview.example/app"
	const secretHandle = "8080:signed-secret-token"
	var closed []string
	closeNotFound := false

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		Now:  clock.Now,
		OnOpenDemo: func(_ context.Context, _ string, _ environments.DemoRequest) (environments.DemoAllocation, error) {
			tightExp := clock.Now().Add(20 * time.Minute)
			return environments.DemoAllocation{
				Handle:    secretHandle,
				URL:       secretURL,
				ExpiresAt: &tightExp,
				Access:    environments.DemoAccessBearerLink,
				Details:   map[string]string{"vendor": "alpha", "scope": "port"},
			}, nil
		},
		OnCloseDemo: func(_ context.Context, _, demoHandle string) error {
			closed = append(closed, demoHandle)
			if closeNotFound {
				return environments.ErrNotFound
			}
			return nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	resExp := clock.Now().Add(2 * time.Hour)
	res, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &resExp,
	})
	if err != nil {
		t.Fatal(err)
	}

	demo, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080, Name: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if demo.URL != secretURL || demo.Access != environments.DemoAccessBearerLink || demo.Details["scope"] != "port" {
		t.Fatalf("unexpected demo fields: url=%q access=%q details=%v", demo.URL, demo.Access, demo.Details)
	}
	wantExp := clock.Now().Add(20 * time.Minute)
	if demo.ExpiresAt == nil || !demo.ExpiresAt.Equal(wantExp) {
		t.Fatalf("provider tightened expiration lost: got %v want %v", demo.ExpiresAt, wantExp)
	}
	if demo.ExpiredAt(clock.Now()) || !demo.ExpiredAt(wantExp) {
		t.Fatalf("ExpiredAt did not match demo deadline")
	}

	// Sensitive URL and provider handle stay out of fmt and slog output, while JSON keeps URL for callers.
	snap, err := store.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec := snap.Resources[res.ID].Demos[demo.ID]
	alloc := environments.DemoAllocation{Handle: secretHandle, URL: secretURL, Access: environments.DemoAccessBearerLink}

	var logBuf bytes.Buffer
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("demo", "endpoint", demo, "record", rec, "alloc", alloc)
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("demo", "endpoint", demo, "record", rec, "alloc", alloc)
	formatted := fmt.Sprintf("%v %+v %#v %s | %v %+v %#v | %v %+v %#v", demo, demo, demo, demo, rec, rec, rec, alloc, alloc, alloc)
	combined := logBuf.String() + formatted
	if strings.Contains(combined, "signed-secret-token") || strings.Contains(combined, secretURL) {
		t.Fatalf("sensitive demo link or handle leaked to logs/fmt: %s", combined)
	}
	rawJSON, err := json.Marshal(demo)
	if err != nil || !strings.Contains(string(rawJSON), secretURL) {
		t.Fatalf("expected JSON serialization to preserve caller URL: %s err=%v", rawJSON, err)
	}

	// Direct Restart from running state closes tracked demos before restarting.
	if _, err = broker.Restart(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if len(closed) != 1 || closed[0] != secretHandle {
		t.Fatalf("expected Restart to close active demo, closed=%v", closed)
	}
	demos, err := broker.ListDemos(ctx, res.ID)
	if err != nil || len(demos) != 0 {
		t.Fatalf("expected 0 tracked demos after direct Restart, got %+v err=%v", demos, err)
	}

	// Caller can obtain a fresh demo after Restart; vendor ErrNotFound on CloseDemo still clears tracking.
	fresh, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	closeNotFound = true
	if err = broker.CloseDemo(ctx, res.ID, fresh.ID); err != nil {
		t.Fatalf("CloseDemo should treat vendor ErrNotFound as already closed, got %v", err)
	}
	if demos, err = broker.ListDemos(ctx, res.ID); err != nil || len(demos) != 0 {
		t.Fatalf("expected 0 demos after idempotent CloseDemo, got %+v err=%v", demos, err)
	}
}
