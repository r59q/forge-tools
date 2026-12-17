package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-environments/library/native"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestAuthenticationBeforeSideEffects(t *testing.T) {
	h := setup(t)
	badGRPC := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer wrong-token")

	// Unauthenticated gRPC calls for both rented and native endpoints.
	for _, ctx := range []context.Context{context.Background(), badGRPC} {
		if _, err := h.grpcClient.ListResources(ctx, &pb.ListResourcesRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated for ListResources, got %v", err)
		}
		if _, err := h.grpcClient.ListNativeSources(ctx, &pb.ListNativeSourcesRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated for ListNativeSources, got %v", err)
		}
		if _, err := h.grpcClient.ListNativeEnvironments(ctx, &pb.ListNativeEnvironmentsRequest{
			Source:     "gh",
			Repository: "acme/app",
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated for ListNativeEnvironments, got %v", err)
		}
		if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
			Vendor:  "fake",
			Segment: pb.Segment_SEGMENT_STABLE,
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated, got %v", err)
		}
		if _, err := h.grpcClient.CreateNativeEnvironment(ctx, &pb.CreateNativeEnvironmentRequest{
			Source:     "gh",
			Repository: "acme/app",
			Name:       "staging",
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated, got %v", err)
		}
	}

	// Unauthenticated REST calls including header smuggling, malformed body, and duplicate headers.
	authCases := []struct {
		name    string
		headers http.Header
	}{
		{name: "missing", headers: http.Header{}},
		{name: "wrong", headers: http.Header{"Authorization": {"Bearer wrong-secret"}}},
		{name: "grpc-metadata-smuggle", headers: http.Header{"Grpc-Metadata-Authorization": {"Bearer " + testToken}}},
		{name: "duplicate-auth", headers: http.Header{"Authorization": {"Bearer " + testToken, "Bearer " + testToken}}},
	}

	for _, tc := range authCases {
		for _, target := range []string{"/v1/resources", "/v1/sources/gh/repositories/acme%2Fapp/environments"} {
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader("malformed secret-payload"))
			req.Header = tc.headers.Clone()
			w := httptest.NewRecorder()
			h.restHandler.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s: expected 401, got %d %s", tc.name, target, w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Fatalf("%s %s: leaked input in body: %s", tc.name, target, w.Body.String())
			}
			var gwErr struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &gwErr); err != nil || gwErr.Code != int(codes.Unauthenticated) {
				t.Fatalf("%s %s: expected gateway status JSON, got %q (%v)", tc.name, target, w.Body.String(), err)
			}
		}
	}

	// Zero provider, sources, or forge side effects occurred.
	if calls := h.provider.Calls(); len(calls) != 0 {
		t.Fatalf("expected zero provider calls, got %+v", calls)
	}
	if got := h.sourcesCalls.Load(); got != 0 {
		t.Fatalf("expected zero sources calls, got %d", got)
	}
	if got := h.forge.callCount(); got != 0 {
		t.Fatalf("expected zero forge calls, got %d", got)
	}
}

func TestValidationAndStatusMappings(t *testing.T) {
	h := setup(t)
	ctx := authorized()

	// Malformed inputs -> InvalidArgument (400).
	if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "fake",
		Segment: pb.Segment_SEGMENT_UNSPECIFIED,
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unspecified segment: %v", err)
	}
	if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:    "fake",
		Segment:   pb.Segment_SEGMENT_STABLE,
		ExpiresAt: timestamppb.New(h.clock.Now().Add(time.Hour)),
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("stable with expiry: %v", err)
	}
	if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:    "fake",
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(h.clock.Now().Add(-time.Minute)),
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("past expiry: %v", err)
	}
	if _, err := h.grpcClient.GetResource(ctx, &pb.GetResourceRequest{Id: "not-a-hex-id"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid id: %v", err)
	}
	if _, err := h.grpcClient.CreateDemo(ctx, &pb.CreateDemoRequest{
		Id:   "0123456789abcdef0123456789abcdef",
		Port: 70000,
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("port out of range: %v", err)
	}
	if _, err := h.grpcClient.RunWorkload(ctx, &pb.RunWorkloadRequest{
		Id:      "0123456789abcdef0123456789abcdef",
		Command: []string{"echo"},
		Timeout: durationpb.New(-time.Second),
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("negative timeout: %v", err)
	}
	if _, err := h.grpcClient.RunWorkload(ctx, &pb.RunWorkloadRequest{
		Id:      "0123456789abcdef0123456789abcdef",
		Command: []string{"echo"},
		Files:   map[string][]byte{"../escape.sh": []byte("nope")},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid staged file path: %v", err)
	}

	// Unknown JSON field rejected with 400 and never echoed.
	unknownField := restRaw(h.restHandler, http.MethodPost, "/v1/resources",
		[]byte(`{"vendor":"fake","segment":"SEGMENT_STABLE","secretUnknown":true}`),
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if unknownField.Code != http.StatusBadRequest || strings.Contains(unknownField.Body.String(), "secretUnknown") {
		t.Fatalf("unknown field: %d %s", unknownField.Code, unknownField.Body.String())
	}

	// Unknown vendor and unknown native source -> NotFound (404).
	if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "missing-vendor",
		Segment: pb.Segment_SEGMENT_STABLE,
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown vendor: %v", err)
	}
	if _, err := h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source:     "missing-source",
		Repository: "acme/app",
		Name:       "prod",
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown source: %v", err)
	}

	// Inactive and expired resources -> FailedPrecondition (400).
	created, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:    "fake",
		Segment:   pb.Segment_SEGMENT_ON_DEMAND,
		ExpiresAt: timestamppb.New(h.clock.Now().Add(5 * time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	resID := created.GetResource().GetId()

	if _, err = h.grpcClient.StopResource(ctx, &pb.StopResourceRequest{Id: resID}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.grpcClient.RunWorkload(ctx, &pb.RunWorkloadRequest{
		Id:      resID,
		Command: []string{"true"},
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("inactive workload: %v", err)
	}
	if _, err = h.grpcClient.StopResource(ctx, &pb.StopResourceRequest{Id: resID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("invalid transition stop->stop: %v", err)
	}

	// Expire the resource: restart and demo fail with FailedPrecondition, inspect still succeeds with expired=true.
	h.clock.Advance(10 * time.Minute)
	if _, err = h.grpcClient.RestartResource(ctx, &pb.RestartResourceRequest{Id: resID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expired restart: %v", err)
	}
	insp, err := h.grpcClient.GetResource(ctx, &pb.GetResourceRequest{Id: resID})
	if err != nil || !insp.GetExpired() {
		t.Fatalf("expected expired=true inspect, got %+v %v", insp, err)
	}
}

func TestUnsupportedConflictFailuresAndTimeouts(t *testing.T) {
	stopStarted := make(chan struct{})
	releaseStop := make(chan struct{})

	limitedCaps := environments.Capabilities{Stable: true, Inspect: true, Delete: true}
	limited := fakeprovider.New(fakeprovider.Config{Name: "limited", Capabilities: &limitedCaps})

	flaky := fakeprovider.New(fakeprovider.Config{
		Name: "flaky",
		OnCreate: func(context.Context, environments.ProvisionRequest) (environments.Instance, error) {
			return environments.Instance{}, errors.New("vendor failure: api_key=super-secret-value")
		},
	})

	blocking := fakeprovider.New(fakeprovider.Config{
		Name: "blocking",
		OnStop: func(ctx context.Context, _ string) error {
			close(stopStarted)
			select {
			case <-releaseStop:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		OnRunWorkload: func(ctx context.Context, _ string, _ environments.WorkloadInput) (environments.WorkloadResult, error) {
			<-ctx.Done()
			return environments.WorkloadResult{}, ctx.Err()
		},
	})

	var failSources bool
	h := setup(t, setupOptions{
		providers: map[string]environments.Provider{
			"limited":  limited,
			"flaky":    flaky,
			"blocking": blocking,
		},
		timeout: 3 * time.Second,
		sourcesFn: func(defaultClient *native.Client) Sources {
			return func(context.Context) (*native.Client, error) {
				if failSources {
					return nil, errors.New("connector down: bearer=super-secret-connector")
				}
				return defaultClient, nil
			}
		},
	})
	ctx := authorized()

	// Unsupported segment -> Unimplemented (501).
	if _, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "limited",
		Segment: pb.Segment_SEGMENT_ON_DEMAND,
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("unsupported segment: %v", err)
	}

	// Upstream provider failure -> Unavailable (503), no secret leaked over gRPC or REST.
	_, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "flaky",
		Segment: pb.Segment_SEGMENT_STABLE,
	})
	if status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("flaky gRPC error: %v", err)
	}
	w := restRaw(h.restHandler, http.MethodPost, "/v1/resources",
		[]byte(`{"vendor":"flaky","segment":"SEGMENT_STABLE"}`),
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "super-secret") {
		t.Fatalf("flaky REST error: %d %s", w.Code, w.Body.String())
	}

	// Forge 403 -> PermissionDenied (403); forge 500 -> Unavailable (503) with no secret leak.
	h.forge.setFailure(http.StatusForbidden, `{"message":"forbidden secret-token"}`)
	_, err = h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "prod",
	})
	if status.Code(err) != codes.PermissionDenied || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("forge 403: %v", err)
	}

	h.forge.setFailure(http.StatusInternalServerError, `{"message":"internal secret-forge-500"}`)
	w = restRaw(h.restHandler, http.MethodGet, "/v1/sources/gh/repositories/acme%2Fapp/environments/prod", nil,
		map[string]string{"Authorization": "Bearer " + testToken})
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "secret-forge-500") {
		t.Fatalf("forge 500 REST: %d %s", w.Code, w.Body.String())
	}
	h.forge.setFailure(0, "")

	// Sources loader failure -> Unavailable (503), no secret leaked.
	failSources = true
	_, err = h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "prod",
	})
	if status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("sources failure: %v", err)
	}
	failSources = false

	// Workload timeout -> DeadlineExceeded (504).
	res, err := h.grpcClient.CreateResource(ctx, &pb.CreateResourceRequest{
		Vendor:  "blocking",
		Segment: pb.Segment_SEGMENT_STABLE,
	})
	if err != nil {
		t.Fatal(err)
	}
	resID := res.GetResource().GetId()

	if _, err = h.grpcClient.RunWorkload(ctx, &pb.RunWorkloadRequest{
		Id:      resID,
		Command: []string{"sleep"},
		Timeout: durationpb.New(40 * time.Millisecond),
	}); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("expected DeadlineExceeded for gRPC workload timeout, got %v", err)
	}
	w = restRaw(h.restHandler, http.MethodPost, "/v1/resources/"+resID+":runWorkload",
		[]byte(`{"command":["sleep"],"timeout":"0.04s"}`),
		map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 for REST workload timeout, got %d %s", w.Code, w.Body.String())
	}

	// Conflicting concurrent operation -> Aborted (409) on both transports.
	stopDone := make(chan error, 1)
	go func() {
		_, stopErr := h.grpcClient.StopResource(ctx, &pb.StopResourceRequest{Id: resID})
		stopDone <- stopErr
	}()
	<-stopStarted

	if _, err = h.grpcClient.DeleteResource(ctx, &pb.DeleteResourceRequest{Id: resID}); status.Code(err) != codes.Aborted {
		close(releaseStop)
		t.Fatalf("expected Aborted for concurrent delete, got %v", err)
	}
	w = restRaw(h.restHandler, http.MethodDelete, "/v1/resources/"+resID, nil,
		map[string]string{"Authorization": "Bearer " + testToken})
	if w.Code != http.StatusConflict {
		close(releaseStop)
		t.Fatalf("expected 409 for REST concurrent delete, got %d %s", w.Code, w.Body.String())
	}

	close(releaseStop)
	if err = <-stopDone; err != nil {
		t.Fatalf("background stop failed: %v", err)
	}
}
