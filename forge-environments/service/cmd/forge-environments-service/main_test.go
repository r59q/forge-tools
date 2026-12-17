package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-environments/library/daytona"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func emptyEnv(string) string { return "" }

func TestParseDefaultsAndValidation(t *testing.T) {
	s, err := parse(nil, emptyEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if s.vendor != "" || s.ConnectorURL != "" || s.dataDirectory != defaultDataDir ||
		s.GRPCAddress != defaultGRPCListen || s.HTTPAddress != defaultHTTPListen ||
		s.TokenEnv != "FORGE_ENVIRONMENTS_TOKEN" || s.Timeout != 5*time.Minute ||
		s.reclaim.pollInterval != environments.DefaultPollInterval ||
		s.reclaim.retryInterval != environments.DefaultRetryInterval ||
		s.reclaim.shutdownTimeout != defaultReclaimShutdownTimeout {
		t.Fatalf("unexpected defaults: %+v", s)
	}

	// Environment configuration and flag override for Daytona vendor.
	env := map[string]string{
		"FORGE_ENVIRONMENTS_VENDOR":                    "daytona",
		"FORGE_ENVIRONMENTS_DAYTONA_API_KEY_ENV":       "daytona_api_key",
		"FORGE_ENVIRONMENTS_DAYTONA_API_URL":           "http://127.0.0.1:18080/api",
		"FORGE_ENVIRONMENTS_DAYTONA_ORG_ID":            "org-env",
		"FORGE_ENVIRONMENTS_DAYTONA_SNAPSHOT":          "snap-env",
		"FORGE_ENVIRONMENTS_DAYTONA_TARGET":            "eu",
		"FORGE_ENVIRONMENTS_DAYTONA_AUTO_STOP_MINUTES": "0",
		"FORGE_ENVIRONMENTS_DAYTONA_POLL_INTERVAL":     "100ms",
		"FORGE_ENVIRONMENTS_DAYTONA_READY_TIMEOUT":     "2m",
		"FORGE_ENVIRONMENTS_DAYTONA_DEMO_TTL":          "30m",
		"FORGE_ENVIRONMENTS_RECLAIM_POLL_INTERVAL":     "2m",
		"FORGE_ENVIRONMENTS_RECLAIM_RETRY_INTERVAL":    "15s",
		"FORGE_ENVIRONMENTS_RECLAIM_SHUTDOWN_TIMEOUT":  "0s",
	}
	s, err = parse([]string{"--daytona-target=us"}, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if s.vendor != daytona.Vendor || s.daytona.apiKeyEnv != "daytona_api_key" ||
		s.daytona.orgID != "org-env" || s.daytona.snapshot != "snap-env" || s.daytona.target != "us" ||
		s.daytona.autoStopMinutes == nil || *s.daytona.autoStopMinutes != 0 ||
		s.daytona.pollInterval != 100*time.Millisecond || s.daytona.readyTimeout != 2*time.Minute ||
		s.daytona.demoTTL != 30*time.Minute || s.reclaim.pollInterval != 2*time.Minute ||
		s.reclaim.retryInterval != 15*time.Second || s.reclaim.shutdownTimeout != 0 {
		t.Fatalf("unexpected daytona settings: %+v", s)
	}

	// Default Daytona API key env name when vendor=daytona and neither file nor env is specified.
	s, err = parse([]string{"--vendor=daytona"}, emptyEnv, io.Discard)
	if err != nil || s.daytona.apiKeyEnv != "FORGE_ENVIRONMENTS_DAYTONA_API_KEY" {
		t.Fatalf("default daytona key env: %+v %v", s, err)
	}

	// --help prints usage and returns flag.ErrHelp.
	var help bytes.Buffer
	if _, err := parse([]string{"--help"}, emptyEnv, &help); !errors.Is(err, flag.ErrHelp) || !strings.Contains(help.String(), "-vendor") {
		t.Fatalf("expected ErrHelp with usage, got err=%v help=%q", err, help.String())
	}

	badArgs := [][]string{
		{"--data-dir="},
		{"--vendor=unknown-secret-vendor"},
		{"--daytona-api-url=https://example.com"},
		{"--daytona-api-key-file=/tmp/secret-key"},
		{"--vendor=daytona", "--daytona-api-key-file=/tmp/a", "--daytona-api-key-env=B"},
		{"--vendor=daytona", "--daytona-auto-stop-minutes=-1"},
		{"--vendor=daytona", "--daytona-auto-stop-minutes=abc"},
		{"--vendor=daytona", "--daytona-poll-interval=0s"},
		{"--vendor=daytona", "--daytona-ready-timeout=-1s"},
		{"--vendor=daytona", "--daytona-demo-ttl=500ms"},
		{"--vendor=daytona", "--daytona-demo-ttl=25h"},
		{"--reclaim-poll-interval=0s"},
		{"--reclaim-retry-interval=-1s"},
		{"--reclaim-shutdown-timeout=-1s"},
		{"--token-env=A", "--token-file=B"},
		{"--unknown-flag"},
	}
	for _, args := range badArgs {
		_, err := parse(args, emptyEnv, io.Discard)
		if err == nil {
			t.Fatalf("accepted invalid args %v", args)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("error for %v leaked input: %v", args, err)
		}
	}
}

func TestStartupRejectsBadVendorAndSecretsWithoutLeaking(t *testing.T) {
	t.Setenv("ENV_SVC_TEST_TOKEN", testServiceToken)
	base := settings{
		Settings: servicekit.Settings{
			GRPCAddress: "127.0.0.1:0",
			HTTPAddress: "127.0.0.1:0",
			TokenEnv:    "ENV_SVC_TEST_TOKEN",
			Timeout:     time.Second,
		},
		dataDirectory: t.TempDir(),
		reclaim: reclaimSettings{
			pollInterval:    time.Minute,
			retryInterval:   30 * time.Second,
			shutdownTimeout: time.Second,
		},
	}

	// Missing service token.
	noSvcTok := base
	noSvcTok.TokenEnv = "ENV_SVC_MISSING_TOKEN"
	if err := runWith(context.Background(), noSvcTok, runtimeOptions{}); err == nil {
		t.Fatal("expected missing service token error")
	}

	// Selected Daytona vendor with missing API key fails startup cleanly.
	missingKey := base
	missingKey.vendor = daytona.Vendor
	missingKey.daytona.apiKeyEnv = "ENV_SVC_MISSING_DAYTONA_KEY"
	if err := runWith(context.Background(), missingKey, runtimeOptions{}); err == nil {
		t.Fatal("expected missing daytona key error")
	}

	// Insecure remote Daytona URL fails startup without leaking the key or URL.
	t.Setenv("ENV_SVC_DAYTONA_SECRET", testDaytonaKey)
	badURL := base
	badURL.vendor = daytona.Vendor
	badURL.daytona.apiKeyEnv = "ENV_SVC_DAYTONA_SECRET"
	badURL.daytona.apiURL = "http://remote.daytona.example/api"
	err := runWith(context.Background(), badURL, runtimeOptions{})
	if err == nil || strings.Contains(err.Error(), testDaytonaKey) || strings.Contains(err.Error(), "remote.daytona.example") {
		t.Fatalf("unexpected insecure URL error: %v", err)
	}

	// Invalid connector URL fails startup.
	t.Setenv("ENV_SVC_CONN_TOKEN", testConnectorToken)
	badConn := base
	badConn.ConnectorURL = "ftp://bad.example"
	badConn.ConnectorTokenEnv = "ENV_SVC_CONN_TOKEN"
	if err := runWith(context.Background(), badConn, runtimeOptions{}); err == nil {
		t.Fatal("expected bad connector URL error")
	}
}

func TestSafeModeTransportsAndAuth(t *testing.T) {
	t.Setenv("ENV_SAFE_TOKEN", testServiceToken)
	s := settings{
		Settings: servicekit.Settings{
			GRPCAddress: "127.0.0.1:0",
			HTTPAddress: "127.0.0.1:0",
			TokenEnv:    "ENV_SAFE_TOKEN",
			Timeout:     5 * time.Second,
		},
		dataDirectory: t.TempDir(),
		reclaim: reclaimSettings{
			pollInterval:    time.Minute,
			retryInterval:   30 * time.Second,
			shutdownTimeout: time.Second,
		},
	}

	svc := startService(t, s, runtimeOptions{})

	// Unauthenticated REST and gRPC requests are rejected before routing.
	if code, _ := restDo(t, http.MethodPost, svc.httpBase+"/v1/resources", "", &pb.CreateResourceRequest{
		Vendor:  daytona.Vendor,
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	}); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", code)
	}
	if code, _ := restDo(t, http.MethodPost, svc.httpBase+"/v1/resources", "wrong-token", &pb.CreateResourceRequest{
		Vendor:  daytona.Vendor,
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	}); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", code)
	}
	badGRPC := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer wrong-token")
	if _, err := svc.grpcClient.CreateResource(badGRPC, &pb.CreateResourceRequest{
		Vendor:  daytona.Vendor,
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated on gRPC, got %v", err)
	}

	// Authenticated calls in safe mode: vendor not registered -> NotFound, no connector -> NotFound.
	if code, _ := restDo(t, http.MethodPost, svc.httpBase+"/v1/resources", testServiceToken, &pb.CreateResourceRequest{
		Vendor:  daytona.Vendor,
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	}); code != http.StatusNotFound {
		t.Fatalf("expected 404 in safe mode for unconfigured vendor, got %d", code)
	}
	if _, err := svc.grpcClient.GetNativeEnvironment(authedGRPC(), &pb.GetNativeEnvironmentRequest{
		Source:     "gh",
		Repository: "acme/app",
		Name:       "prod",
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound without connector, got %v", err)
	}
}

func TestNativeRoutingThroughConnectorProxy(t *testing.T) {
	proxyURL, stub, gh := newFakeConnectorWithGitHub(t)

	t.Setenv("ENV_NATIVE_SVC_TOKEN", testServiceToken)
	t.Setenv("ENV_NATIVE_CONN_TOKEN", testConnectorToken)

	s := settings{
		Settings: servicekit.Settings{
			GRPCAddress:       "127.0.0.1:0",
			HTTPAddress:       "127.0.0.1:0",
			TokenEnv:          "ENV_NATIVE_SVC_TOKEN",
			ConnectorURL:      proxyURL,
			ConnectorTokenEnv: "ENV_NATIVE_CONN_TOKEN",
			Timeout:           5 * time.Second,
		},
		dataDirectory: t.TempDir(),
		reclaim: reclaimSettings{
			pollInterval:    time.Minute,
			retryInterval:   30 * time.Second,
			shutdownTimeout: time.Second,
		},
	}

	// Safe mode (no rental vendor) still serves connector-backed native forge environments.
	svc := startService(t, s, runtimeOptions{})

	sources, err := svc.grpcClient.ListNativeSources(authedGRPC(), &pb.ListNativeSourcesRequest{})
	if err != nil || len(sources.GetSources()) != 1 || sources.GetSources()[0].GetId() != "gh" ||
		!sources.GetSources()[0].GetCapabilities().GetList() {
		t.Fatalf("native gRPC list sources failed: %+v %v", sources, err)
	}

	var created pb.CreateNativeEnvironmentResponse
	restExpect(
		t,
		http.MethodPost,
		svc.httpBase+"/v1/sources/gh/repositories/acme%2Fapp/environments",
		&pb.CreateNativeEnvironmentRequest{Name: "prod/eu"},
		&created,
	)
	if created.GetEnvironment().GetName() != "prod/eu" || created.GetEnvironment().GetSource() != "gh" {
		t.Fatalf("unexpected native create: %+v", created.GetEnvironment())
	}

	var listed pb.ListNativeEnvironmentsResponse
	restExpect(
		t,
		http.MethodGet,
		svc.httpBase+"/v1/sources/gh/repositories/acme%2Fapp/environments",
		nil,
		&listed,
	)
	if len(listed.GetEnvironments()) != 1 || listed.GetEnvironments()[0].GetName() != "prod/eu" {
		t.Fatalf("unexpected native list: %+v", &listed)
	}

	got, err := svc.grpcClient.GetNativeEnvironment(authedGRPC(), &pb.GetNativeEnvironmentRequest{
		Source:     "gh",
		Repository: "acme/app",
		Name:       "prod/eu",
	})
	if err != nil || got.GetEnvironment().GetName() != "prod/eu" {
		t.Fatalf("native gRPC get failed: %+v %v", got, err)
	}

	// Verify the forge received the proxy-injected forge credential, never the connector or service token.
	gh.mu.Lock()
	headers := append([]string(nil), gh.authHdr...)
	gh.mu.Unlock()
	if len(headers) == 0 {
		t.Fatal("expected requests to reach fake GitHub")
	}
	for _, h := range headers {
		if h != "Bearer "+testForgeSecret {
			t.Fatalf("unexpected forge Authorization header: %q", h)
		}
	}

	// Delete over REST.
	restExpect(
		t,
		http.MethodDelete,
		svc.httpBase+"/v1/sources/gh/repositories/acme%2Fapp/environments/prod%2Feu",
		nil,
		&pb.DeleteNativeEnvironmentResponse{},
	)

	// Revoking the connector client token takes effect immediately on the next RPC.
	stub.revoked.Store(true)
	_, err = svc.grpcClient.GetNativeEnvironment(authedGRPC(), &pb.GetNativeEnvironmentRequest{
		Source:     "gh",
		Repository: "acme/app",
		Name:       "prod/eu",
	})
	if err == nil || status.Code(err) == codes.NotFound || strings.Contains(err.Error(), testConnectorToken) {
		t.Fatalf("expected connector auth failure after revocation without secret leak, got %v", err)
	}
}

func TestDaytonaRoutingFileAndEnvSecrets(t *testing.T) {
	fake := newFakeDaytona(t, testDaytonaKey)

	keyFile := filepath.Join(t.TempDir(), "daytona_api_key")
	if err := os.WriteFile(keyFile, []byte(testDaytonaKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ENV_DAYTONA_SVC_TOKEN", testServiceToken)
	zero := 0
	s := settings{
		Settings: servicekit.Settings{
			GRPCAddress: "127.0.0.1:0",
			HTTPAddress: "127.0.0.1:0",
			TokenEnv:    "ENV_DAYTONA_SVC_TOKEN",
			Timeout:     5 * time.Second,
		},
		dataDirectory: t.TempDir(),
		vendor:        daytona.Vendor,
		daytona: daytonaSettings{
			apiKeyFile:      keyFile,
			apiURL:          fake.apiURL(),
			orgID:           "org-synthetic",
			snapshot:        "snap-default",
			target:          "us",
			autoStopMinutes: &zero,
			pollInterval:    time.Millisecond,
			readyTimeout:    2 * time.Second,
		},
		reclaim: reclaimSettings{
			pollInterval:    time.Minute,
			retryInterval:   30 * time.Second,
			shutdownTimeout: time.Second,
		},
	}

	clock := newTestClock(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	svc := startService(t, s, runtimeOptions{now: clock.Now})

	deadline := clock.Now().Add(time.Hour)
	var created pb.CreateResourceResponse
	restExpect(t, http.MethodPost, svc.httpBase+"/v1/resources", &pb.CreateResourceRequest{
		Vendor:    daytona.Vendor,
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(deadline),
		Spec:      &pb.ResourceSpec{Name: "ci-box"},
	}, &created)

	resID := created.GetResource().GetId()
	if resID == "" || created.GetResource().GetVendor() != daytona.Vendor {
		t.Fatalf("unexpected created resource: %+v", created.GetResource())
	}

	creates := fake.createRequests()
	if len(creates) != 1 || creates[0].Snapshot != "snap-default" || creates[0].Target != "us" ||
		creates[0].AutoStopInterval == nil || *creates[0].AutoStopInterval != 0 {
		t.Fatalf("unexpected daytona create request: %+v", creates)
	}
	hdrs := fake.requestHeaders()
	if len(hdrs) == 0 || hdrs[0].Get("X-Daytona-Organization-ID") != "org-synthetic" {
		t.Fatalf("missing org header on daytona request: %+v", hdrs)
	}

	// List, inspect, run staged/background workloads, open demo, stop, restart and delete over gRPC & REST.
	var listResp pb.ListResourcesResponse
	restExpect(t, http.MethodGet, svc.httpBase+"/v1/resources", nil, &listResp)
	if len(listResp.GetResources()) != 1 || listResp.GetResources()[0].GetId() != resID {
		t.Fatalf("list resources failed: %+v", &listResp)
	}

	insp, err := svc.grpcClient.GetResource(authedGRPC(), &pb.GetResourceRequest{Id: resID})
	if err != nil || insp.GetProviderState() != string(environments.StateRunning) {
		t.Fatalf("inspect failed: %+v %v", insp, err)
	}
	if strings.Contains(insp.String(), testDaytonaKey) {
		t.Fatalf("inspect response leaked daytona key")
	}

	work, err := svc.grpcClient.RunWorkload(authedGRPC(), &pb.RunWorkloadRequest{
		Id:      resID,
		Command: []string{"echo", "hello"},
		Files:   map[string][]byte{"app/build.sh": []byte("echo ok\n")},
	})
	if err != nil || work.GetExitCode() != 0 || !strings.Contains(string(work.GetStdout()), "echo") {
		t.Fatalf("workload failed: %+v %v", work, err)
	}
	if got := string(fake.uploadedFiles("sb-1")["app/build.sh"]); got != "echo ok\n" {
		t.Fatalf("staged file mismatch: %q", got)
	}

	bgWork, err := svc.grpcClient.RunWorkload(authedGRPC(), &pb.RunWorkloadRequest{
		Id:         resID,
		Command:    []string{"python3", "-m", "http.server", "8080"},
		Background: true,
	})
	if err != nil || !bgWork.GetBackground() || !strings.HasSuffix(bgWork.GetProcessId(), "/bg-cmd-1") {
		t.Fatalf("background workload failed: %+v %v", bgWork, err)
	}

	var demoResp pb.CreateDemoResponse
	restExpect(t, http.MethodPost, svc.httpBase+"/v1/resources/"+resID+"/demos", &pb.CreateDemoRequest{
		Port: 8080,
	}, &demoResp)
	if demoResp.GetDemo().GetUrl() == "" ||
		demoResp.GetDemo().GetAccess() != string(environments.DemoAccessBearerLink) ||
		demoResp.GetDemo().GetDetails()["sandbox_id"] != "sb-1" {
		t.Fatalf("expected demo URL and metadata: %+v", demoResp.GetDemo())
	}

	restExpect(t, http.MethodPost, svc.httpBase+"/v1/resources/"+resID+":stop", &pb.StopResourceRequest{}, &pb.StopResourceResponse{})
	if len(fake.revokedDemos()) != 1 {
		t.Fatalf("expected demo revoked on stop, got %v", fake.revokedDemos())
	}

	if _, err := svc.grpcClient.RestartResource(authedGRPC(), &pb.RestartResourceRequest{Id: resID}); err != nil {
		t.Fatalf("restart failed: %v", err)
	}

	restExpect(t, http.MethodDelete, svc.httpBase+"/v1/resources/"+resID, nil, &pb.DeleteResourceResponse{})
	if len(fake.deleted()) != 1 {
		t.Fatalf("expected sandbox deleted, got %v", fake.deleted())
	}

	svc.stop()

	// Also verify custom environment variable name (e.g. daytona_api_key) works cleanly.
	t.Setenv("daytona_api_key", testDaytonaKey)
	sEnv := s
	sEnv.dataDirectory = t.TempDir()
	sEnv.daytona.apiKeyFile = ""
	sEnv.daytona.apiKeyEnv = "daytona_api_key"
	svc2 := startService(t, sEnv, runtimeOptions{now: clock.Now})
	created2, err := svc2.grpcClient.CreateResource(authedGRPC(), &pb.CreateResourceRequest{
		Vendor:  daytona.Vendor,
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	})
	if err != nil || created2.GetResource().GetId() == "" {
		t.Fatalf("env-sourced daytona key failed: %+v %v", created2, err)
	}
	if _, err := svc2.grpcClient.DeleteResource(authedGRPC(), &pb.DeleteResourceRequest{Id: created2.GetResource().GetId()}); err != nil {
		t.Fatal(err)
	}
}

func TestRestartPreservesResourcesAndResumesCleanup(t *testing.T) {
	fake := newFakeDaytona(t, testDaytonaKey)
	dataDir := t.TempDir()

	t.Setenv("ENV_RESTART_SVC_TOKEN", testServiceToken)
	t.Setenv("ENV_RESTART_DAYTONA_KEY", testDaytonaKey)

	clock := newTestClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	s := settings{
		Settings: servicekit.Settings{
			GRPCAddress: "127.0.0.1:0",
			HTTPAddress: "127.0.0.1:0",
			TokenEnv:    "ENV_RESTART_SVC_TOKEN",
			Timeout:     5 * time.Second,
		},
		dataDirectory: dataDir,
		vendor:        daytona.Vendor,
		daytona: daytonaSettings{
			apiKeyEnv:    "ENV_RESTART_DAYTONA_KEY",
			apiURL:       fake.apiURL(),
			pollInterval: time.Millisecond,
			readyTimeout: 2 * time.Second,
		},
		reclaim: reclaimSettings{
			pollInterval:    20 * time.Millisecond,
			retryInterval:   20 * time.Millisecond,
			shutdownTimeout: time.Second,
		},
	}

	// First run: create short-lived resource A (with a demo) and longer-lived resource B.
	svc1 := startService(t, s, runtimeOptions{now: clock.Now})

	resA, err := svc1.grpcClient.CreateResource(authedGRPC(), &pb.CreateResourceRequest{
		Vendor:    daytona.Vendor,
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(clock.Now().Add(5 * time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	idA := resA.GetResource().GetId()

	if _, err := svc1.grpcClient.CreateDemo(authedGRPC(), &pb.CreateDemoRequest{
		Id:   idA,
		Port: 3000,
	}); err != nil {
		t.Fatal(err)
	}

	resB, err := svc1.grpcClient.CreateResource(authedGRPC(), &pb.CreateResourceRequest{
		Vendor:    daytona.Vendor,
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(clock.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	idB := resB.GetResource().GetId()

	svc1.stop()

	// Advance clock so A is overdue while the service is down, and B is still unexpired.
	clock.Advance(10 * time.Minute)

	passes := make(chan environments.ReclaimReport, 16)
	svc2 := startService(t, s, runtimeOptions{
		now: clock.Now,
		onPass: func(r environments.ReclaimReport) {
			select {
			case passes <- r:
			default:
			}
		},
	})

	// Wait for startup cleanup to reclaim overdue resource A.
	waitForReclaim(t, passes, idA)

	if len(fake.revokedDemos()) != 1 {
		t.Fatalf("expected overdue resource demo revoked on restart cleanup, got %v", fake.revokedDemos())
	}
	if _, err := svc2.grpcClient.GetResource(authedGRPC(), &pb.GetResourceRequest{Id: idA}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected overdue resource A to be reclaimed, got %v", err)
	}

	// Resource B survived restart intact.
	inspB, err := svc2.grpcClient.GetResource(authedGRPC(), &pb.GetResourceRequest{Id: idB})
	if err != nil || inspB.GetResource().GetState() != string(environments.StateRunning) {
		t.Fatalf("expected resource B to survive restart, got %+v %v", inspB, err)
	}

	// Advance clock past B's deadline and verify automatic background cleanup reclaims B too.
	clock.Advance(2 * time.Hour)
	waitForReclaim(t, passes, idB)

	if _, err := svc2.grpcClient.GetResource(authedGRPC(), &pb.GetResourceRequest{Id: idB}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected expired resource B to be reclaimed, got %v", err)
	}
	if len(fake.deleted()) != 2 {
		t.Fatalf("expected both sandboxes deleted, got %v", fake.deleted())
	}
}

func waitForReclaim(t *testing.T, passes <-chan environments.ReclaimReport, wantID string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case rep := <-passes:
			for _, id := range rep.Reclaimed {
				if id == wantID {
					return
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for resource %s to be reclaimed", wantID)
		}
	}
}

func TestShutdownDrainsInFlightCleanupSafely(t *testing.T) {
	t.Run("drains within shutdown timeout", func(t *testing.T) {
		fake := newFakeDaytona(t, testDaytonaKey)
		dataDir := t.TempDir()
		clock := newTestClock(time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC))

		t.Setenv("ENV_DRAIN_SVC_TOKEN", testServiceToken)
		t.Setenv("ENV_DRAIN_DAYTONA_KEY", testDaytonaKey)

		s := settings{
			Settings: servicekit.Settings{
				GRPCAddress: "127.0.0.1:0",
				HTTPAddress: "127.0.0.1:0",
				TokenEnv:    "ENV_DRAIN_SVC_TOKEN",
				Timeout:     5 * time.Second,
			},
			dataDirectory: dataDir,
			vendor:        daytona.Vendor,
			daytona: daytonaSettings{
				apiKeyEnv:    "ENV_DRAIN_DAYTONA_KEY",
				apiURL:       fake.apiURL(),
				pollInterval: time.Millisecond,
				readyTimeout: 2 * time.Second,
			},
			reclaim: reclaimSettings{
				pollInterval:    time.Minute,
				retryInterval:   time.Minute,
				shutdownTimeout: 2 * time.Second,
			},
		}

		// Create expiring resource, then stop before expiration.
		svc1 := startService(t, s, runtimeOptions{now: clock.Now})
		res, err := svc1.grpcClient.CreateResource(authedGRPC(), &pb.CreateResourceRequest{
			Vendor:    daytona.Vendor,
			Segment:   pb.Segment_SEGMENT_ON_DEMAND,
			ExpiresAt: timestamppb.New(clock.Now().Add(5 * time.Minute)),
		})
		if err != nil {
			t.Fatal(err)
		}
		id := res.GetResource().GetId()
		svc1.stop()

		// Advance clock past deadline and block delete until shutdown is underway.
		clock.Advance(10 * time.Minute)
		deleteStarted := make(chan struct{})
		releaseDelete := make(chan struct{})
		var startOnce sync.Once
		var delCanceled bool
		fake.setOnDelete(func(ctx context.Context, _ string) error {
			startOnce.Do(func() { close(deleteStarted) })
			select {
			case <-releaseDelete:
				return nil
			case <-ctx.Done():
				delCanceled = true
				return ctx.Err()
			}
		})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runWith(ctx, s, runtimeOptions{now: clock.Now})
		}()

		select {
		case <-deleteStarted:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("startup cleanup did not begin deleting overdue resource")
		}

		// Initiate shutdown while deletion is in flight.
		cancel()

		// Verify runWith waits for the in-flight deletion rather than abandoning it.
		select {
		case err := <-done:
			t.Fatalf("service exited before in-flight cleanup finished: %v", err)
		case <-time.After(80 * time.Millisecond):
		}

		close(releaseDelete)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("unexpected shutdown error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown timed out")
		}

		if delCanceled {
			t.Fatal("in-flight deletion was canceled before shutdown timeout")
		}

		// Confirm the record was removed cleanly from persistent storage.
		store, err := environments.OpenFileStore(context.Background(), dataDir)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := store.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := snap.Resources[id]; exists {
			t.Fatalf("expected resource %s to be deleted during shutdown drain", id)
		}
	})

	t.Run("cancels after shutdown timeout and preserves handle", func(t *testing.T) {
		fake := newFakeDaytona(t, testDaytonaKey)
		dataDir := t.TempDir()
		clock := newTestClock(time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC))

		t.Setenv("ENV_TIMEOUT_SVC_TOKEN", testServiceToken)
		t.Setenv("ENV_TIMEOUT_DAYTONA_KEY", testDaytonaKey)

		s := settings{
			Settings: servicekit.Settings{
				GRPCAddress: "127.0.0.1:0",
				HTTPAddress: "127.0.0.1:0",
				TokenEnv:    "ENV_TIMEOUT_SVC_TOKEN",
				Timeout:     5 * time.Second,
			},
			dataDirectory: dataDir,
			vendor:        daytona.Vendor,
			daytona: daytonaSettings{
				apiKeyEnv:    "ENV_TIMEOUT_DAYTONA_KEY",
				apiURL:       fake.apiURL(),
				pollInterval: time.Millisecond,
				readyTimeout: 2 * time.Second,
			},
			reclaim: reclaimSettings{
				pollInterval:    time.Minute,
				retryInterval:   time.Minute,
				shutdownTimeout: 50 * time.Millisecond,
			},
		}

		svc1 := startService(t, s, runtimeOptions{now: clock.Now})
		res, err := svc1.grpcClient.CreateResource(authedGRPC(), &pb.CreateResourceRequest{
			Vendor:    daytona.Vendor,
			Segment:   pb.Segment_SEGMENT_ON_DEMAND,
			ExpiresAt: timestamppb.New(clock.Now().Add(5 * time.Minute)),
		})
		if err != nil {
			t.Fatal(err)
		}
		id := res.GetResource().GetId()
		svc1.stop()

		clock.Advance(10 * time.Minute)
		deleteStarted := make(chan struct{})
		var startOnce sync.Once
		fake.setOnDelete(func(ctx context.Context, _ string) error {
			startOnce.Do(func() { close(deleteStarted) })
			<-ctx.Done()
			return ctx.Err()
		})

		var logs bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runWith(ctx, s, runtimeOptions{now: clock.Now, logOut: &logs})
		}()

		select {
		case <-deleteStarted:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("startup cleanup did not start")
		}

		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("unexpected shutdown error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown did not bound blocked cleanup")
		}

		if strings.Contains(logs.String(), testDaytonaKey) {
			t.Fatalf("cleanup failure log leaked secret: %q", logs.String())
		}

		// Record and provider handle remain preserved as failed for the next restart.
		store, err := environments.OpenFileStore(context.Background(), dataDir)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := store.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rec, exists := snap.Resources[id]
		if !exists || rec.Resource.State != environments.StateFailed || rec.ProviderHandle == "" {
			t.Fatalf("expected failed record with preserved handle, got %+v (exists=%v)", rec, exists)
		}
	})
}
