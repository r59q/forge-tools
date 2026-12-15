package daytona

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{now: start.UTC()}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newDemoBrokerEnv(t *testing.T, clock *testClock, change func(*Config)) (brokerEnv, *Provider) {
	t.Helper()

	fake := newFakeDaytona(t)
	if clock != nil {
		fake.setClock(clock.Now)
	}

	cfg := fake.config()
	if clock != nil {
		cfg.Now = clock.Now
	}
	if change != nil {
		change(&cfg)
	}

	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	var brokerNow func() time.Time
	if clock != nil {
		brokerNow = clock.Now
	}

	store := &environments.MemoryStore{}
	b, err := environments.New(context.Background(), environments.Config{
		Store:     store,
		Providers: map[string]environments.Provider{Vendor: p},
		Now:       brokerNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	return brokerEnv{broker: b, store: store, fake: fake}, p
}

// openBrowserURL fetches rawURL with a plain unauthenticated HTTP client,
// matching a reviewer opening a temporary demo link in a browser.
func openBrowserURL(t *testing.T, rawURL string) (int, string) {
	t.Helper()

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("build browser request: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("browser GET failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read browser response: %v", err)
	}

	return resp.StatusCode, string(body)
}

func TestDemoExposesBrowserEndpointWithResourceScopedMetadata(t *testing.T) {
	ctx := context.Background()
	clock := newTestClock(time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC))
	e, _ := newDemoBrokerEnv(t, clock, nil)

	res1, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	res2, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// Sandboxes remain private; demo access is strictly opt-in and port-scoped.
	for _, body := range e.fake.createBodies() {
		if body.Public {
			t.Fatalf("sandbox created public: %+v", body)
		}
	}

	e.fake.listenService("sb-1", 3000, "<h1>rental-1</h1>")
	e.fake.listenService("sb-2", 8080, "<h1>rental-2-qa</h1>")

	demo, err := e.broker.RequestDemo(ctx, res2.ID, environments.DemoInput{
		Port: 8080,
		Name: "qa-web",
	})
	if err != nil {
		t.Fatal(err)
	}
	if demo.ResourceID != res2.ID || demo.Port != 8080 || demo.Protocol != "http" || demo.Name != "qa-web" {
		t.Fatalf("unexpected demo metadata: %s", demo.String())
	}
	if demo.Access != environments.DemoAccessBearerLink {
		t.Fatalf("access = %q, want %q", demo.Access, environments.DemoAccessBearerLink)
	}
	wantExp := clock.Now().Add(DefaultDemoTTL)
	if demo.ExpiresAt == nil || !demo.ExpiresAt.Equal(wantExp) {
		t.Fatalf("expires_at = %v, want %v", demo.ExpiresAt, wantExp)
	}
	if demo.Details["vendor"] != Vendor || demo.Details["sandbox_id"] != "sb-2" ||
		demo.Details["scope"] != "port" || demo.Details["ttl_seconds"] != "3600" ||
		demo.Details["restart_behavior"] != "revoked" || demo.Details["browser_warning"] != "interstitial" {
		t.Fatalf("unexpected resource-specific demo details: %v", demo.Details)
	}

	// Plain unauthenticated browser GET reaches sb-2:8080 without credentials.
	status, body := openBrowserURL(t, demo.URL)
	if status != http.StatusOK || body != "<h1>rental-2-qa</h1>" {
		t.Fatalf("browser GET = %d %q", status, body)
	}

	// Demo belongs only to res2, never res1.
	demos1, err := e.broker.ListDemos(ctx, res1.ID)
	if err != nil || len(demos1) != 0 {
		t.Fatalf("res1 unexpectedly has demos: %v err=%v", demos1, err)
	}
	demos2, err := e.broker.ListDemos(ctx, res2.ID)
	if err != nil || len(demos2) != 1 || demos2[0].ID != demo.ID {
		t.Fatalf("res2 demos = %v err=%v", demos2, err)
	}
	insp, err := e.broker.Inspect(ctx, res2.ID)
	if err != nil || len(insp.Demos) != 1 || insp.Demos[0].ID != demo.ID {
		t.Fatalf("res2 inspect demos = %v err=%v", insp.Demos, err)
	}

	// Explicit CloseDemo revokes the signed token and immediately ends browser access.
	if err = e.broker.CloseDemo(ctx, res2.ID, demo.ID); err != nil {
		t.Fatal(err)
	}
	status, _ = openBrowserURL(t, demo.URL)
	if status != http.StatusGone {
		t.Fatalf("browser GET after CloseDemo = %d, want 410", status)
	}
	if e.fake.activePreviewCount("sb-2") != 0 {
		t.Fatalf("expected 0 active previews after CloseDemo")
	}
}

func TestDemoLifetimeDefaultInheritedExplicitAndCapped(t *testing.T) {
	ctx := context.Background()
	clock := newTestClock(time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC))
	e, _ := newDemoBrokerEnv(t, clock, func(c *Config) {
		c.DemoTTL = 20 * time.Minute
	})

	// 1. Open-ended on-demand rental without demo expiration gets Config.DemoTTL (never permanent).
	openEnded, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	dOpen, err := e.broker.RequestDemo(ctx, openEnded.ID, environments.DemoInput{Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	if dOpen.ExpiresAt == nil || !dOpen.ExpiresAt.Equal(clock.Now().Add(20*time.Minute)) {
		t.Fatalf("open-ended demo expires_at = %v, want +20m", dOpen.ExpiresAt)
	}

	// 2. Expiring rental (30m) without demo expiration inherits 30m, explicit shorter deadline uses 10m.
	exp30 := clock.Now().Add(30 * time.Minute)
	in30 := onDemand()
	in30.ExpiresAt = &exp30
	r30, err := e.broker.Create(ctx, in30)
	if err != nil {
		t.Fatal(err)
	}
	dInherit, err := e.broker.RequestDemo(ctx, r30.ID, environments.DemoInput{Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	if dInherit.ExpiresAt == nil || !dInherit.ExpiresAt.Equal(exp30) {
		t.Fatalf("inherited expires_at = %v, want %v", dInherit.ExpiresAt, exp30)
	}

	exp10 := clock.Now().Add(10 * time.Minute)
	dShort, err := e.broker.RequestDemo(ctx, r30.ID, environments.DemoInput{Port: 3001, Protocol: "https", ExpiresAt: &exp10})
	if err != nil {
		t.Fatal(err)
	}
	if dShort.ExpiresAt == nil || !dShort.ExpiresAt.Equal(exp10) {
		t.Fatalf("explicit expires_at = %v, want %v", dShort.ExpiresAt, exp10)
	}

	// 3. Long-lived rental (48h) caps Daytona signed preview URL at MaxDemoTTL (24h).
	exp48 := clock.Now().Add(48 * time.Hour)
	in48 := onDemand()
	in48.ExpiresAt = &exp48
	r48, err := e.broker.Create(ctx, in48)
	if err != nil {
		t.Fatal(err)
	}
	dCapped, err := e.broker.RequestDemo(ctx, r48.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	wantCapped := clock.Now().Add(MaxDemoTTL)
	if dCapped.ExpiresAt == nil || !dCapped.ExpiresAt.Equal(wantCapped) {
		t.Fatalf("capped expires_at = %v, want %v", dCapped.ExpiresAt, wantCapped)
	}

	// 4. Sub-second remaining lifetime clamps effective expiration to rental deadline while sending 1s to Daytona.
	expHalfSec := clock.Now().Add(500 * time.Millisecond)
	inHalf := onDemand()
	inHalf.ExpiresAt = &expHalfSec
	rHalf, err := e.broker.Create(ctx, inHalf)
	if err != nil {
		t.Fatal(err)
	}
	dHalf, err := e.broker.RequestDemo(ctx, rHalf.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	if dHalf.ExpiresAt == nil || !dHalf.ExpiresAt.Equal(expHalfSec) {
		t.Fatalf("sub-second expires_at = %v, want %v", dHalf.ExpiresAt, expHalfSec)
	}

	reqs := e.fake.previewRequestLog()
	wantSecs := []int{1200, 1800, 600, 86400, 1}
	if len(reqs) != len(wantSecs) {
		t.Fatalf("preview requests = %+v", reqs)
	}
	for i, want := range wantSecs {
		if reqs[i].expiresInSeconds != want {
			t.Fatalf("req[%d].expiresInSeconds = %d, want %d", i, reqs[i].expiresInSeconds, want)
		}
	}
}

func TestDemoRejectsInvalidPortsProtocolsAndUnavailableRentals(t *testing.T) {
	ctx := context.Background()
	clock := newTestClock(time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC))
	e, p := newDemoBrokerEnv(t, clock, nil)

	exp := clock.Now().Add(30 * time.Minute)
	in := onDemand()
	in.ExpiresAt = &exp
	res, err := e.broker.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Invalid ports, Daytona reserved ports, unsupported/invalid protocols and bad expirations fail before any vendor call.
	callsBefore := len(e.fake.callLog())
	past := clock.Now().Add(-time.Second)
	tooLate := exp.Add(time.Minute)
	invalidCases := map[string]struct {
		in   environments.DemoInput
		want error
	}{
		"port_negative":     {environments.DemoInput{Port: -1}, environments.ErrInvalid},
		"port_zero":         {environments.DemoInput{Port: 0}, environments.ErrInvalid},
		"port_too_high":     {environments.DemoInput{Port: 65536}, environments.ErrInvalid},
		"reserved_toolbox":  {environments.DemoInput{Port: 2280}, environments.ErrInvalid},
		"reserved_terminal": {environments.DemoInput{Port: 22222}, environments.ErrInvalid},
		"reserved_record":   {environments.DemoInput{Port: 33333}, environments.ErrInvalid},
		"tcp_unsupported":   {environments.DemoInput{Port: 5432, Protocol: "tcp"}, environments.ErrUnsupported},
		"bad_protocol":      {environments.DemoInput{Port: 8080, Protocol: "ftp"}, environments.ErrInvalid},
		"past_expiration":   {environments.DemoInput{Port: 8080, ExpiresAt: &past}, environments.ErrInvalid},
		"exceeds_rental":    {environments.DemoInput{Port: 8080, ExpiresAt: &tooLate}, environments.ErrInvalid},
		"newline_name":      {environments.DemoInput{Port: 8080, Name: "bad\nname"}, environments.ErrInvalid},
	}
	for name, tc := range invalidCases {
		t.Run(name, func(t *testing.T) {
			if _, reqErr := e.broker.RequestDemo(ctx, res.ID, tc.in); !errors.Is(reqErr, tc.want) {
				t.Fatalf("%s: got %v, want %v", name, reqErr, tc.want)
			}
		})
	}
	if _, err = e.broker.RequestDemo(ctx, "not-a-valid-id", environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrInvalid) {
		t.Fatalf("bad resource id: %v", err)
	}
	if _, err = e.broker.RequestDemo(ctx, "0123456789abcdef0123456789abcdef", environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("unknown resource id: %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("rejected demo requests reached vendor: %v", e.fake.callLog()[callsBefore:])
	}

	// Direct OpenDemo also rejects already-expired deadline before calling vendor.
	if _, err = p.OpenDemo(ctx, "sb-1", environments.DemoRequest{Port: 8080, ExpiresAt: &past}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("direct expired OpenDemo: %v", err)
	}

	// 2. Stopped rental fails with ErrInactive and zero vendor calls.
	stoppedRes, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.broker.Stop(ctx, stoppedRes.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore = len(e.fake.callLog())
	if _, err = e.broker.RequestDemo(ctx, stoppedRes.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("stopped rental err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("stopped rental reached vendor")
	}

	// 3. Deleted rental fails with ErrNotFound and zero vendor calls.
	delRes, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	if err = e.broker.Delete(ctx, delRes.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore = len(e.fake.callLog())
	if _, err = e.broker.RequestDemo(ctx, delRes.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("deleted rental err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("deleted rental reached vendor")
	}

	// 4. Out-of-band stopped, archived, or destroyed sandbox on Daytona fails before issuing any preview URL.
	previewsBefore := len(e.fake.previewRequestLog())
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.State = StateStopped })
	if _, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("vendor stopped err = %v", err)
	}
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.State = StateArchived })
	if _, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("vendor archived err = %v", err)
	}
	e.fake.set("sb-1", func(sb *fakeSandbox) { sb.State = StateDestroyed })
	if _, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("vendor destroyed err = %v", err)
	}
	if len(e.fake.previewRequestLog()) != previewsBefore {
		t.Fatalf("unavailable vendor sandbox requested signed preview URL")
	}

	// 5. Expired rental fails with ErrExpired and zero vendor calls.
	clock.Advance(30 * time.Minute)
	callsBefore = len(e.fake.callLog())
	if _, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expired rental err = %v", err)
	}
	if len(e.fake.callLog()) != callsBefore {
		t.Fatalf("expired rental reached vendor")
	}
}

func TestDemoProviderFailuresAndPartialCleanup(t *testing.T) {
	ctx := context.Background()
	e, _ := newDemoBrokerEnv(t, nil, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Vendor 503 returns *APIError wrapping ErrProvider without breaking the running resource.
	e.fake.fail("GET /api/sandbox/{h}/ports/{port}/signed-preview-url", http.StatusServiceUnavailable)
	_, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("vendor 503 err = %v", err)
	}

	// 2. Malformed JSON, missing token, or missing URL fail with ErrProvider.
	for name, raw := range map[string]string{
		"malformed_json": `{not json`,
		"missing_token":  `{"sandboxId":"sb-1","port":8080,"url":"https://8080-x.proxy.daytona.example"}`,
		"missing_url":    `{"sandboxId":"sb-1","port":8080,"token":"orphan-no-url"}`,
		"insecure_http":  `{"sandboxId":"sb-1","port":8080,"token":"orphan-insecure","url":"http://remote.example/demo"}`,
	} {
		t.Run(name, func(t *testing.T) {
			e.fake.update(func(f *fakeDaytona) { f.rawPreviewResponse = raw })
			if _, reqErr := e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080}); !errors.Is(reqErr, environments.ErrProvider) {
				t.Fatalf("%s: got %v, want ErrProvider", name, reqErr)
			}
		})
	}

	// Failed demos must not appear in ListDemos, and resource remains running.
	if demos, listErr := e.broker.ListDemos(ctx, res.ID); listErr != nil || len(demos) != 0 {
		t.Fatalf("failed demos listed as active: %v err=%v", demos, listErr)
	}
	if got, getErr := e.broker.Get(ctx, res.ID); getErr != nil || got.State != environments.StateRunning {
		t.Fatalf("resource corrupted after demo errors: %+v err=%v", got, getErr)
	}

	// 3. Partial allocation (token returned with insecure URL) was retained and gets revoked on Delete.
	e.fake.update(func(f *fakeDaytona) {
		f.previews["orphan-insecure"] = &fakePreviewToken{
			sandboxID: "sb-1",
			port:      8080,
			token:     "orphan-insecure",
			expiresAt: time.Now().UTC().Add(time.Hour),
		}
	})

	// 4. CloseDemo provider failure keeps handle for retry, then retry succeeds.
	demo, err := e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.fail("POST /api/sandbox/{h}/ports/{port}/signed-preview-url/{token}/expire", http.StatusBadGateway)
	if err = e.broker.CloseDemo(ctx, res.ID, demo.ID); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("expected ErrProvider on CloseDemo 502, got %v", err)
	}
	if err = e.broker.CloseDemo(ctx, res.ID, demo.ID); err != nil {
		t.Fatalf("retry CloseDemo failed: %v", err)
	}

	// 5. Delete cleans up retained partial demo handles and destroys the sandbox.
	if err = e.broker.Delete(ctx, res.ID); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	foundOrphanRevoked := false
	for _, exp := range e.fake.expiredTokenLog() {
		if exp == "sb-1:8080:orphan-insecure" {
			foundOrphanRevoked = true
		}
	}
	if !foundOrphanRevoked {
		t.Fatalf("partial demo handle was not revoked during Delete: %v", e.fake.expiredTokenLog())
	}

	// 6. Caller cancellation stays matchable as context.Canceled.
	res2, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = e.broker.RequestDemo(canceledCtx, res2.ID, environments.DemoInput{Port: 8080}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestDemoProtectsSecretsAndKeepsLinksOutOfLogs(t *testing.T) {
	ctx := context.Background()
	e, _ := newDemoBrokerEnv(t, nil, nil)

	const connectorSecret = "forge-connector-secret-canary"
	t.Setenv("DAYTONA_API_KEY", testKey)
	t.Setenv("FORGE_CONNECTOR_TOKEN", connectorSecret)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	e.fake.listenService("sb-1", 8080, "<h1>safe-demo</h1>")

	// Reject demo name containing provider key before any vendor call.
	callsBefore := len(e.fake.callLog())
	_, err = e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080, Name: "qa-" + testKey})
	if !errors.Is(err, environments.ErrInvalid) || len(e.fake.callLog()) != callsBefore {
		t.Fatalf("demo name secret check: err=%v calls=%d", err, len(e.fake.callLog())-callsBefore)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("error leaked api key: %v", err)
	}

	demo, err := e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: 8080, Name: "qa"})
	if err != nil {
		t.Fatal(err)
	}

	// Browser response and returned demo metadata never carry provider or forge credentials.
	_, body := openBrowserURL(t, demo.URL)
	for _, secret := range []string{testKey, connectorSecret, envCanary} {
		if strings.Contains(demo.URL, secret) || strings.Contains(body, secret) {
			t.Fatalf("credential %q exposed in demo url or response", secret)
		}
	}

	// Extract signed preview token from stored provider handle and verify logs never emit URL, token, or API key.
	rec := e.record(t)
	demoRec := rec.Demos[demo.ID]
	_, previewToken, err := decodeDemoHandle(demoRec.ProviderHandle)
	if err != nil {
		t.Fatal(err)
	}

	signed := SignedPreviewURL{SandboxID: "sb-1", Port: 8080, Token: previewToken, URL: demo.URL}
	alloc := environments.DemoAllocation{Handle: demoRec.ProviderHandle, URL: demo.URL, Access: demo.Access}

	var logBuf bytes.Buffer
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("demo", "key", Secret(testKey), "demo", demo, "rec", demoRec, "alloc", alloc, "signed", signed)
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("demo", "key", Secret(testKey), "demo", demo, "rec", demoRec, "alloc", alloc, "signed", signed)
	formatted := fmt.Sprintf(
		"%v %+v %#v %s | %v %+v %#v | %v %+v %#v | %v %+v %#v",
		demo, demo, demo, demo,
		demoRec, demoRec, demoRec,
		alloc, alloc, alloc,
		signed, signed, signed,
	)
	logged := logBuf.String() + formatted
	for _, sensitive := range []string{testKey, connectorSecret, envCanary, demo.URL, previewToken} {
		if strings.Contains(logged, sensitive) {
			t.Fatalf("sensitive value %q leaked into logs/fmt: %s", sensitive, logged)
		}
	}

	// Vendor error echoing API key and preview token during CloseDemo redacts both in error and LastError.
	e.fake.update(func(f *fakeDaytona) {
		f.onExpirePreview = func(_ string, _ int, tok string) (int, string) {
			return http.StatusInternalServerError, "cannot revoke " + tok + " with key " + testKey
		}
	})
	_, stopErr := e.broker.Stop(ctx, res.ID)
	if stopErr == nil {
		t.Fatal("expected stop failure from expire error")
	}
	got, err := e.broker.Get(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{testKey, previewToken, demo.URL} {
		if strings.Contains(stopErr.Error(), sensitive) || strings.Contains(got.LastError, sensitive) {
			t.Fatalf("sensitive value %q leaked in error=%q lastError=%q", sensitive, stopErr.Error(), got.LastError)
		}
	}

	// Transport error during ExpireSignedPreviewURL redacts token embedded in the request path.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	c, err := NewClient(Config{APIKey: testKey, APIURL: deadURL})
	if err != nil {
		t.Fatal(err)
	}
	trErr := c.ExpireSignedPreviewURL(ctx, "sb-1", 8080, previewToken)
	if trErr == nil || strings.Contains(trErr.Error(), previewToken) || strings.Contains(trErr.Error(), testKey) {
		t.Fatalf("transport error leaked token or key: %v", trErr)
	}
}

func TestDemoEndsOnStopDeleteExpirationAndRecoversAcrossRestart(t *testing.T) {
	ctx := context.Background()
	clock := newTestClock(time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC))
	e, _ := newDemoBrokerEnv(t, clock, nil)

	// --- Scenario 1: Stop ends demo access; Restart + new RequestDemo restores working access ---
	r1, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	e.fake.listenService("sb-1", 8080, "<h1>v1-before-stop</h1>")

	d1, err := e.broker.RequestDemo(ctx, r1.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	if status, body := openBrowserURL(t, d1.URL); status != http.StatusOK || body != "<h1>v1-before-stop</h1>" {
		t.Fatalf("before stop: %d %q", status, body)
	}

	if _, err = e.broker.Stop(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := openBrowserURL(t, d1.URL); status != http.StatusGone {
		t.Fatalf("after stop old link = %d, want 410", status)
	}
	if demos, _ := e.broker.ListDemos(ctx, r1.ID); len(demos) != 0 {
		t.Fatalf("expected 0 demos after stop, got %v", demos)
	}

	if _, err = e.broker.Restart(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := openBrowserURL(t, d1.URL); status != http.StatusGone {
		t.Fatalf("old link must stay revoked after restart: %d", status)
	}
	// After Daytona restart, the service listens again and caller requests a fresh demo endpoint.
	e.fake.listenService("sb-1", 8080, "<h1>v2-after-stop-restart</h1>")
	d2, err := e.broker.RequestDemo(ctx, r1.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	if d2.URL == d1.URL {
		t.Fatal("expected fresh preview URL after restart")
	}
	if status, body := openBrowserURL(t, d2.URL); status != http.StatusOK || body != "<h1>v2-after-stop-restart</h1>" {
		t.Fatalf("after stop+restart new link = %d %q", status, body)
	}

	// --- Scenario 2: Direct Restart from running state revokes active demo; new RequestDemo restores access ---
	if _, err = e.broker.Restart(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := openBrowserURL(t, d2.URL); status != http.StatusGone {
		t.Fatalf("after direct restart old link = %d, want 410", status)
	}
	if demos, _ := e.broker.ListDemos(ctx, r1.ID); len(demos) != 0 {
		t.Fatalf("expected 0 demos after direct restart, got %v", demos)
	}
	e.fake.listenService("sb-1", 8080, "<h1>v3-after-direct-restart</h1>")
	d3, err := e.broker.RequestDemo(ctx, r1.ID, environments.DemoInput{Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	if status, body := openBrowserURL(t, d3.URL); status != http.StatusOK || body != "<h1>v3-after-direct-restart</h1>" {
		t.Fatalf("after direct restart new link = %d %q", status, body)
	}

	// --- Scenario 3: Delete ends demo access and destroys the sandbox ---
	if err = e.broker.Delete(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := openBrowserURL(t, d3.URL); status != http.StatusGone {
		t.Fatalf("after delete link = %d, want 410", status)
	}
	if e.fake.state("sb-1") != StateDestroyed {
		t.Fatalf("expected sb-1 destroyed, got %s", e.fake.state("sb-1"))
	}

	// --- Scenario 4: Demo TTL expiration, rental expiration, and ReclaimExpired cleanup ---
	rentalExp := clock.Now().Add(30 * time.Minute)
	expIn := onDemand()
	expIn.ExpiresAt = &rentalExp
	r2, err := e.broker.Create(ctx, expIn)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.listenService("sb-2", 3000, "<h1>expiring-app</h1>")

	shortExp := clock.Now().Add(10 * time.Minute)
	dShort, err := e.broker.RequestDemo(ctx, r2.ID, environments.DemoInput{Port: 3000, ExpiresAt: &shortExp})
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(9*time.Minute + 59*time.Second)
	if status, _ := openBrowserURL(t, dShort.URL); status != http.StatusOK {
		t.Fatalf("1s before demo expiry = %d, want 200", status)
	}

	clock.Advance(time.Second)
	if !dShort.ExpiredAt(clock.Now()) {
		t.Fatal("expected dShort.ExpiredAt to be true at deadline")
	}
	if status, _ := openBrowserURL(t, dShort.URL); status != http.StatusGone {
		t.Fatalf("at demo expiry = %d, want 410", status)
	}

	// While rental is still unexpired, caller can close the expired demo and obtain a fresh one.
	if err = e.broker.CloseDemo(ctx, r2.ID, dShort.ID); err != nil {
		t.Fatalf("closing expired demo failed: %v", err)
	}
	dFresh, err := e.broker.RequestDemo(ctx, r2.ID, environments.DemoInput{Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := openBrowserURL(t, dFresh.URL); status != http.StatusOK {
		t.Fatalf("fresh demo before rental expiry = %d, want 200", status)
	}

	// At rental deadline: demo link expires, new requests fail with ErrExpired, and ReclaimExpired tears down rental.
	clock.Advance(20 * time.Minute)
	if status, _ := openBrowserURL(t, dFresh.URL); status != http.StatusGone {
		t.Fatalf("at rental expiry = %d, want 410", status)
	}
	if _, err = e.broker.RequestDemo(ctx, r2.ID, environments.DemoInput{Port: 3000}); !errors.Is(err, environments.ErrExpired) {
		t.Fatalf("expected ErrExpired after rental expiry, got %v", err)
	}

	report, err := e.broker.ReclaimExpired(ctx)
	if err != nil || len(report.Reclaimed) != 1 || report.Reclaimed[0] != r2.ID {
		t.Fatalf("ReclaimExpired = %+v err=%v", report, err)
	}
	if e.fake.state("sb-2") != StateDestroyed || e.fake.activePreviewCount("sb-2") != 0 {
		t.Fatalf("reclaim did not destroy sandbox or clear previews: state=%s active=%d",
			e.fake.state("sb-2"), e.fake.activePreviewCount("sb-2"))
	}
}

func TestDemoConcurrentRequestsAndCleanup(t *testing.T) {
	ctx := context.Background()
	e, _ := newDemoBrokerEnv(t, nil, nil)

	res, err := e.broker.Create(ctx, onDemand())
	if err != nil {
		t.Fatal(err)
	}
	for port := 8000; port < 8008; port++ {
		e.fake.listenService("sb-1", port, fmt.Sprintf("port-%d", port))
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 8 {
		port := 8000 + i
		wg.Add(1)
		go func() {
			defer wg.Done()
			demo, reqErr := e.broker.RequestDemo(ctx, res.ID, environments.DemoInput{Port: port})
			if reqErr != nil {
				errs <- reqErr
				return
			}
			if _, listErr := e.broker.ListDemos(ctx, res.ID); listErr != nil {
				errs <- listErr
				return
			}
			if closeErr := e.broker.CloseDemo(ctx, res.ID, demo.ID); closeErr != nil {
				errs <- closeErr
			}
		}()
	}
	wg.Wait()
	close(errs)

	for runErr := range errs {
		t.Fatalf("concurrent demo operation failed: %v", runErr)
	}
	if e.fake.activePreviewCount("sb-1") != 0 {
		t.Fatalf("expected 0 remaining previews, got %d", e.fake.activePreviewCount("sb-1"))
	}
}
