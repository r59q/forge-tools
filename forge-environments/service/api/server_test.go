package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-environments/library/native"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const testToken = "test-only-token"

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

type fakeForgeEnv struct {
	id   int64
	name string
}

type fakeForge struct {
	t      *testing.T
	repo   string
	mu     sync.Mutex
	envs   map[string]fakeForgeEnv
	calls  []string
	nextID int64
	status int
	body   string
}

func newFakeForge(t *testing.T, repo string) *fakeForge {
	t.Helper()
	return &fakeForge{t: t, repo: repo, envs: map[string]fakeForgeEnv{}}
}

func (f *fakeForge) setFailure(statusCode int, body string) {
	f.mu.Lock()
	f.status = statusCode
	f.body = body
	f.mu.Unlock()
}

func (f *fakeForge) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := r.URL.EscapedPath()
	f.calls = append(f.calls, r.Method+" "+path)

	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = fmt.Fprint(w, f.body)
		return
	}

	listPath := "/repos/" + f.repo + "/environments"
	if path == listPath && r.Method == http.MethodGet {
		items := make([]map[string]any, 0, len(f.envs))
		for _, env := range f.envs {
			items = append(items, map[string]any{
				"id":         env.id,
				"name":       env.name,
				"html_url":   "https://github.com/" + f.repo + "/deployments/activity_log?environments_filter=" + url.QueryEscape(env.name),
				"created_at": "2026-12-01T00:00:00Z",
				"updated_at": "2026-12-01T00:00:00Z",
			})
		}
		data, _ := json.Marshal(map[string]any{"environments": items})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	}

	prefix := listPath + "/"
	if !strings.HasPrefix(path, prefix) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"Not Found"}`)
		return
	}

	escaped := strings.TrimPrefix(path, prefix)
	name, err := url.PathUnescape(escaped)
	if err != nil || strings.Contains(escaped, "/") {
		f.t.Errorf("unexpected escaped environment name %q", escaped)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	key := strings.ToLower(name)
	_, exists := f.envs[key]
	switch {
	case r.Method == http.MethodPut:
		if !exists {
			f.nextID++
			f.envs[key] = fakeForgeEnv{id: f.nextID, name: name}
		}
		f.writeEnv(w, key)
	case !exists:
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"Not Found"}`)
	case r.Method == http.MethodGet:
		f.writeEnv(w, key)
	case r.Method == http.MethodDelete:
		delete(f.envs, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeForge) writeEnv(w http.ResponseWriter, key string) {
	env := f.envs[key]
	data, _ := json.Marshal(map[string]any{
		"id":         env.id,
		"name":       env.name,
		"html_url":   "https://github.com/" + f.repo + "/deployments/activity_log?environments_filter=" + url.QueryEscape(env.name),
		"created_at": "2026-12-01T00:00:00Z",
		"updated_at": "2026-12-01T00:00:00Z",
	})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

type harness struct {
	server       *Server
	restHandler  http.Handler
	grpcClient   pb.EnvironmentsServiceClient
	broker       *environments.Broker
	provider     *fakeprovider.Provider
	forge        *fakeForge
	clock        *testClock
	sourcesCalls *atomic.Int32
}

type setupOptions struct {
	providers map[string]environments.Provider
	timeout   time.Duration
	sourcesFn func(defaultClient *native.Client) Sources
}

func setup(t *testing.T, opts ...setupOptions) *harness {
	t.Helper()

	var opt setupOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	clock := newTestClock(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC))
	primary := fakeprovider.New(fakeprovider.Config{Name: "fake", Now: clock.Now})
	providers := map[string]environments.Provider{"fake": primary}
	for k, v := range opt.providers {
		providers[k] = v
	}

	broker, err := environments.New(context.Background(), environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: providers,
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })

	forge := newFakeForge(t, "acme/app")
	forgeServer := httptest.NewServer(forge)
	t.Cleanup(forgeServer.Close)

	nativeClient, err := native.New(
		native.Source{
			ID: "gh",
			Session: &forgeauth.Session{
				Kind:    forgeauth.GitHub,
				BaseURL: forgeServer.URL,
				Client:  forgeServer.Client(),
			},
		},
		native.Source{
			ID: "gl",
			Session: &forgeauth.Session{
				Kind:    forgeauth.GitLab,
				BaseURL: forgeServer.URL,
				Client:  forgeServer.Client(),
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	var sourcesCalls atomic.Int32
	sources := func(ctx context.Context) (*native.Client, error) {
		sourcesCalls.Add(1)
		if opt.sourcesFn != nil {
			return opt.sourcesFn(nativeClient)(ctx)
		}
		return nativeClient, nil
	}

	timeout := opt.timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}

	srv, err := New(broker, sources, forgeauth.StaticToken(testToken), timeout)
	if err != nil {
		t.Fatal(err)
	}

	handler, err := srv.REST(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	pb.RegisterEnvironmentsServiceServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(listener) }()

	conn, err := grpc.NewClient(
		"passthrough:///buf",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		grpcServer.Stop()
		_ = listener.Close()
	})

	return &harness{
		server:       srv,
		restHandler:  handler,
		grpcClient:   pb.NewEnvironmentsServiceClient(conn),
		broker:       broker,
		provider:     primary,
		forge:        forge,
		clock:        clock,
		sourcesCalls: &sourcesCalls,
	}
}

func authorized() context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken)
}

func restCall(t *testing.T, h http.Handler, method, path string, in, out proto.Message) {
	t.Helper()
	var data []byte
	var err error
	if in != nil {
		data, err = protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
	}

	w := restRaw(h, method, path, data, map[string]string{
		"Authorization": "Bearer " + testToken,
		"Content-Type":  "application/json",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: status %d, body %s", method, path, w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", w.Header())
	}
	if out != nil {
		if err = protojson.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("unmarshal %s %s response %q: %v", method, path, w.Body.String(), err)
		}
	}
}

func restRaw(h http.Handler, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestNewValidation(t *testing.T) {
	h := setup(t)
	token := forgeauth.StaticToken(testToken)
	sources := Fixed(&native.Client{})

	if _, err := New(nil, sources, token, time.Second); err == nil {
		t.Fatal("expected error for nil broker")
	}
	if _, err := New(h.broker, nil, token, time.Second); err == nil {
		t.Fatal("expected error for nil sources")
	}
	if _, err := New(h.broker, sources, nil, time.Second); err == nil {
		t.Fatal("expected error for nil token")
	}
	if _, err := New(h.broker, sources, token, 0); err == nil {
		t.Fatal("expected error for zero timeout")
	}
	if _, err := New(h.broker, sources, token, -time.Second); err == nil {
		t.Fatal("expected error for negative timeout")
	}
}

func TestLifecycleBothSegments(t *testing.T) {
	h := setup(t)
	ctx := authorized()

	// Stable segment: create via REST, inspect/stop/restart via gRPC and REST, delete via REST.
	var stableCreated pb.CreateResourceResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources", &pb.CreateResourceRequest{
		Vendor:  "fake",
		Segment: pb.Segment_SEGMENT_STABLE,
		Spec: &pb.ResourceSpec{
			Name:    "build-box",
			Image:   "ubuntu:24.04",
			Profile: "medium",
			Region:  "eu-west",
			Labels:  map[string]string{"team": "core"},
		},
	}, &stableCreated)

	stable := stableCreated.GetResource()
	if stable.GetId() == "" || stable.GetVendor() != "fake" || stable.GetSegment() != pb.Segment_SEGMENT_STABLE ||
		stable.GetState() != string(environments.StateRunning) || stable.GetExpiresAt() != nil ||
		stable.GetSpec().GetImage() != "ubuntu:24.04" || stable.GetSpec().GetLabels()["team"] != "core" {
		t.Fatalf("unexpected stable resource: %+v", stable)
	}

	grpcList, err := h.grpcClient.ListResources(ctx, &pb.ListResourcesRequest{})
	if err != nil || len(grpcList.GetResources()) != 1 || grpcList.GetResources()[0].GetId() != stable.GetId() {
		t.Fatalf("grpc list resources: %+v %v", grpcList, err)
	}
	var restList pb.ListResourcesResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/resources", nil, &restList)
	if !proto.Equal(grpcList, &restList) {
		t.Fatalf("list resources mismatch:\ngrpc: %+v\nrest: %+v", grpcList, &restList)
	}

	grpcInsp, err := h.grpcClient.GetResource(ctx, &pb.GetResourceRequest{Id: stable.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	var restInsp pb.GetResourceResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/resources/"+stable.GetId(), nil, &restInsp)
	if !proto.Equal(grpcInsp, &restInsp) {
		t.Fatalf("inspect mismatch:\ngrpc: %+v\nrest: %+v", grpcInsp, &restInsp)
	}
	if grpcInsp.GetProviderState() != string(environments.StateRunning) || grpcInsp.GetExpired() ||
		grpcInsp.GetDetails()["segment"] != "stable" {
		t.Fatalf("unexpected inspection: %+v", grpcInsp)
	}

	var stopped pb.StopResourceResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources/"+stable.GetId()+":stop", &pb.StopResourceRequest{}, &stopped)
	if stopped.GetResource().GetState() != string(environments.StateStopped) {
		t.Fatalf("expected stopped, got %+v", stopped.GetResource())
	}

	restarted, err := h.grpcClient.RestartResource(ctx, &pb.RestartResourceRequest{Id: stable.GetId()})
	if err != nil || restarted.GetResource().GetState() != string(environments.StateRunning) {
		t.Fatalf("restart failed: %+v %v", restarted, err)
	}

	restCall(t, h.restHandler, http.MethodDelete, "/v1/resources/"+stable.GetId(), nil, &pb.DeleteResourceResponse{})
	if _, err = h.grpcClient.GetResource(ctx, &pb.GetResourceRequest{Id: stable.GetId()}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound after delete, got %v", err)
	}

	// On-demand segment with optional deadline: create via gRPC, stop via gRPC, restart via REST, delete via gRPC.
	deadline := h.clock.Now().Add(30 * time.Minute)
	odCreated, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:    "fake",
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(deadline),
	})
	if err != nil {
		t.Fatal(err)
	}
	od := odCreated.GetResource()
	if od.GetSegment() != pb.Segment_SEGMENT_ON_DEMAND || od.GetExpiresAt() == nil ||
		!od.GetExpiresAt().AsTime().Equal(deadline) {
		t.Fatalf("unexpected on-demand resource: %+v", od)
	}

	var odInsp pb.GetResourceResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/resources/"+od.GetId(), nil, &odInsp)
	if odInsp.GetExpired() || !odInsp.GetResource().GetExpiresAt().AsTime().Equal(deadline) {
		t.Fatalf("unexpected on-demand inspection: %+v", &odInsp)
	}

	grpcStopped, err := h.grpcClient.StopResource(ctx, &pb.StopResourceRequest{Id: od.GetId()})
	if err != nil || grpcStopped.GetResource().GetState() != string(environments.StateStopped) {
		t.Fatalf("grpc stop failed: %+v %v", grpcStopped, err)
	}

	var restRestarted pb.RestartResourceResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources/"+od.GetId()+":restart", &pb.RestartResourceRequest{}, &restRestarted)
	if restRestarted.GetResource().GetState() != string(environments.StateRunning) {
		t.Fatalf("rest restart failed: %+v", restRestarted.GetResource())
	}

	if _, err = h.grpcClient.DeleteResource(ctx, &pb.DeleteResourceRequest{Id: od.GetId()}); err != nil {
		t.Fatal(err)
	}

	// On-demand segment without deadline is also allowed.
	noDeadline, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "fake",
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	})
	if err != nil || noDeadline.GetResource().GetExpiresAt() != nil {
		t.Fatalf("on-demand without deadline: %+v %v", noDeadline, err)
	}
}

func TestWorkloadAndDemo(t *testing.T) {
	bigOut := bytes.Repeat([]byte("A"), maxWorkloadOutput+128)
	bigErr := bytes.Repeat([]byte("E"), maxWorkloadOutput+64)
	var seenInput environments.WorkloadInput

	clock := newTestClock(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC))
	custom := fakeprovider.New(fakeprovider.Config{
		Name: "work",
		Now:  clock.Now,
		OnRunWorkload: func(_ context.Context, _ string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			seenInput = in
			now := clock.Now()
			if in.Background {
				return environments.WorkloadResult{
					Background: true,
					ProcessID:  "forge-svc-1/cmd-9",
					StartedAt:  now,
				}, nil
			}
			if len(in.Command) > 0 && in.Command[0] == "large" {
				return environments.WorkloadResult{
					ExitCode:   42,
					Stdout:     bigOut,
					Stderr:     bigErr,
					StartedAt:  now,
					FinishedAt: now.Add(time.Second),
				}, nil
			}
			return environments.WorkloadResult{
				ExitCode:   7,
				Stdout:     append([]byte("out:"), in.Stdin...),
				Stderr:     []byte("warn"),
				StartedAt:  now,
				FinishedAt: now.Add(2 * time.Second),
			}, nil
		},
		OnOpenDemo: func(_ context.Context, handle string, req environments.DemoRequest) (environments.DemoAllocation, error) {
			return environments.DemoAllocation{
				Handle:    "demo-" + req.DemoID,
				URL:       fmt.Sprintf("%s://%s.work.local:%d/%s", req.Protocol, handle, req.Port, req.DemoID),
				ExpiresAt: req.ExpiresAt,
				Access:    environments.DemoAccessBearerLink,
				Details:   map[string]string{"vendor": "work", "scope": "port"},
			}, nil
		},
	})

	h := setup(t, setupOptions{providers: map[string]environments.Provider{"work": custom}})
	ctx := authorized()

	deadline := h.clock.Now().Add(time.Hour)
	created, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:    "work",
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(deadline),
	})
	if err != nil {
		t.Fatal(err)
	}
	resID := created.GetResource().GetId()

	// Run workload over REST preserving argv, workDir, env, stdin, staged files, timeout, nonzero exit code.
	var restWork pb.RunWorkloadResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources/"+resID+":runWorkload", &pb.RunWorkloadRequest{
		Command: []string{"go", "test", "./..."},
		WorkDir: "/workspace",
		Env:     map[string]string{"CI": "1"},
		Stdin:   []byte("payload"),
		Files:   map[string][]byte{"app/main.go": []byte("package main\n")},
		Timeout: durationpb.New(5 * time.Second),
	}, &restWork)
	if restWork.GetExitCode() != 7 || string(restWork.GetStdout()) != "out:payload" ||
		string(restWork.GetStderr()) != "warn" || restWork.GetStdoutTruncated() || restWork.GetStderrTruncated() ||
		restWork.GetBackground() || restWork.GetProcessId() != "" {
		t.Fatalf("unexpected workload response: %+v", &restWork)
	}
	if seenInput.WorkDir != "/workspace" || seenInput.Env["CI"] != "1" || seenInput.Timeout != 5*time.Second ||
		string(seenInput.Files["app/main.go"]) != "package main\n" || seenInput.Background {
		t.Fatalf("workload input not preserved: %+v", seenInput)
	}

	// Start a background service workload over REST and verify background/processId round-trip.
	var bgWork pb.RunWorkloadResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources/"+resID+":runWorkload", &pb.RunWorkloadRequest{
		Command:    []string{"python3", "-m", "http.server", "8080"},
		Background: true,
	}, &bgWork)
	if !bgWork.GetBackground() || bgWork.GetProcessId() != "forge-svc-1/cmd-9" || !seenInput.Background {
		t.Fatalf("unexpected background workload: resp=%+v seen=%+v", &bgWork, seenInput)
	}

	// Run large workload over gRPC and verify 1 MiB output bounding and truncation flags.
	grpcWork, err := h.grpcClient.RunWorkload(ctx, &pb.RunWorkloadRequest{
		Id:      resID,
		Command: []string{"large"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if grpcWork.GetExitCode() != 42 || len(grpcWork.GetStdout()) != maxWorkloadOutput ||
		len(grpcWork.GetStderr()) != maxWorkloadOutput || !grpcWork.GetStdoutTruncated() || !grpcWork.GetStderrTruncated() {
		t.Fatalf("unexpected truncated workload: exit=%d stdout=%d(%v) stderr=%d(%v)",
			grpcWork.GetExitCode(), len(grpcWork.GetStdout()), grpcWork.GetStdoutTruncated(),
			len(grpcWork.GetStderr()), grpcWork.GetStderrTruncated())
	}

	// Request demo over REST without explicit expires_at: inherits resource deadline.
	var restDemo pb.CreateDemoResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/resources/"+resID+"/demos", &pb.CreateDemoRequest{
		Port:     8080,
		Protocol: "https",
		Name:     "preview",
	}, &restDemo)
	demo := restDemo.GetDemo()
	if demo.GetId() == "" || demo.GetResourceId() != resID || demo.GetPort() != 8080 ||
		demo.GetProtocol() != "https" || demo.GetName() != "preview" || demo.GetUrl() == "" ||
		demo.GetAccess() != string(environments.DemoAccessBearerLink) || demo.GetDetails()["scope"] != "port" ||
		!demo.GetExpiresAt().AsTime().Equal(deadline) {
		t.Fatalf("unexpected demo: %+v", demo)
	}

	// Inspect over gRPC shows the active demo identically.
	insp, err := h.grpcClient.GetResource(ctx, &pb.GetResourceRequest{Id: resID})
	if err != nil || len(insp.GetDemos()) != 1 || !proto.Equal(demo, insp.GetDemos()[0]) {
		t.Fatalf("inspect demos mismatch: %+v %v", insp.GetDemos(), err)
	}

	// Close demo over REST.
	restCall(t, h.restHandler, http.MethodDelete, "/v1/resources/"+resID+"/demos/"+demo.GetId(), nil, &pb.DeleteDemoResponse{})

	// Request second demo over gRPC with explicit shorter expiry, then close over gRPC.
	demoExp := h.clock.Now().Add(15 * time.Minute)
	grpcDemo, err := h.grpcClient.CreateDemo(ctx, &pb.CreateDemoRequest{
		Id:        resID,
		Port:      3000,
		Name:      "api",
		ExpiresAt: timestamppb.New(demoExp),
	})
	if err != nil || grpcDemo.GetDemo().GetProtocol() != "http" ||
		!grpcDemo.GetDemo().GetExpiresAt().AsTime().Equal(demoExp) {
		t.Fatalf("grpc demo failed: %+v %v", grpcDemo, err)
	}
	if _, err = h.grpcClient.DeleteDemo(ctx, &pb.DeleteDemoRequest{Id: resID, DemoId: grpcDemo.GetDemo().GetId()}); err != nil {
		t.Fatal(err)
	}
}
