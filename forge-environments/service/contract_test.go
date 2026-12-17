package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
)

type server struct {
	pb.UnimplementedEnvironmentsServiceServer
	workload   *pb.RunWorkloadRequest
	native     *pb.GetNativeEnvironmentRequest
	nativeList *pb.ListNativeEnvironmentsRequest
	listRes    bool
	listSrc    bool
}

func (s *server) ListResources(_ context.Context, _ *pb.ListResourcesRequest) (*pb.ListResourcesResponse, error) {
	s.listRes = true
	return &pb.ListResourcesResponse{Resources: []*pb.Resource{{Id: "r1"}}}, nil
}

func (s *server) RunWorkload(_ context.Context, req *pb.RunWorkloadRequest) (*pb.RunWorkloadResponse, error) {
	s.workload = req
	return &pb.RunWorkloadResponse{ExitCode: 7, Stdout: []byte("ok"), Background: req.Background, ProcessId: "proc-1"}, nil
}

func (s *server) ListNativeSources(_ context.Context, _ *pb.ListNativeSourcesRequest) (*pb.ListNativeSourcesResponse, error) {
	s.listSrc = true
	return &pb.ListNativeSourcesResponse{Sources: []*pb.NativeSource{{Id: "s1", Kind: "github"}}}, nil
}

func (s *server) ListNativeEnvironments(_ context.Context, req *pb.ListNativeEnvironmentsRequest) (*pb.ListNativeEnvironmentsResponse, error) {
	s.nativeList = req
	return &pb.ListNativeEnvironmentsResponse{Environments: []*pb.NativeEnvironment{{Name: "demo"}}}, nil
}

func (s *server) GetNativeEnvironment(_ context.Context, req *pb.GetNativeEnvironmentRequest) (*pb.GetNativeEnvironmentResponse, error) {
	s.native = req
	return &pb.GetNativeEnvironmentResponse{Environment: &pb.NativeEnvironment{Name: req.Name}}, nil
}

func TestGatewayMappings(t *testing.T) {
	srv := &server{}
	mux := runtime.NewServeMux(runtime.WithUnescapingMode(runtime.UnescapingModeAllExceptReserved))
	if err := pb.RegisterEnvironmentsServiceHandlerServer(context.Background(), mux, srv); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/resources", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !srv.listRes || !strings.Contains(rec.Body.String(), `"r1"`) {
		t.Fatalf("list resources: status %d, called %v, body %s", rec.Code, srv.listRes, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/resources/r1:runWorkload",
		strings.NewReader(`{"command":["test","-v"],"stdin":"aGk=","files":{"app/run.sh":"ZWNobw=="},"background":true}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.workload == nil || srv.workload.Id != "r1" || string(srv.workload.Stdin) != "hi" ||
		len(srv.workload.Command) != 2 || string(srv.workload.Files["app/run.sh"]) != "echo" || !srv.workload.Background ||
		!strings.Contains(rec.Body.String(), `"exitCode":7`) || !strings.Contains(rec.Body.String(), `"background":true`) ||
		!strings.Contains(rec.Body.String(), `"processId":"proc-1"`) {
		t.Fatalf("workload: status %d, request %+v, body %s", rec.Code, srv.workload, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/sources", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !srv.listSrc || !strings.Contains(rec.Body.String(), `"s1"`) {
		t.Fatalf("list sources: status %d, called %v, body %s", rec.Code, srv.listSrc, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/sources/s1/repositories/owner%2Frepo/environments", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.nativeList == nil || srv.nativeList.Source != "s1" || srv.nativeList.Repository != "owner/repo" {
		t.Fatalf("list native: status %d, request %+v, body %s", rec.Code, srv.nativeList, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/sources/s1/repositories/owner%2Frepo/environments/demo", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.native == nil || srv.native.Source != "s1" || srv.native.Repository != "owner/repo" || srv.native.Name != "demo" {
		t.Fatalf("native: status %d, request %+v, body %s", rec.Code, srv.native, rec.Body.String())
	}
}
