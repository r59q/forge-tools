package api

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-users/library/users"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const testToken = "test-users-service-token"

type testClock struct {
	mu  sync.Mutex
	now time.Time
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

type stubProvider struct {
	info users.ProviderInfo
}

func (p stubProvider) Info() users.ProviderInfo { return p.info }
func (p stubProvider) AuthURL(context.Context, users.AuthRequest) (string, error) {
	return "https://idp.example.com/auth", nil
}
func (p stubProvider) Exchange(context.Context, users.ExchangeRequest) (users.ExternalIdentity, error) {
	return users.ExternalIdentity{ProviderID: p.info.ID, Subject: "sub-1"}, nil
}

type harness struct {
	store       *users.Store
	server      *Server
	restHandler http.Handler
	grpcClient  pb.UsersServiceClient
	clock       *testClock
}

func setup(t *testing.T, providers ...users.Provider) *harness {
	t.Helper()
	clock := &testClock{now: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}

	store, err := users.Open(context.Background(), users.Config{
		DataDir:       t.TempDir(),
		BootstrapCode: "test-bootstrap-secret",
		SessionTTL:    time.Hour,
		Providers:     providers,
		Now:           clock.Now,
	})
	if err != nil {
		t.Fatalf("users.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	srv, err := New(store, forgeauth.StaticToken(testToken), 10*time.Second)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}

	restHandler, err := srv.REST(context.Background())
	if err != nil {
		t.Fatalf("srv.REST: %v", err)
	}

	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	pb.RegisterUsersServiceServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(listener) }()

	conn, err := grpc.NewClient(
		"passthrough:///buf",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		grpcServer.Stop()
		_ = listener.Close()
	})

	return &harness{
		store:       store,
		server:      srv,
		restHandler: restHandler,
		grpcClient:  pb.NewUsersServiceClient(conn),
		clock:       clock,
	}
}

func authCtx() context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken)
}

func restCall(t *testing.T, h http.Handler, method, path string, in, out proto.Message) {
	t.Helper()
	var body []byte
	var err error
	if in != nil {
		body, err = protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: status %d body=%s", method, path, rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", rec.Header())
	}
	if out != nil {
		if err := protojson.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("unmarshal %s %s %q: %v", method, path, rec.Body.String(), err)
		}
	}
}

func TestNewValidation(t *testing.T) {
	h := setup(t)
	tok := forgeauth.StaticToken(testToken)
	if _, err := New(nil, tok, time.Second); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := New(h.store, nil, time.Second); err == nil {
		t.Fatal("expected error for nil token")
	}
	if _, err := New(h.store, tok, 0); err == nil {
		t.Fatal("expected error for zero timeout")
	}
	if _, err := New(h.store, tok, -time.Second); err == nil {
		t.Fatal("expected error for negative timeout")
	}
}

func TestAuthenticationAndHeaderHardening(t *testing.T) {
	h := setup(t)

	// Unauthenticated gRPC rejected.
	if _, err := h.grpcClient.GetAuthStatus(context.Background(), &pb.GetAuthStatusRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated on gRPC, got %v", err)
	}

	// Missing Authorization on REST rejected.
	req := httptest.NewRequest(http.MethodGet, "/v1/auth/status", nil)
	rec := httptest.NewRecorder()
	h.restHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", rec.Code)
	}

	// Grpc-Metadata-Authorization header smuggling rejected.
	req = httptest.NewRequest(http.MethodGet, "/v1/auth/status", nil)
	req.Header.Set("Grpc-Metadata-Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.restHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for Grpc-Metadata-Authorization, got %d", rec.Code)
	}

	// Duplicate Authorization headers rejected.
	req = httptest.NewRequest(http.MethodGet, "/v1/auth/status", nil)
	req.Header.Add("Authorization", "Bearer "+testToken)
	req.Header.Add("Authorization", "Bearer other")
	rec = httptest.NewRecorder()
	h.restHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for duplicate Authorization headers, got %d", rec.Code)
	}

	// Unknown JSON fields rejected by servicekit.NewMux.
	req = httptest.NewRequest(http.MethodPost, "/v1/sessions:resolve", bytes.NewReader([]byte(`{"token":"x","unknown":1}`)))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.restHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown JSON field, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuthStatusResolveSessionAndUserLifecycle(t *testing.T) {
	h := setup(t,
		stubProvider{info: users.ProviderInfo{ID: "oidc", Kind: "oidc", DisplayName: "OIDC SSO"}},
		stubProvider{info: users.ProviderInfo{ID: "github", Kind: "github", DisplayName: "GitHub"}},
	)
	ctx := authCtx()

	// Auth status before bootstrap shows bootstrap_required=true and providers.
	grpcStatus, err := h.grpcClient.GetAuthStatus(ctx, &pb.GetAuthStatusRequest{})
	if err != nil {
		t.Fatalf("GetAuthStatus gRPC: %v", err)
	}
	var restStatus pb.GetAuthStatusResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/auth/status", nil, &restStatus)
	if !proto.Equal(grpcStatus, &restStatus) || !grpcStatus.GetBootstrapRequired() || len(grpcStatus.GetProviders()) != 2 {
		t.Fatalf("unexpected auth status: grpc=%+v rest=%+v", grpcStatus, &restStatus)
	}

	// Claim bootstrap to create initial admin and session.
	adminAuth, err := h.store.ClaimBootstrap(context.Background(), "test-bootstrap-secret", users.ExternalIdentity{
		ProviderID:  "oidc",
		Subject:     "sub-admin",
		Issuer:      "https://idp.example.com",
		DisplayName: "Alice Admin",
		Login:       "alice",
		Email:       "alice@example.com",
	})
	if err != nil {
		t.Fatalf("ClaimBootstrap: %v", err)
	}

	// Auth status after bootstrap shows bootstrap_required=false.
	restCall(t, h.restHandler, http.MethodGet, "/v1/auth/status", nil, &restStatus)
	if restStatus.GetBootstrapRequired() {
		t.Fatal("expected bootstrap_required=false after bootstrap")
	}

	// ResolveSession works identically over gRPC and REST.
	grpcResolved, err := h.grpcClient.ResolveSession(ctx, &pb.ResolveSessionRequest{Token: adminAuth.Session.Token})
	if err != nil {
		t.Fatalf("ResolveSession gRPC: %v", err)
	}
	var restResolved pb.ResolveSessionResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/sessions:resolve",
		&pb.ResolveSessionRequest{Token: adminAuth.Session.Token}, &restResolved)
	if !proto.Equal(grpcResolved, &restResolved) || grpcResolved.GetUser().GetId() != adminAuth.User.ID ||
		grpcResolved.GetUser().GetRole() != "admin" || grpcResolved.GetUser().GetDisplayName() != "Alice Admin" {
		t.Fatalf("unexpected resolved session: grpc=%+v rest=%+v", grpcResolved, &restResolved)
	}

	// Invalid token returns Unauthenticated.
	if _, err := h.grpcClient.ResolveSession(ctx, &pb.ResolveSessionRequest{Token: "bad-token"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for bad token, got %v", err)
	}

	// Last-admin guard returns FailedPrecondition.
	if _, err := h.grpcClient.UpdateUserRole(ctx, &pb.UpdateUserRoleRequest{
		UserId: adminAuth.User.ID,
		Role:   "member",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition demoting last admin, got %v", err)
	}
	if _, err := h.grpcClient.DisableUser(ctx, &pb.DisableUserRequest{UserId: adminAuth.User.ID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition disabling last admin, got %v", err)
	}

	// Create invite over REST, redeem in store, manage second user over gRPC and REST.
	var inviteResp pb.CreateInviteResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/invites", &pb.CreateInviteRequest{
		Role:      "member",
		Ttl:       durationpb.New(2 * time.Hour),
		Note:      "for bob",
		CreatedBy: adminAuth.User.ID,
	}, &inviteResp)
	if inviteResp.GetToken() == "" || inviteResp.GetInvite().GetRole() != "member" {
		t.Fatalf("unexpected invite response: %+v", &inviteResp)
	}

	invitesList, err := h.grpcClient.ListInvites(ctx, &pb.ListInvitesRequest{})
	if err != nil || len(invitesList.GetInvites()) != 1 {
		t.Fatalf("ListInvites: %+v %v", invitesList, err)
	}

	bobAuth, err := h.store.RedeemInvite(context.Background(), inviteResp.GetToken(), users.ExternalIdentity{
		ProviderID:  "github",
		Subject:     "42",
		DisplayName: "Bob Member",
		Login:       "bob",
	})
	if err != nil {
		t.Fatalf("RedeemInvite: %v", err)
	}

	// ListUsers, GetUser, UpdateUserRole, DisableUser, EnableUser.
	usersList, err := h.grpcClient.ListUsers(ctx, &pb.ListUsersRequest{})
	if err != nil || len(usersList.GetUsers()) != 2 {
		t.Fatalf("ListUsers: %+v %v", usersList, err)
	}
	var bobGet pb.GetUserResponse
	restCall(t, h.restHandler, http.MethodGet, "/v1/users/"+bobAuth.User.ID, nil, &bobGet)
	if bobGet.GetUser().GetRole() != "member" {
		t.Fatalf("GetUser bob: %+v", &bobGet)
	}

	var bobPromoted pb.UpdateUserRoleResponse
	restCall(t, h.restHandler, http.MethodPatch, "/v1/users/"+bobAuth.User.ID+"/role",
		&pb.UpdateUserRoleRequest{Role: "admin"}, &bobPromoted)
	if bobPromoted.GetUser().GetRole() != "admin" {
		t.Fatalf("expected admin role, got %+v", &bobPromoted)
	}

	disabledBob, err := h.grpcClient.DisableUser(ctx, &pb.DisableUserRequest{UserId: bobAuth.User.ID})
	if err != nil || disabledBob.GetUser().GetStatus() != "disabled" {
		t.Fatalf("DisableUser: %+v %v", disabledBob, err)
	}
	// Disabled user's session resolves to Unauthenticated.
	if _, err := h.grpcClient.ResolveSession(ctx, &pb.ResolveSessionRequest{Token: bobAuth.Session.Token}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for disabled user session, got %v", err)
	}

	var enabledBob pb.EnableUserResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/users/"+bobAuth.User.ID+":enable", &pb.EnableUserRequest{}, &enabledBob)
	if enabledBob.GetUser().GetStatus() != "active" {
		t.Fatalf("EnableUser: %+v", &enabledBob)
	}

	// Sessions listing and revocation.
	sessList, err := h.grpcClient.ListUserSessions(ctx, &pb.ListUserSessionsRequest{UserId: adminAuth.User.ID})
	if err != nil || len(sessList.GetSessions()) != 1 {
		t.Fatalf("ListUserSessions: %+v %v", sessList, err)
	}
	restCall(t, h.restHandler, http.MethodDelete, "/v1/sessions/"+adminAuth.Session.Session.ID, nil, &pb.RevokeSessionResponse{})
	if _, err := h.grpcClient.ResolveSession(ctx, &pb.ResolveSessionRequest{Token: adminAuth.Session.Token}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after RevokeSession, got %v", err)
	}

	// Issue two new sessions and revoke all via RevokeUserSessions.
	if _, err := h.store.CreateSession(context.Background(), adminAuth.User.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateSession(context.Background(), adminAuth.User.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	var revokedAll pb.RevokeUserSessionsResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/users/"+adminAuth.User.ID+"/sessions:revoke",
		&pb.RevokeUserSessionsRequest{}, &revokedAll)
	if revokedAll.GetRevokedCount() != 2 {
		t.Fatalf("expected revoked_count=2, got %d", revokedAll.GetRevokedCount())
	}

	// Linked identities: link, list, lookup, unlink, last-identity guard.
	var linkedResp pb.LinkIdentityResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/users/"+adminAuth.User.ID+"/identities", &pb.LinkIdentityRequest{
		Identity: &pb.ExternalIdentity{
			ProviderId:  "github",
			Subject:     "999",
			DisplayName: "Alice GH",
			Login:       "alice-gh",
		},
	}, &linkedResp)
	if linkedResp.GetIdentity().GetSubject() != "999" {
		t.Fatalf("LinkIdentity: %+v", &linkedResp)
	}

	lookupResp, err := h.grpcClient.GetUserByIdentity(ctx, &pb.GetUserByIdentityRequest{
		ProviderId: "github",
		Subject:    "999",
	})
	if err != nil || lookupResp.GetUser().GetId() != adminAuth.User.ID {
		t.Fatalf("GetUserByIdentity: %+v %v", lookupResp, err)
	}

	idList, err := h.grpcClient.ListIdentities(ctx, &pb.ListIdentitiesRequest{UserId: adminAuth.User.ID})
	if err != nil || len(idList.GetIdentities()) != 2 {
		t.Fatalf("ListIdentities: %+v %v", idList, err)
	}

	restCall(t, h.restHandler, http.MethodPost, "/v1/users/"+adminAuth.User.ID+"/identities:unlink",
		&pb.UnlinkIdentityRequest{ProviderId: "github", Subject: "999"}, &pb.UnlinkIdentityResponse{})
	if _, err := h.grpcClient.UnlinkIdentity(ctx, &pb.UnlinkIdentityRequest{
		UserId:     adminAuth.User.ID,
		ProviderId: "oidc",
		Subject:    "sub-admin",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition unlinking last identity, got %v", err)
	}

	// Revoke unused invite.
	unusedInv, err := h.grpcClient.CreateInvite(ctx, &pb.CreateInviteRequest{Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	restCall(t, h.restHandler, http.MethodDelete, "/v1/invites/"+unusedInv.GetInvite().GetId(), nil, &pb.RevokeInviteResponse{})

	// Allowlist CRUD.
	var addedAllow pb.AddAllowlistEntryResponse
	restCall(t, h.restHandler, http.MethodPost, "/v1/allowlist", &pb.AddAllowlistEntryRequest{
		ProviderId: "oidc",
		Subject:    "sub-carol",
		Issuer:     "https://idp.example.com",
		Role:       "member",
		Note:       "carol",
		CreatedBy:  adminAuth.User.ID,
	}, &addedAllow)
	if addedAllow.GetEntry().GetId() == "" || addedAllow.GetEntry().GetSubject() != "sub-carol" {
		t.Fatalf("AddAllowlistEntry: %+v", &addedAllow)
	}
	if _, err := h.grpcClient.AddAllowlistEntry(ctx, &pb.AddAllowlistEntryRequest{
		ProviderId: "oidc",
		Subject:    "sub-carol",
	}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("expected AlreadyExists for duplicate allowlist entry, got %v", err)
	}
	allowList, err := h.grpcClient.ListAllowlist(ctx, &pb.ListAllowlistRequest{})
	if err != nil || len(allowList.GetEntries()) != 1 {
		t.Fatalf("ListAllowlist: %+v %v", allowList, err)
	}
	restCall(t, h.restHandler, http.MethodDelete, "/v1/allowlist/"+addedAllow.GetEntry().GetId(), nil, &pb.RemoveAllowlistEntryResponse{})
	if _, err := h.grpcClient.RemoveAllowlistEntry(ctx, &pb.RemoveAllowlistEntryRequest{
		EntryId: addedAllow.GetEntry().GetId(),
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound removing deleted allowlist entry, got %v", err)
	}
}
