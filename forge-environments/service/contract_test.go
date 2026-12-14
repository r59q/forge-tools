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
	workload *pb.RunWorkloadRequest
	native   *pb.GetNativeEnvironmentRequest
}

func (s *server) RunWorkload(_ context.Context, req *pb.RunWorkloadRequest) (*pb.RunWorkloadResponse, error) {
	s.workload = req
	return &pb.RunWorkloadResponse{ExitCode: 7, Stdout: []byte("ok")}, nil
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
	req := httptest.NewRequest(http.MethodPost, "/v1/resources/r1:runWorkload", strings.NewReader(`{"command":["test","-v"],"stdin":"aGk="}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.workload == nil || srv.workload.Id != "r1" || string(srv.workload.Stdin) != "hi" || len(srv.workload.Command) != 2 || !strings.Contains(rec.Body.String(), `"exitCode":7`) {
		t.Fatalf("workload: status %d, request %+v, body %s", rec.Code, srv.workload, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/sources/s1/repositories/owner%2Frepo/environments/demo", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.native == nil || srv.native.Source != "s1" || srv.native.Repository != "owner/repo" || srv.native.Name != "demo" {
		t.Fatalf("native: status %d, request %+v, body %s", rec.Code, srv.native, rec.Body.String())
	}
}
