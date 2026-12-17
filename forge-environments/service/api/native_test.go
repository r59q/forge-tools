package api

import (
	"net/http"
	"testing"

	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestNativeEnvironmentsRESTAndGRPC(t *testing.T) {
	h := setup(t)
	ctx := authorized()

	// List configured native sources and capabilities over gRPC and REST.
	grpcSources, err := h.grpcClient.ListNativeSources(ctx, &pb.ListNativeSourcesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var restSources pb.ListNativeSourcesResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/sources", nil, &restSources)
	if !proto.Equal(grpcSources, &restSources) || len(grpcSources.GetSources()) != 2 {
		t.Fatalf("sources mismatch: grpc=%+v rest=%+v", grpcSources, &restSources)
	}
	ghSrc := grpcSources.GetSources()[0]
	if ghSrc.GetId() != "gh" || ghSrc.GetKind() != "github" ||
		!ghSrc.GetCapabilities().GetList() || !ghSrc.GetCapabilities().GetCreate() ||
		ghSrc.GetCapabilities().GetStop() || ghSrc.GetCapabilities().GetRestart() {
		t.Fatalf("unexpected gh source: %+v", ghSrc)
	}

	// Create over REST with URL-encoded repository and environment name containing a slash.
	var created pb.CreateNativeEnvironmentResponse
	restCall(
		t,
		h.restHandler,
		http.MethodPost,
		"/v1/sources/gh/repositories/acme%2Fapp/environments",
		&pb.CreateNativeEnvironmentRequest{Name: "prod/eu"},
		&created,
	)

	env := created.GetEnvironment()
	if env.GetSource() != "gh" || env.GetRepository() != "acme/app" || env.GetName() != "prod/eu" ||
		env.GetUrl() == "" || env.GetId() == "" || env.GetCreatedAt() == nil || env.GetUpdatedAt() == nil {
		t.Fatalf("unexpected native env: %+v", env)
	}

	// List native environments over both gRPC and REST.
	grpcListed, err := h.grpcClient.ListNativeEnvironments(ctx, &pb.ListNativeEnvironmentsRequest{
		Source:     "gh",
		Repository: "acme/app",
	})
	if err != nil || len(grpcListed.GetEnvironments()) != 1 || grpcListed.GetEnvironments()[0].GetName() != "prod/eu" {
		t.Fatalf("grpc list native failed: %+v %v", grpcListed, err)
	}
	var restListed pb.ListNativeEnvironmentsResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/sources/gh/repositories/acme%2Fapp/environments", nil, &restListed)
	if len(restListed.GetEnvironments()) != 1 || restListed.GetEnvironments()[0].GetName() != "prod/eu" {
		t.Fatalf("rest list native failed: %+v", &restListed)
	}

	// Duplicate create returns AlreadyExists (HTTP 409) over both transports.
	if _, err := h.grpcClient.CreateNativeEnvironment(ctx, &pb.CreateNativeEnvironmentRequest{
		Source:     "gh",
		Repository: "acme/app",
		Name:       "prod/eu",
	}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("expected AlreadyExists on gRPC, got %v", err)
	}
	dupResp := restRaw(h.restHandler, http.MethodPost, "/v1/sources/gh/repositories/acme%2Fapp/environments",
		[]byte(`{"name":"prod/eu"}`), map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
	if dupResp.Code != http.StatusConflict {
		t.Fatalf("expected 409 on REST duplicate, got %d %s", dupResp.Code, dupResp.Body.String())
	}

	// Get over both gRPC and REST (with %2F in repository and name) match.
	grpcGot, err := h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source:     "gh",
		Repository: "acme/app",
		Name:       "prod/eu",
	})
	if err != nil {
		t.Fatal(err)
	}

	var restGot pb.GetNativeEnvironmentResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/sources/gh/repositories/acme%2Fapp/environments/prod%2Feu", nil, &restGot)
	if !proto.Equal(grpcGot.GetEnvironment(), restGot.GetEnvironment()) {
		t.Fatalf("native get mismatch:\ngrpc: %+v\nrest: %+v", grpcGot.GetEnvironment(), restGot.GetEnvironment())
	}

	// Stop and restart are unsupported on GitHub -> Unimplemented (HTTP 501) on both transports.
	if _, err = h.grpcClient.StopNativeEnvironment(ctx, &pb.StopNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "prod/eu",
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented for gRPC stop, got %v", err)
	}
	if _, err = h.grpcClient.RestartNativeEnvironment(ctx, &pb.RestartNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "prod/eu",
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented for gRPC restart, got %v", err)
	}

	for _, action := range []string{":stop", ":restart"} {
		w := restRaw(h.restHandler, http.MethodPost,
			"/v1/sources/gh/repositories/acme%2Fapp/environments/prod%2Feu"+action,
			[]byte(`{}`),
			map[string]string{"Authorization": "Bearer " + testToken, "Content-Type": "application/json"})
		if w.Code != http.StatusNotImplemented {
			t.Fatalf("expected 501 for REST %s, got %d %s", action, w.Code, w.Body.String())
		}
	}

	// Non-GitHub source also returns Unimplemented (HTTP 501).
	if _, err = h.grpcClient.ListNativeEnvironments(ctx, &pb.ListNativeEnvironmentsRequest{
		Source: "gl", Repository: "acme/app",
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented for gitlab list, got %v", err)
	}
	if _, err = h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source: "gl", Repository: "acme/app", Name: "staging",
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented for gitlab source, got %v", err)
	}

	// Delete over REST, then verify NotFound over gRPC.
	restCall(t, h.restHandler, http.MethodDelete, "/v1/sources/gh/repositories/acme%2Fapp/environments/prod%2Feu", nil, &pb.DeleteNativeEnvironmentResponse{})
	if _, err = h.grpcClient.GetNativeEnvironment(ctx, &pb.GetNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "prod/eu",
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound after delete, got %v", err)
	}

	// Create and delete over gRPC as well.
	grpcCreated, err := h.grpcClient.CreateNativeEnvironment(ctx, &pb.CreateNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "staging",
	})
	if err != nil || grpcCreated.GetEnvironment().GetName() != "staging" {
		t.Fatalf("grpc create native failed: %+v %v", grpcCreated, err)
	}
	if _, err = h.grpcClient.DeleteNativeEnvironment(ctx, &pb.DeleteNativeEnvironmentRequest{
		Source: "gh", Repository: "acme/app", Name: "staging",
	}); err != nil {
		t.Fatal(err)
	}
}
