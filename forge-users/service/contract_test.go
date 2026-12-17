package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
)

type contractServer struct {
	pb.UnimplementedUsersServiceServer
	resolveReq *pb.ResolveSessionRequest
	roleReq    *pb.UpdateUserRoleRequest
	unlinkReq  *pb.UnlinkIdentityRequest
	statusHit  bool
}

func (s *contractServer) ResolveSession(_ context.Context, req *pb.ResolveSessionRequest) (*pb.ResolveSessionResponse, error) {
	s.resolveReq = req
	return &pb.ResolveSessionResponse{
		User:    &pb.User{Id: "usr_1", Role: "admin", Status: "active", DisplayName: "Alice"},
		Session: &pb.Session{Id: "ses_1", UserId: "usr_1"},
	}, nil
}

func (s *contractServer) GetAuthStatus(_ context.Context, _ *pb.GetAuthStatusRequest) (*pb.GetAuthStatusResponse, error) {
	s.statusHit = true
	return &pb.GetAuthStatusResponse{
		BootstrapRequired: true,
		Providers:         []*pb.ProviderInfo{{Id: "oidc", Kind: "oidc", DisplayName: "OIDC"}},
	}, nil
}

func (s *contractServer) UpdateUserRole(_ context.Context, req *pb.UpdateUserRoleRequest) (*pb.UpdateUserRoleResponse, error) {
	s.roleReq = req
	return &pb.UpdateUserRoleResponse{
		User: &pb.User{Id: req.UserId, Role: req.Role, Status: "active"},
	}, nil
}

func (s *contractServer) UnlinkIdentity(_ context.Context, req *pb.UnlinkIdentityRequest) (*pb.UnlinkIdentityResponse, error) {
	s.unlinkReq = req
	return &pb.UnlinkIdentityResponse{}, nil
}

func TestGatewayMappings(t *testing.T) {
	srv := &contractServer{}
	mux := runtime.NewServeMux(runtime.WithUnescapingMode(runtime.UnescapingModeAllExceptReserved))
	if err := pb.RegisterUsersServiceHandlerServer(context.Background(), mux, srv); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/sessions:resolve", strings.NewReader(`{"token":"tok_abc"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.resolveReq == nil || srv.resolveReq.GetToken() != "tok_abc" ||
		!strings.Contains(rec.Body.String(), `"usr_1"`) {
		t.Fatalf("resolve session: status %d req=%+v body=%s", rec.Code, srv.resolveReq, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/auth/status", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !srv.statusHit || !strings.Contains(rec.Body.String(), `"bootstrapRequired":true`) {
		t.Fatalf("auth status: status %d hit=%v body=%s", rec.Code, srv.statusHit, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPatch, "/v1/users/usr_1/role", strings.NewReader(`{"role":"member"}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.roleReq == nil || srv.roleReq.GetUserId() != "usr_1" || srv.roleReq.GetRole() != "member" {
		t.Fatalf("update role: status %d req=%+v body=%s", rec.Code, srv.roleReq, rec.Body.String())
	}

	req = httptest.NewRequest(
		http.MethodPost,
		"/v1/users/usr_1/identities:unlink",
		strings.NewReader(`{"providerId":"oidc","subject":"https://idp/u/1"}`),
	)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || srv.unlinkReq == nil || srv.unlinkReq.GetUserId() != "usr_1" ||
		srv.unlinkReq.GetProviderId() != "oidc" || srv.unlinkReq.GetSubject() != "https://idp/u/1" {
		t.Fatalf("unlink identity: status %d req=%+v body=%s", rec.Code, srv.unlinkReq, rec.Body.String())
	}
}
