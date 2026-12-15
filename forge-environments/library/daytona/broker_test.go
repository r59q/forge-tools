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

type brokerEnv struct {
	broker *environments.Broker
	store  *environments.MemoryStore
	fake   *fakeDaytona
}

func newBrokerEnv(t *testing.T, change func(*Config)) brokerEnv {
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
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	return brokerEnv{broker: b, store: store, fake: fake}
}

func onDemand() environments.CreateInput {
	return environments.CreateInput{
		Vendor:  Vendor,
		Segment: environments.SegmentOnDemand,
		Spec:    environments.Spec{Name: "agent", Labels: map[string]string{"team": "a"}},
	}
}

// record returns the only broker record.
func (e brokerEnv) record(t *testing.T) environments.Record {
	t.Helper()

	snap, err := e.store.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Resources) != 1 {
		t.Fatalf("records = %d, want 1", len(snap.Resources))
	}
	for _, r := range snap.Resources {
		return r
	}

	return environments.Record{}
}

// assertNoSecrets fails if the API key or vendor env leaks into the store
// or into any of values.
func (e brokerEnv) assertNoSecrets(t *testing.T, values ...any) {
	t.Helper()

	snap, err := e.store.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	values = append(values, snap)
	for _, v := range values {
		text := fmt.Sprintf("%+v", v)
		if data, err := json.Marshal(v); err == nil {
			text += string(data)
		}
		if strings.Contains(text, testKey) || strings.Contains(text, envCanary) {
			t.Fatalf("secret leaked: %s", text)
		}
	}
}

func TestBrokerFullLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)
	e.fake.setDelay(2)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	rec := e.record(t)
	if res.State != environments.StateRunning || rec.ProviderHandle != "sb-1" {
		t.Fatalf("created %+v handle %q", res, rec.ProviderHandle)
	}

	insp, err := e.broker.Inspect(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if insp.ProviderState != environments.StateRunning || insp.Details["sandbox_id"] != "sb-1" {
		t.Fatalf("inspect %+v", insp)
	}

	stopped, err := e.broker.Stop(ctx, res.ID)
	if err != nil || stopped.State != environments.StateStopped || e.fake.state("sb-1") != StateStopped {
		t.Fatalf("stop %+v %v vendor %s", stopped, err, e.fake.state("sb-1"))
	}

	restarted, err := e.broker.Restart(ctx, res.ID)
	if err != nil || restarted.State != environments.StateRunning || e.fake.state("sb-1") != StateStarted {
		t.Fatalf("restart %+v %v vendor %s", restarted, err, e.fake.state("sb-1"))
	}

	if err = e.broker.Delete(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.fake.state("sb-1"); got != StateDestroyed {
		t.Fatalf("vendor state %q after delete", got)
	}
	if _, err = e.broker.Get(ctx, res.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("record after delete: %v", err)
	}

	e.assertNoSecrets(t, res, insp, stopped, restarted)
	assertMutations(t, e.fake.callLog(), []string{
		"POST /api/sandbox",
		"POST /api/sandbox/{h}/stop",
		"POST /api/sandbox/{h}/start",
		"DELETE /api/sandbox/{h}",
	})
}

// assertMutations compares non-GET vendor calls; GETs are readiness polls.
func assertMutations(t *testing.T, calls, want []string) {
	t.Helper()

	var got []string
	for _, c := range calls {
		if !strings.HasPrefix(c, "GET ") {
			got = append(got, c)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("mutations = %v, want %v", got, want)
	}
}

func TestBrokerCreateSendsSafeRequest(t *testing.T) {
	e := newBrokerEnv(t, func(c *Config) { c.AutoStopMinutes = new(int) })

	res, err := e.broker.Create(context.Background(), onDemand())
	if err != nil {
		t.Fatal(err)
	}

	body := e.fake.createBodies()[0]
	wantLabels := map[string]string{"team": "a", LabelResourceID: res.ID, LabelName: "agent"}
	if body.Name != "forge-"+res.ID || body.Snapshot != "default-snapshot" || body.Target != "us" {
		t.Fatalf("body %+v", body)
	}
	if fmt.Sprint(body.Labels) != fmt.Sprint(wantLabels) || body.Public || body.AutoDeleteInterval != -1 {
		t.Fatalf("body %+v", body)
	}
	if body.AutoStopInterval == nil || *body.AutoStopInterval != 0 {
		t.Fatalf("auto-stop %v", body.AutoStopInterval)
	}

	raw := e.fake.rawCreates()[0]
	if strings.Contains(raw, `"env"`) || strings.Contains(raw, testKey) {
		t.Fatalf("create body carries secrets or env: %s", raw)
	}

	h := e.fake.requestHeaders()[0]
	if h.Get("Authorization") != "Bearer "+testKey || h.Get("X-Daytona-Organization-ID") != testOrg {
		t.Fatalf("headers %v", h)
	}
}

func TestBrokerRejectsUnsupportedRequests(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	stable := onDemand()
	stable.Segment = environments.SegmentStable
	if _, err := e.broker.Create(ctx, stable); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("stable: %v", err)
	}

	profile := onDemand()
	profile.Spec.Profile = "large"
	if _, err := e.broker.Create(ctx, profile); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("profile: %v", err)
	}

	reserved := onDemand()
	reserved.Spec.Labels = map[string]string{"daytona.io/public": "true"}
	if _, err := e.broker.Create(ctx, reserved); !errors.Is(err, environments.ErrInvalid) {
		t.Fatalf("reserved label: %v", err)
	}

	if len(e.fake.createBodies()) != 0 {
		t.Fatal("unsupported request reached the vendor")
	}
}

func TestBrokerUnsupportedActions(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	_, err = e.broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{Command: []string{"true"}})
	if !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("workload: %v", err)
	}
	if _, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 3000}); !errors.Is(err, environments.ErrUnsupported) {
		t.Fatalf("demo: %v", err)
	}
}

func TestBrokerProviderErrorKeepsHandle(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	e.fake.fail("POST /api/sandbox/{h}/stop", 500)
	_, err = e.broker.Stop(ctx, res.ID)

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 500 {
		t.Fatalf("stop: %v", err)
	}

	rec := e.record(t)
	if rec.Resource.State != environments.StateFailed || rec.ProviderHandle != "sb-1" {
		t.Fatalf("record %+v", rec)
	}
	e.assertNoSecrets(t, err)

	if err = e.broker.Delete(ctx, res.ID); err != nil || e.fake.state("sb-1") != StateDestroyed {
		t.Fatalf("delete after failure: %v vendor %s", err, e.fake.state("sb-1"))
	}
}

func TestBrokerAlreadyRemovedSandbox(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.State = StateDestroyed })

	if _, err = e.broker.Inspect(ctx, res.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("inspect: %v", err)
	}
	if _, err = e.broker.Restart(ctx, res.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("restart: %v", err)
	}
	if err = e.broker.Delete(ctx, res.ID); err != nil {
		t.Fatalf("delete removed: %v", err)
	}
	if _, err = e.broker.Get(ctx, res.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("record kept: %v", err)
	}
}

func TestBrokerReadyTimeoutIsReleasable(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, func(c *Config) { c.ReadyTimeout = 30 * time.Millisecond })
	e.fake.setDelay(1 << 30)

	_, err := e.broker.Create(ctx, onDemand())
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("create: %v", err)
	}

	rec := e.record(t)
	if rec.Resource.State != environments.StateFailed || rec.ProviderHandle != "sb-1" {
		t.Fatalf("record %+v", rec)
	}

	e.fake.setDelay(0)
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.pending, sb.State = 0, StateStarted })
	if err = e.broker.Delete(ctx, rec.Resource.ID); err != nil || e.fake.state("sb-1") != StateDestroyed {
		t.Fatalf("release: %v vendor %s", err, e.fake.state("sb-1"))
	}
}

func TestBrokerVendorErrorDuringCreate(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)
	e.fake.update(func(f *fakeDaytona) {
		f.createFails = StateBuildFailed
		f.createReason = "pull failed with token " + testKey
	})

	_, err := e.broker.Create(ctx, onDemand())
	if !errors.Is(err, environments.ErrProvider) || !strings.Contains(err.Error(), "pull failed") {
		t.Fatalf("create: %v", err)
	}

	rec := e.record(t)
	if rec.ProviderHandle != "sb-1" || strings.Contains(rec.Resource.LastError, testKey) {
		t.Fatalf("record %+v", rec)
	}
	e.assertNoSecrets(t, err)

	if err = e.broker.Delete(ctx, rec.Resource.ID); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestBrokerCreateRejectedNeedsNoCleanup(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)
	e.fake.fail("POST /api/sandbox", 400)

	if _, err := e.broker.Create(ctx, onDemand()); err == nil {
		t.Fatal("create succeeded")
	}

	rec := e.record(t)
	if rec.ProviderHandle != "" {
		t.Fatalf("handle %q for rejected create", rec.ProviderHandle)
	}
	if err := e.broker.Delete(ctx, rec.Resource.ID); err != nil {
		t.Fatal(err)
	}
	assertMutations(t, e.fake.callLog(), []string{"POST /api/sandbox"})
}

func TestBrokerAmbiguousCreateUsesName(t *testing.T) {
	ctx := context.Background()
	e := newBrokerEnv(t, nil)
	e.fake.fail("POST /api/sandbox", 502)

	if _, err := e.broker.Create(ctx, onDemand()); err == nil {
		t.Fatal("create succeeded")
	}

	rec := e.record(t)
	if rec.ProviderHandle != "forge-"+rec.Resource.ID {
		t.Fatalf("handle %q", rec.ProviderHandle)
	}
	if err := e.broker.Delete(ctx, rec.Resource.ID); err != nil {
		t.Fatalf("delete never-created sandbox: %v", err)
	}
}

func TestBrokerLostCreateResponseIsRecoverable(t *testing.T) {
	e := newBrokerEnv(t, nil)
	e.fake.update(func(f *fakeDaytona) { f.holdCreate = true })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := e.broker.Create(ctx, onDemand())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("create: %v", err)
	}

	rec := e.record(t)
	if rec.ProviderHandle != "forge-"+rec.Resource.ID || e.fake.state("sb-1") != StateStarted {
		t.Fatalf("record %+v vendor %s", rec, e.fake.state("sb-1"))
	}

	if err = e.broker.Delete(context.Background(), rec.Resource.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.fake.state("sb-1"); got != StateDestroyed {
		t.Fatalf("orphan not released, vendor state %q", got)
	}
}

func TestBrokerCancelDuringReadiness(t *testing.T) {
	e := newBrokerEnv(t, nil)
	e.fake.setDelay(1 << 30)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)

	_, err := e.broker.Create(ctx, onDemand())
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotReady) {
		t.Fatalf("create: %v", err)
	}
	if rec := e.record(t); rec.ProviderHandle != "sb-1" {
		t.Fatalf("handle %q", rec.ProviderHandle)
	}
}
