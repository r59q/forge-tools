package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-repositories/library/repositories"
	"github.com/r59q/forge-tools/forge-tools-management/library/management"
	pb "github.com/r59q/forge-tools/forge-tools-management/service/managementpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
)

const gatewayToken = "gateway-synthetic-token"

func setupWithGateway(
	t *testing.T,
	config management.Config,
	gateway forgeauth.Credentials,
) (*Server, http.Handler, pb.ManagementServiceClient) {
	t.Helper()
	s, err := New(management.New(config), forgeauth.StaticToken(operatorToken), 5*time.Second, WithGatewayToken(gateway))
	if err != nil {
		t.Fatal(err)
	}

	h, err := s.HTTP(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	l := bufconn.Listen(1 << 20)
	g := grpc.NewServer()
	pb.RegisterManagementServiceServer(g, s)
	go func() { _ = g.Serve(l) }()
	conn, err := grpc.NewClient(
		"passthrough:///management-gateway",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return l.Dial() }),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		g.Stop()
		_ = l.Close()
	})

	return s, h, pb.NewManagementServiceClient(conn)
}

func gatewayREST(h http.Handler, method, path, body, token, userID, role string, extra http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if userID != "" {
		r.Header.Set("X-Forge-User-Id", userID)
	}
	if role != "" {
		r.Header.Set("X-Forge-User-Role", role)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, vals := range extra {
		for _, v := range vals {
			r.Header.Add(k, v)
		}
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func gatewayRPCContext(token, userID, role string, extra ...string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	pairs := make([]string, 0, 6+len(extra))
	if token != "" {
		pairs = append(pairs, "authorization", "Bearer "+token)
	}
	if userID != "" {
		pairs = append(pairs, "x-forge-user-id", userID)
	}
	if role != "" {
		pairs = append(pairs, "x-forge-user-role", role)
	}
	pairs = append(pairs, extra...)

	return metadata.NewOutgoingContext(ctx, metadata.Pairs(pairs...)), cancel
}

func TestGatewayAdminRESTAndGRPC(t *testing.T) {
	m, host, _ := connector(t)
	cfg := management.Config{
		Connector:               m,
		MachineCheckoutProxyURL: "https://proxy.example.com",
		Repositories: readerFunc(func(context.Context, repositories.ListOptions) ([]repositories.Repository, error) {
			return []repositories.Repository{{
				Source: repositories.SourceInfo{ID: "src-1", Kind: forgeauth.GitHub, Host: "github.com"},
				Path:   "org/repo",
			}}, nil
		}),
	}
	_, h, client := setupWithGateway(t, cfg, forgeauth.StaticToken(gatewayToken))

	// Read endpoints via REST with gateway admin identity.
	for _, path := range []string{
		"/v1/repositories",
		"/v1/issues",
		"/v1/connections",
		"/v1/webhooks",
		"/v1/events",
		"/v1/pipelines",
	} {
		w := gatewayREST(h, http.MethodGet, path, "", gatewayToken, "admin_user-01", "admin", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s with gateway admin = %d %s", path, w.Code, w.Body)
		}
	}

	// Write connection lifecycle via REST with gateway admin identity.
	addBody := `{"forge":"gitlab","host":"` + host + `","name":"work","credential":"` + forgeToken + `"}`
	w := gatewayREST(h, http.MethodPost, "/v1/connections", addBody, gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /v1/connections = %d %s", w.Code, w.Body)
	}
	var added pb.Connection
	if err := protojson.Unmarshal(w.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	connID := added.GetId()
	if connID == "" {
		t.Fatal("expected non-empty connection id")
	}

	// Test and rotate credential via REST.
	w = gatewayREST(h, http.MethodPost, "/v1/connections/"+connID+"/test", `{}`, gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST test = %d %s", w.Code, w.Body)
	}
	rotateBody := `{"credential":"` + forgeToken + `"}`
	w = gatewayREST(h, http.MethodPost, "/v1/connections/"+connID+"/credential", rotateBody, gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST rotate = %d %s", w.Code, w.Body)
	}

	// Machine checkout PUT and DELETE via REST.
	putBody, err := json.Marshal(map[string]any{"connectionIds": []string{connID}})
	if err != nil {
		t.Fatal(err)
	}
	w = gatewayREST(h, http.MethodPut, "/v1/machine-checkouts/worker-1", string(putBody), gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT machine checkout = %d %s", w.Code, w.Body)
	}
	w = gatewayREST(h, http.MethodDelete, "/v1/machine-checkouts/worker-1", "", gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE machine checkout = %d %s", w.Code, w.Body)
	}

	// Cross-origin protection still rejects cross-site POST/PUT/DELETE even with valid gateway admin auth.
	cross := http.Header{"Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://evil.example"}}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/v1/connections", addBody},
		{http.MethodPut, "/v1/machine-checkouts/worker-1", string(putBody)},
		{http.MethodDelete, "/v1/connections/" + connID, ""},
	} {
		w := gatewayREST(h, tc.method, tc.path, tc.body, gatewayToken, "admin_user-01", "admin", cross)
		if w.Code != http.StatusForbidden {
			t.Fatalf("cross-origin %s %s = %d", tc.method, tc.path, w.Code)
		}
	}

	// Remove connection via REST.
	w = gatewayREST(h, http.MethodDelete, "/v1/connections/"+connID, "", gatewayToken, "admin_user-01", "admin", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE connection = %d %s", w.Code, w.Body)
	}

	// Direct gRPC with gateway admin identity (max 64-char user id).
	maxID := strings.Repeat("a", 64)
	ctx, cancel := gatewayRPCContext(gatewayToken, maxID, "admin")
	defer cancel()
	repos, err := client.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
	if err != nil || !repos.GetConfigured() || len(repos.GetRepositories()) != 1 {
		t.Fatalf("gRPC ListRepositories = %v, %v", repos, err)
	}
	conns, err := client.ListConnections(ctx, &pb.ListConnectionsRequest{})
	if err != nil || !conns.GetConfigured() {
		t.Fatalf("gRPC ListConnections = %v, %v", conns, err)
	}
}

func TestGatewayMemberRejected(t *testing.T) {
	var calls atomic.Int32
	cfg := management.Config{
		Repositories: readerFunc(func(context.Context, repositories.ListOptions) ([]repositories.Repository, error) {
			calls.Add(1)
			return nil, nil
		}),
	}
	_, h, client := setupWithGateway(t, cfg, forgeauth.StaticToken(gatewayToken))

	w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", gatewayToken, "member-user-1", "member", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("REST member = %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "member-user-1") {
		t.Fatalf("REST error leaked user id: %s", w.Body)
	}

	w = gatewayREST(h, http.MethodPost, "/v1/connections", `{}`, gatewayToken, "member-user-1", "member", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("REST member write = %d %s", w.Code, w.Body)
	}

	ctx, cancel := gatewayRPCContext(gatewayToken, "member-user-1", "member")
	defer cancel()
	_, err := client.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("gRPC member = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("member request reached backend")
	}
}

func TestGatewayInvalidAndDuplicateHeaders(t *testing.T) {
	var calls atomic.Int32
	cfg := management.Config{
		Repositories: readerFunc(func(context.Context, repositories.ListOptions) ([]repositories.Repository, error) {
			calls.Add(1)
			return nil, nil
		}),
	}
	_, h, client := setupWithGateway(t, cfg, forgeauth.StaticToken(gatewayToken))

	cases := []struct {
		name   string
		header http.Header
		md     []string
	}{
		{
			name:   "missing user id",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-role", "admin"},
		},
		{
			name:   "empty user id",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {""}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "", "x-forge-user-role", "admin"},
		},
		{
			name:   "too long user id",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {strings.Repeat("a", 65)}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", strings.Repeat("a", 65), "x-forge-user-role", "admin"},
		},
		{
			name:   "invalid user id characters",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"user/1"}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "user/1", "x-forge-user-role", "admin"},
		},
		{
			name:   "user id with spaces",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"user 1"}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "user 1", "x-forge-user-role", "admin"},
		},
		{
			name:   "duplicate user id",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1", "u2"}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1", "x-forge-user-id", "u2", "x-forge-user-role", "admin"},
		},
		{
			name:   "missing role",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1"},
		},
		{
			name:   "uppercase role",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"ADMIN"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1", "x-forge-user-role", "ADMIN"},
		},
		{
			name:   "unknown role",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"operator"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1", "x-forge-user-role", "operator"},
		},
		{
			name:   "duplicate role",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"admin", "admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1", "x-forge-user-role", "admin", "x-forge-user-role", "admin"},
		},
		{
			name:   "conflicting authorization headers",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken, "Bearer " + operatorToken}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "authorization", "Bearer " + operatorToken, "x-forge-user-id", "u1", "x-forge-user-role", "admin"},
		},
		{
			name:   "duplicate gateway authorization headers",
			header: http.Header{"Authorization": {"Bearer " + gatewayToken, "Bearer " + gatewayToken}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"admin"}},
			md:     []string{"authorization", "Bearer " + gatewayToken, "authorization", "Bearer " + gatewayToken, "x-forge-user-id", "u1", "x-forge-user-role", "admin"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/repositories", nil)
			for k, vals := range tc.header {
				for _, v := range vals {
					r.Header.Add(k, v)
				}
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
				t.Fatalf("REST %s = %d %s", tc.name, w.Code, w.Body)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs(tc.md...))
			_, err := client.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
			cancel()
			if c := status.Code(err); c != codes.Unauthenticated && c != codes.PermissionDenied {
				t.Fatalf("gRPC %s = %v", tc.name, err)
			}
		})
	}

	if calls.Load() != 0 {
		t.Fatal("invalid gateway request reached backend")
	}
}

func TestGatewaySpoofingAndOperatorIsolation(t *testing.T) {
	var calls atomic.Int32
	cfg := management.Config{
		Repositories: readerFunc(func(context.Context, repositories.ListOptions) ([]repositories.Repository, error) {
			calls.Add(1)
			return nil, nil
		}),
	}

	// Gateway disabled: identity headers with any non-operator bearer are rejected.
	_, disabledHTTP, disabledGRPC := setupWithGateway(t, cfg, nil)
	if w := gatewayREST(disabledHTTP, http.MethodGet, "/v1/repositories", "", gatewayToken, "u1", "admin", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled gateway accepted REST request: %d", w.Code)
	}
	ctx, cancel := gatewayRPCContext(gatewayToken, "u1", "admin")
	_, err := disabledGRPC.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
	cancel()
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("disabled gateway accepted gRPC request: %v", err)
	}

	// Gateway enabled: spoofing via Grpc-Metadata-* or missing/wrong bearer is rejected.
	_, h, client := setupWithGateway(t, cfg, forgeauth.StaticToken(gatewayToken))
	for _, tc := range []struct {
		name   string
		header http.Header
	}{
		{
			name:   "no bearer with identity",
			header: http.Header{"X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"admin"}},
		},
		{
			name:   "wrong bearer with identity",
			header: http.Header{"Authorization": {"Bearer wrong-token"}, "X-Forge-User-Id": {"u1"}, "X-Forge-User-Role": {"admin"}},
		},
		{
			name: "grpc-metadata identity spoofing",
			header: http.Header{
				"Authorization":                   {"Bearer " + gatewayToken},
				"Grpc-Metadata-X-Forge-User-Id":   {"u1"},
				"Grpc-Metadata-X-Forge-User-Role": {"admin"},
			},
		},
		{
			name: "grpc-metadata authorization spoofing",
			header: http.Header{
				"Grpc-Metadata-Authorization": {"Bearer " + gatewayToken},
				"X-Forge-User-Id":             {"u1"},
				"X-Forge-User-Role":           {"admin"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/repositories", nil)
			for k, vals := range tc.header {
				for _, v := range vals {
					r.Header.Add(k, v)
				}
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s = %d %s", tc.name, w.Code, w.Body)
			}
		})
	}

	// Grpc-Metadata-X-Forge-User-Role: admin cannot override X-Forge-User-Role: member.
	w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", gatewayToken, "u1", "member", http.Header{
		"Grpc-Metadata-X-Forge-User-Role": {"admin"},
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("grpc-metadata override = %d", w.Code)
	}

	// Web UI rejects gateway bearer + identity headers and keeps HTTP Basic auth.
	for _, path := range []string{"/", "/connections"} {
		w := gatewayREST(h, http.MethodGet, path, "", gatewayToken, "u1", "admin", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("web %s accepted gateway auth: %d", path, w.Code)
		}
	}

	if calls.Load() != 0 {
		t.Fatal("spoofed request reached backend")
	}

	// Ordinary operator bearer ignores X-Forge-User-Id / X-Forge-User-Role (even member or malformed).
	w = gatewayREST(h, http.MethodGet, "/v1/repositories", "", operatorToken, "bad/id", "member", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("operator REST with identity headers = %d %s", w.Code, w.Body)
	}
	ctx, cancel = gatewayRPCContext(operatorToken, "bad/id", "member")
	defer cancel()
	if _, err := client.ListRepositories(ctx, &pb.ListRepositoriesRequest{}); err != nil {
		t.Fatalf("operator gRPC with identity headers = %v", err)
	}

	// Web UI with HTTP Basic operator auth still works even if identity headers are present.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetBasicAuth("operator", operatorToken)
	r.Header.Set("X-Forge-User-Id", "u1")
	r.Header.Set("X-Forge-User-Role", "member")
	web := httptest.NewRecorder()
	h.ServeHTTP(web, r)
	if web.Code != http.StatusOK {
		t.Fatalf("web Basic auth = %d", web.Code)
	}
}

func TestGatewayTokenRotation(t *testing.T) {
	t.Setenv("MANAGEMENT_TEST_GATEWAY", gatewayToken)
	_, h, _ := setupWithGateway(t, management.Config{}, forgeauth.EnvToken("MANAGEMENT_TEST_GATEWAY"))

	if w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", gatewayToken, "u1", "admin", nil); w.Code != http.StatusOK {
		t.Fatalf("initial gateway token = %d", w.Code)
	}

	t.Setenv("MANAGEMENT_TEST_GATEWAY", "rotated-gateway-token")
	if w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", gatewayToken, "u1", "admin", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("accepted old gateway token: %d", w.Code)
	}
	if w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", "rotated-gateway-token", "u1", "admin", nil); w.Code != http.StatusOK {
		t.Fatalf("rejected rotated gateway token: %d", w.Code)
	}

	// Empty gateway token fails closed while operator token still works.
	t.Setenv("MANAGEMENT_TEST_GATEWAY", "")
	if w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", "rotated-gateway-token", "u1", "admin", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing gateway token failed open: %d", w.Code)
	}
	if w := gatewayREST(h, http.MethodGet, "/v1/repositories", "", operatorToken, "", "", nil); w.Code != http.StatusOK {
		t.Fatalf("operator token affected by gateway rotation: %d", w.Code)
	}
}
