package daytona

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

func TestNewRejectsUnsafeConfig(t *testing.T) {
	cases := map[string]Config{
		"missing key":    {},
		"key newline":    {APIKey: "abc\ndef"},
		"org newline":    {APIKey: testKey, OrganizationID: "o\r\nX-Evil: 1"},
		"remote http":    {APIKey: testKey, APIURL: "http://api.example.com"},
		"url userinfo":   {APIKey: testKey, APIURL: "https://user:pw@api.example.com"},
		"url query":      {APIKey: testKey, APIURL: "https://api.example.com?k=v"},
		"relative url":   {APIKey: testKey, APIURL: "/api"},
		"negative poll":  {APIKey: testKey, PollInterval: -time.Second},
		"negative stop":  {APIKey: testKey, AutoStopMinutes: ptr(-1)},
		"negative demo":  {APIKey: testKey, DemoTTL: -time.Second},
		"short demo ttl": {APIKey: testKey, DemoTTL: 500 * time.Millisecond},
		"long demo ttl":  {APIKey: testKey, DemoTTL: MaxDemoTTL + time.Second},
		"multi-line tgt": {APIKey: testKey, Target: "us\n"},
	}

	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			p, err := New(cfg)
			if p != nil || !errors.Is(err, ErrConfig) || !errors.Is(err, environments.ErrInvalid) {
				t.Fatalf("New = %v, %v", p, err)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Fatalf("error leaks key: %v", err)
			}
		})
	}
}

func TestNewAcceptsDefaults(t *testing.T) {
	c, err := NewClient(Config{APIKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.apiURL.String() != DefaultAPIURL || c.cfg.pollInterval != defaultPollInterval {
		t.Fatalf("settings %+v", c.cfg)
	}
	if c.cfg.readyTimeout != defaultReadyTimeout || c.cfg.autoStop != nil || c.cfg.demoTTL != DefaultDemoTTL {
		t.Fatalf("settings %+v", c.cfg)
	}
}

func TestSecretNeverFormats(t *testing.T) {
	cfg := Config{APIKey: testKey}
	data, err := json.Marshal(map[string]any{"key": cfg.APIKey})
	if err != nil {
		t.Fatal(err)
	}

	text := fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, cfg.APIKey) + string(data)
	if strings.Contains(text, testKey) {
		t.Fatalf("secret formatted: %s", text)
	}
}

func TestCapabilitiesOnDemandOnly(t *testing.T) {
	want := environments.Capabilities{OnDemand: true, Inspect: true, Stop: true, Restart: true, Delete: true, Workload: true, Demo: true}
	if got := newFakeDaytona(t).provider().Capabilities(); got != want {
		t.Fatalf("capabilities %+v", got)
	}
}

func TestCreateRejectsInvalidRequests(t *testing.T) {
	p := newFakeDaytona(t).provider()
	ctx := context.Background()

	cases := map[string]struct {
		req  environments.ProvisionRequest
		want error
	}{
		"stable":      {environments.ProvisionRequest{ResourceID: "r", Segment: environments.SegmentStable}, environments.ErrUnsupported},
		"no id":       {environments.ProvisionRequest{Segment: environments.SegmentOnDemand}, environments.ErrInvalid},
		"profile":     {onDemandRequest(environments.Spec{Profile: "gpu"}), environments.ErrUnsupported},
		"forge label": {onDemandRequest(environments.Spec{Labels: map[string]string{"Forge-Tools/x": "1"}}), environments.ErrInvalid},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inst, err := p.Create(ctx, tc.req)
			if !errors.Is(err, tc.want) || inst.Handle != "" {
				t.Fatalf("Create = %+v, %v", inst, err)
			}
		})
	}
}

func onDemandRequest(spec environments.Spec) environments.ProvisionRequest {
	return environments.ProvisionRequest{ResourceID: "res", Segment: environments.SegmentOnDemand, Spec: spec}
}

func TestCreateSpecOverridesDefaults(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()

	spec := environments.Spec{Image: "custom-snap", Region: "eu"}
	if _, err := p.Create(context.Background(), onDemandRequest(spec)); err != nil {
		t.Fatal(err)
	}

	body := fake.createBodies()[0]
	if body.Snapshot != "custom-snap" || body.Target != "eu" || body.AutoStopInterval != nil {
		t.Fatalf("body %+v", body)
	}
}

func TestInspectDetailsExcludeEnv(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	insp, err := p.Inspect(ctx, inst.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if insp.State != environments.StateRunning || insp.ObservedAt.IsZero() {
		t.Fatalf("inspect %+v", insp)
	}
	if insp.Details["class"] != "container" || insp.Details["target"] != "us" {
		t.Fatalf("details %v", insp.Details)
	}
	if strings.Contains(fmt.Sprint(insp), envCanary) {
		t.Fatalf("env leaked: %v", insp)
	}
}

func TestStopSkipsStoppedSandbox(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	// Daytona auto-stop stopped it behind the broker's back.
	fake.set(inst.Handle, func(sb *fakeSandbox) { sb.State = StateArchived })
	if err = p.Stop(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Restart(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}

	assertMutations(t, fake.callLog(), []string{"POST /api/sandbox", "POST /api/sandbox/{h}/start"})
}

func TestStopFailsForErroredSandbox(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	fake.set(inst.Handle, func(sb *fakeSandbox) { sb.State, sb.ErrorReason = StateError, "runner lost" })
	if err = p.Stop(ctx, inst.Handle); !errors.Is(err, environments.ErrProvider) || !strings.Contains(err.Error(), "runner lost") {
		t.Fatalf("stop: %v", err)
	}
}

func TestDeleteRetriesAfterConflict(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	fake.fail("DELETE /api/sandbox/{h}", 409)
	if err = p.Delete(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}
	if fake.state(inst.Handle) != StateDestroyed {
		t.Fatal("not destroyed")
	}
	if err = p.Delete(ctx, inst.Handle); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteWaitTimesOut(t *testing.T) {
	fake := newFakeDaytona(t)
	cfg := fake.config()
	cfg.ReadyTimeout = 20 * time.Millisecond
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	fake.setDelay(1 << 30)
	if err = p.Delete(ctx, inst.Handle); !errors.Is(err, ErrNotReady) {
		t.Fatalf("delete: %v", err)
	}
}

func TestBrokerStateMapping(t *testing.T) {
	cases := map[string]environments.State{
		StateStarted:     environments.StateRunning,
		StatePaused:      environments.StateStopped,
		StateUnknown:     environments.StateCreating,
		StateRestoring:   environments.StateRestarting,
		StateArchiving:   environments.StateStopping,
		StateDestroying:  environments.StateDeleting,
		StateBuildFailed: environments.StateFailed,
		"resizing":       "",
	}

	for in, want := range cases {
		if got := brokerState(in); got != want {
			t.Errorf("brokerState(%q) = %q, want %q", in, got, want)
		}
	}
}

func ptr(v int) *int {
	return &v
}
