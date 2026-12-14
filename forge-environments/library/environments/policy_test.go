package environments_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

type minimalProvider struct {
	caps environments.Capabilities
}

func (m minimalProvider) Capabilities() environments.Capabilities { return m.caps }

func (m minimalProvider) Create(_ context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
	return environments.Instance{Handle: "min-1", State: environments.StateRunning}, nil
}

func (m minimalProvider) Inspect(_ context.Context, _ string) (environments.ProviderInspection, error) {
	return environments.ProviderInspection{State: environments.StateRunning}, nil
}

func (m minimalProvider) Stop(_ context.Context, _ string) error { return nil }

func (m minimalProvider) Restart(_ context.Context, h string) (environments.Instance, error) {
	return environments.Instance{Handle: h, State: environments.StateRunning}, nil
}

func (m minimalProvider) Delete(_ context.Context, _ string) error { return nil }

func TestExpirationPoliciesAndDenialOnExpiredOrInactive(t *testing.T) {
	ctx := t.Context()
	clock := newClock(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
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

	// Stable resources cannot be given an expiration.
	future := clock.Now().Add(time.Hour)
	if _, err = broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentStable,
		ExpiresAt: &future,
	}); !errors.Is(err, environments.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for stable expiration, got %v", err)
	}

	// On-demand rejects zero, past, and equal-to-now expirations.
	zeroTime := time.Time{}
	past := clock.Now().Add(-time.Second)
	now := clock.Now()
	for name, exp := range map[string]*time.Time{
		"zero":  &zeroTime,
		"past":  &past,
		"equal": &now,
	} {
		t.Run("invalid_"+name, func(t *testing.T) {
			if _, err = broker.Create(ctx, environments.CreateInput{
				Vendor:    "alpha",
				Segment:   environments.SegmentOnDemand,
				ExpiresAt: exp,
			}); !errors.Is(err, environments.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s deadline, got %v", name, err)
			}
		})
	}

	// Stable resource never expires, even far in the future.
	stable, err := broker.Create(ctx, environments.CreateInput{
		Vendor:  "alpha",
		Segment: environments.SegmentStable,
	})
	if err != nil {
		t.Fatal(err)
	}

	// On-demand resource with no deadline never expires.
	openEnded, err := broker.Create(ctx, environments.CreateInput{
		Vendor:  "alpha",
		Segment: environments.SegmentOnDemand,
	})
	if err != nil {
		t.Fatal(err)
	}

	// On-demand resource with future deadline works before deadline and blocks new work once expired.
	deadline := clock.Now().Add(30 * time.Minute)
	expiring, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "alpha",
		Segment:   environments.SegmentOnDemand,
		ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RunWorkload(ctx, expiring.ID, environments.WorkloadInput{Command: []string{"echo", "ok"}}); err != nil {
		t.Fatalf("workload before expiry failed: %v", err)
	}

	// Advance clock to the exact deadline -> expired.
	clock.Advance(30 * time.Minute)
	callsBefore := len(provider.Calls())

	if _, err = broker.RunWorkload(ctx, expiring.ID, environments.WorkloadInput{Command: []string{"echo", "late"}}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expected ErrExpired for workload on expired resource, got %v", err)
	}
	if _, err = broker.RequestDemo(ctx, expiring.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expected ErrExpired for demo on expired resource, got %v", err)
	}
	if _, err = broker.Restart(ctx, expiring.ID); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expected ErrExpired for restart on expired resource, got %v", err)
	}
	if len(provider.Calls()) != callsBefore {
		t.Fatalf("provider should not be called for denied expired actions")
	}

	// Inspect, Stop and Delete remain permitted on expired resources for cleanup.
	insp, err := broker.Inspect(ctx, expiring.ID)
	if err != nil || !insp.Expired {
		t.Fatalf("expected expired inspection, got %+v err=%v", insp, err)
	}
	if _, err = broker.Stop(ctx, expiring.ID); err != nil {
		t.Fatalf("stop on expired running resource should succeed: %v", err)
	}
	if err = broker.Delete(ctx, expiring.ID); err != nil {
		t.Fatalf("delete on expired resource should succeed: %v", err)
	}

	// Advance clock by a full year: stable and open-ended on-demand remain usable.
	clock.Advance(365 * 24 * time.Hour)
	for _, res := range []environments.Resource{stable, openEnded} {
		if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"uname"}}); err != nil {
			t.Fatalf("resource %s (%s) unexpectedly expired: %v", res.ID, res.Segment, err)
		}
	}

	// Stopped (inactive) resource rejects workloads, demos and duplicate stop.
	if _, err = broker.Stop(ctx, stable.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore = len(provider.Calls())
	if _, err = broker.RunWorkload(ctx, stable.ID, environments.WorkloadInput{Command: []string{"echo"}}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("expected ErrInactive on stopped resource workload, got %v", err)
	}
	if _, err = broker.RequestDemo(ctx, stable.ID, environments.DemoInput{Port: 3000}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("expected ErrInactive on stopped resource demo, got %v", err)
	}
	if _, err = broker.Stop(ctx, stable.ID); !errors.Is(err, environments.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on double stop, got %v", err)
	}
	if len(provider.Calls()) != callsBefore {
		t.Fatalf("provider should not be called on rejected inactive/invalid actions")
	}
}

func TestUnknownVendorsUnsupportedCapabilitiesAndInvalidTransitions(t *testing.T) {
	ctx := t.Context()
	store := &environments.MemoryStore{}

	onDemandOnly := fakeprovider.New(fakeprovider.Config{
		Name: "ondemand",
		Capabilities: &environments.Capabilities{
			OnDemand: true,
			Inspect:  false,
			Stop:     false,
			Restart:  false,
			Delete:   false,
			Workload: false,
			Demo:     false,
		},
	})
	// Declares Workload/Demo true but does not implement WorkloadRunner/DemoProvider.
	minimal := minimalProvider{
		caps: fakeprovider.AllCapabilities(),
	}

	broker, err := environments.New(ctx, environments.Config{
		Store: store,
		Providers: map[string]environments.Provider{
			"ondemand": onDemandOnly,
			"minimal":  minimal,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	// Unknown vendor and invalid segment.
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "missing", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrUnknownVendor) {
		t.Fatalf("expected ErrUnknownVendor, got %v", err)
	}
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty vendor, got %v", err)
	}
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "ondemand", Segment: "spot"}); !errors.Is(err, environments.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown segment, got %v", err)
	}

	// Segment capability check.
	if _, err = broker.Create(ctx, environments.CreateInput{Vendor: "ondemand", Segment: environments.SegmentStable}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for stable on on-demand-only provider, got %v", err)
	}

	res, err := broker.Create(ctx, environments.CreateInput{Vendor: "ondemand", Segment: environments.SegmentOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	callsBefore := len(onDemandOnly.Calls())

	if _, err = broker.Inspect(ctx, res.ID); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on Inspect, got %v", err)
	}
	if _, err = broker.Stop(ctx, res.ID); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on Stop, got %v", err)
	}
	if _, err = broker.Restart(ctx, res.ID); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on Restart, got %v", err)
	}
	if _, err = broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"ls"}}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on RunWorkload, got %v", err)
	}
	if _, err = broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on RequestDemo, got %v", err)
	}
	if err = broker.Delete(ctx, res.ID); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on Delete, got %v", err)
	}
	if len(onDemandOnly.Calls()) != callsBefore {
		t.Fatalf("provider should not have been called for unsupported capabilities")
	}

	// Resource state must remain running after capability rejections.
	got, err := broker.Get(ctx, res.ID)
	if err != nil || got.State != environments.StateRunning {
		t.Fatalf("capability rejections mutated state: %+v err=%v", got, err)
	}

	// Minimal provider without optional interfaces rejects Workload and Demo with ErrUnsupported.
	minRes, err := broker.Create(ctx, environments.CreateInput{Vendor: "minimal", Segment: environments.SegmentStable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.RunWorkload(ctx, minRes.ID, environments.WorkloadInput{Command: []string{"ls"}}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for provider missing WorkloadRunner, got %v", err)
	}
	if _, err = broker.RequestDemo(ctx, minRes.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for provider missing DemoProvider, got %v", err)
	}

	// Unregistered vendor after restart returns ErrUnknownVendor instead of panicking.
	_ = broker.Close()
	brokerNoVendors, err := environments.New(ctx, environments.Config{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer brokerNoVendors.Close()

	if _, err = brokerNoVendors.Inspect(ctx, minRes.ID); !errors.Is(err, environments.ErrUnknownVendor) {
		t.Fatalf("expected ErrUnknownVendor on missing vendor, got %v", err)
	}
	if err = brokerNoVendors.Delete(ctx, minRes.ID); !errors.Is(err, environments.ErrUnknownVendor) {
		t.Fatalf("expected ErrUnknownVendor on delete with missing vendor, got %v", err)
	}
}
