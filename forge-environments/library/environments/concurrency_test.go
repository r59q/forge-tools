package environments_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

func TestConflictingOperationsOnSameResource(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}

	stopEntered := make(chan struct{})
	stopRelease := make(chan struct{})
	workEntered := make(chan struct{})
	workRelease := make(chan struct{})
	closeDemoEntered := make(chan struct{})
	closeDemoRelease := make(chan struct{})

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "alpha",
		OnStop: func(_ context.Context, _ string) error {
			close(stopEntered)
			<-stopRelease
			return nil
		},
		OnRunWorkload: func(_ context.Context, _ string, _ environments.WorkloadInput) (environments.WorkloadResult, error) {
			close(workEntered)
			<-workRelease
			return environments.WorkloadResult{ExitCode: 0}, nil
		},
		OnCloseDemo: func(_ context.Context, _, _ string) error {
			close(closeDemoEntered)
			<-closeDemoRelease
			return nil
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

	res, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}

	// 1. In-flight workload blocks Stop, Restart and Delete with ErrConflict, while Get/Inspect remain allowed.
	workDone := make(chan error, 1)
	go func() {
		_, runErr := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"sleep"}})
		workDone <- runErr
	}()
	<-workEntered

	if _, err = broker.Stop(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict stopping during workload, got %v", err)
	}
	if _, err = broker.Restart(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict restarting during workload, got %v", err)
	}
	if err = broker.Delete(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting during workload, got %v", err)
	}
	if _, err = broker.Inspect(ctx, res.ID); err != nil {
		t.Fatalf("inspect should remain allowed during workload: %v", err)
	}

	close(workRelease)
	if err = <-workDone; err != nil {
		t.Fatalf("workload failed: %v", err)
	}

	// 2. In-flight CloseDemo conflicts with duplicate CloseDemo and Stop/Delete.
	demo, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- broker.CloseDemo(ctx, res.ID, demo.ID)
	}()
	<-closeDemoEntered

	if err = broker.CloseDemo(ctx, res.ID, demo.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate CloseDemo, got %v", err)
	}
	if err = broker.Delete(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting during CloseDemo, got %v", err)
	}
	close(closeDemoRelease)
	if err = <-closeDone; err != nil {
		t.Fatalf("CloseDemo failed: %v", err)
	}

	// 3. In-flight Stop conflicts with Stop, Restart, Delete, Inspect, RunWorkload and RequestDemo.
	stopDone := make(chan error, 1)
	go func() {
		_, stopErr := broker.Stop(ctx, res.ID)
		stopDone <- stopErr
	}()
	<-stopEntered

	if _, err = broker.Stop(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate Stop, got %v", err)
	}
	if _, err = broker.Restart(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on Restart during Stop, got %v", err)
	}
	if err = broker.Delete(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on Delete during Stop, got %v", err)
	}
	if _, err = broker.Inspect(ctx, res.ID); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on Inspect during Stop, got %v", err)
	}
	if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}}); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on RunWorkload during Stop, got %v", err)
	}
	if _, err = broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on RequestDemo during Stop, got %v", err)
	}
	// Metadata Get remains readable during transitions.
	if got, err := broker.Get(ctx, res.ID); err != nil || got.State != environments.StateStopping {
		t.Fatalf("expected readable StateStopping metadata, got %+v err=%v", got, err)
	}

	close(stopRelease)
	if err = <-stopDone; err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestConcurrentIndependentResourcesAndClose(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}
	provider := fakeprovider.New(fakeprovider.Config{Name: "alpha"})

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{"alpha": provider},
	})
	if err != nil {
		t.Fatal(err)
	}

	const count = 8
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := range count {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			seg := environments.SegmentOnDemand
			if idx%2 == 0 {
				seg = environments.SegmentStable
			}
			res, err := broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: seg})
			if err != nil {
				errs <- err
				return
			}
			if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"echo", "hi"}}); err != nil {
				errs <- err
				return
			}
			demo, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080})
			if err != nil {
				errs <- err
				return
			}
			if err = broker.CloseDemo(ctx, res.ID, demo.ID); err != nil {
				errs <- err
				return
			}
			if _, err = broker.Stop(ctx, res.ID); err != nil {
				errs <- err
				return
			}
			if _, err = broker.Restart(ctx, res.ID); err != nil {
				errs <- err
				return
			}
			if err = broker.Delete(ctx, res.ID); err != nil {
				errs <- err
			}
		}(i)
	}

	wg.Wait()
	close(errs)
	for err = range errs {
		t.Fatal(err)
	}
	if provider.InstanceCount() != 0 {
		t.Fatalf("expected 0 instances after concurrent lifecycles, got %d", provider.InstanceCount())
	}

	if err = broker.Close(); err != nil {
		t.Fatal(err)
	}
	if err = broker.Close(); err != nil {
		t.Fatalf("second Close should be idempotent, got %v", err)
	}
	if _, err = broker.List(ctx); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict after Close, got %v", err)
	}
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "alpha", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrConflict) {
		t.Fatalf("expected ErrConflict on Create after Close, got %v", err)
	}
}
