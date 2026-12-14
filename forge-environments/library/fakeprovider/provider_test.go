package fakeprovider_test

import (
	"errors"
	"testing"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

func TestProviderDefaultsAndTracking(t *testing.T) {
	ctx := t.Context()
	p := fakeprovider.New(fakeprovider.Config{})

	inst, err := p.Create(ctx, environments.ProvisionRequest{
		ResourceID: "res-1",
		Segment:    environments.SegmentStable,
	})
	if err != nil || !p.HasInstance(inst.Handle) || p.InstanceCount() != 1 {
		t.Fatalf("unexpected create state: %+v err=%v", inst, err)
	}

	work, err := p.RunWorkload(ctx, inst.Handle, environments.WorkloadInput{
		Command: []string{"cat"},
		Stdin:   []byte("payload"),
	})
	if err != nil || string(work.Stdout) != "cat\npayload" {
		t.Fatalf("unexpected workload output: %+v err=%v", work, err)
	}

	demo, err := p.OpenDemo(ctx, inst.Handle, environments.DemoRequest{
		DemoID:   "demo-1",
		Port:     3000,
		Protocol: "http",
	})
	if err != nil || !p.HasDemo(inst.Handle, demo.Handle) || p.DemoCount(inst.Handle) != 1 {
		t.Fatalf("unexpected demo state: %+v err=%v", demo, err)
	}

	if err = p.CloseDemo(ctx, inst.Handle, demo.Handle); err != nil || p.DemoCount(inst.Handle) != 0 {
		t.Fatalf("failed to close demo: %v", err)
	}
	if err = p.Stop(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}
	if _, err = p.RunWorkload(ctx, inst.Handle, environments.WorkloadInput{Command: []string{"ls"}}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("expected ErrInactive on stopped instance, got %v", err)
	}
	if _, err = p.Restart(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}
	if err = p.Delete(ctx, inst.Handle); err != nil || p.InstanceCount() != 0 {
		t.Fatalf("delete failed: %v", err)
	}
	if _, err = p.Inspect(ctx, inst.Handle); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
