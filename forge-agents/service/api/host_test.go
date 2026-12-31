package api

import (
	"net/http"
	"testing"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestGetHostInfoGRPCAndREST(t *testing.T) {
	s := newServer(t, fakeExecutor{})
	client := dial(t, s)

	if _, err := client.GetHostInfo(t.Context(), &pb.GetHostInfoRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated GetHostInfo = %v, want Unauthenticated", err)
	}

	reply, err := client.GetHostInfo(authorized(t, "Bearer "+token), &pb.GetHostInfoRequest{})
	if err != nil {
		t.Fatalf("GetHostInfo gRPC failed: %v", err)
	}
	if reply.GetSpecs().GetCpuCores() <= 0 || reply.GetSpecs().GetRamBytes() <= 0 {
		t.Fatalf("unexpected gRPC host specs: %+v", reply.GetSpecs())
	}

	httpServer := restServer(t, s)
	if code, _ := do(t, httpServer, http.MethodGet, "/v1/host", nil, ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/host = %d, want 401", code)
	}

	code, body := do(t, httpServer, http.MethodGet, "/v1/host", nil, "Bearer "+token)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/host = %d %s", code, body)
	}
	var restReply pb.GetHostInfoResponse
	if err := protojson.Unmarshal(body, &restReply); err != nil {
		t.Fatalf("protojson.Unmarshal: %v (%s)", err, body)
	}
	if restReply.GetSpecs().GetCpuCores() <= 0 || restReply.GetSpecs().GetRamBytes() <= 0 {
		t.Fatalf("unexpected REST host specs: %+v", restReply.GetSpecs())
	}
}
