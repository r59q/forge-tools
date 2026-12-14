package environments_test

import (
	"context"
	"errors"
	"testing"
	"time"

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
	for name, bad := range map[string]environments.WorkloadInput{
		"empty_command":   {},
		"blank_cmd_0":     {Command: []string{""}},
		"nul_in_arg":      {Command: []string{"echo", "a\x00b"}},
		"bad_env_key":     {Command: []string{"env"}, Env: map[string]string{"A=B": "1"}},
		"negative_timers": {Command: []string{"echo"}, Timeout: -time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err = broker.RunWorkload(ctx, res.ID, bad); !errors.Is(err, environments.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s, got %v", name, err)
			}
		})
	}

	out, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"go", "test", "./..."},
		WorkDir: "/workspace",
		Env:     map[string]string{"CI": "1"},
		Stdin:   []byte("input"),
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.ResourceID != res.ID || out.ExitCode != 0 || string(out.Stdout) != "tests passed" || string(out.Stderr) != "warn" {
		t.Fatalf("unexpected workload result: %+v", out)
	}
	if captured.WorkDir != "/workspace" || captured.Env["CI"] != "1" || string(captured.Stdin) != "input" {
		t.Fatalf("provider did not receive workload input: %+v", captured)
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
