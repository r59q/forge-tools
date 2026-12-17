package api_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	testChatToken     = "test-chat-bearer-token"
	testOperatorToken = "test-operator-bearer-token"
	testGatewayToken  = "test-gateway-bearer-token"
)

type apiFixture struct {
	rest     http.Handler
	chats    pb.ChatServiceClient
	machines pb.MachineServiceClient
}

func newFixture(t *testing.T, operator, gateway forgeauth.Credentials) apiFixture {
	t.Helper()
	dir := t.TempDir()
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = data.Close() })

	registry, err := machines.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })

	var opts []api.Option
	if gateway != nil {
		opts = append(opts, api.WithGatewayToken(gateway))
	}
	chatCred := forgeauth.StaticToken(testChatToken)
	chatSvc := api.NewMetadata(data, chatCred, 5*time.Second, opts...)
	machineSvc := api.NewMachines(registry, chatCred, operator, 5*time.Second, opts...)
	rest, err := api.REST(t.Context(), chatSvc, machineSvc)
	if err != nil {
		t.Fatal(err)
	}

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterChatServiceServer(srv, chatSvc)
	pb.RegisterMachineServiceServer(srv, machineSvc)
	go func() { _ = srv.Serve(lis) }()

	conn, err := grpc.NewClient(
		"passthrough:///chat-api-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		srv.Stop()
		_ = lis.Close()
	})

	return apiFixture{
		rest:     rest,
		chats:    pb.NewChatServiceClient(conn),
		machines: pb.NewMachineServiceClient(conn),
	}
}

func doREST(h http.Handler, method, path, body, bearer, userID, role string, extra http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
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

func rpcCtx(t *testing.T, bearer, userID, role string, extra ...string) context.Context {
	t.Helper()
	pairs := make([]string, 0, 6+len(extra))
	if bearer != "" {
		pairs = append(pairs, "authorization", "Bearer "+bearer)
	}
	if userID != "" {
		pairs = append(pairs, "x-forge-user-id", userID)
	}
	if role != "" {
		pairs = append(pairs, "x-forge-user-role", role)
	}
	pairs = append(pairs, extra...)
	return metadata.NewOutgoingContext(t.Context(), metadata.Pairs(pairs...))
}

func TestGatewayMetadataRESTAndGRPC(t *testing.T) {
	f := newFixture(t, forgeauth.StaticToken(testOperatorToken), forgeauth.StaticToken(testGatewayToken))

	// Admin and member gateway sessions both read and update metadata over REST and gRPC.
	for _, tc := range []struct{ id, role, chatID string }{
		{"admin_1", "admin", "chat-admin"},
		{"member_1", "member", "chat-member"},
	} {
		w := doREST(f.rest, http.MethodPatch, "/v1/chat-metadata/"+tc.chatID, `{"archived":true}`, testGatewayToken, tc.id, tc.role, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("REST PATCH (%s) = %d %s", tc.role, w.Code, w.Body)
		}
		w = doREST(f.rest, http.MethodGet, "/v1/chat-metadata", "", testGatewayToken, tc.id, tc.role, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.chatID) {
			t.Fatalf("REST GET (%s) = %d %s", tc.role, w.Code, w.Body)
		}
		ctx := rpcCtx(t, testGatewayToken, tc.id, tc.role)
		if _, err := f.chats.UpdateChatMetadata(ctx, &pb.UpdateChatMetadataRequest{
			Id:       tc.chatID + "-rpc",
			Archived: ptr(true),
		}); err != nil {
			t.Fatalf("gRPC UpdateChatMetadata (%s) = %v", tc.role, err)
		}
		list, err := f.chats.ListChatMetadata(ctx, &pb.ListChatMetadataRequest{})
		if err != nil || len(list.GetChats()) == 0 {
			t.Fatalf("gRPC ListChatMetadata (%s) = %v, %v", tc.role, list, err)
		}
	}

	// Legacy operator bearer is still rejected on metadata; legacy chat bearer still works.
	if w := doREST(f.rest, http.MethodGet, "/v1/chat-metadata", "", testOperatorToken, "admin_1", "admin", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("operator bearer metadata = %d, want 401", w.Code)
	}
	if _, err := f.chats.ListChatMetadata(rpcCtx(t, testOperatorToken, "admin_1", "admin"), &pb.ListChatMetadataRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("operator bearer gRPC metadata = %v, want Unauthenticated", err)
	}
	if w := doREST(f.rest, http.MethodGet, "/v1/chat-metadata", "", testChatToken, "", "", nil); w.Code != http.StatusOK {
		t.Fatalf("chat bearer metadata = %d, want 200", w.Code)
	}
}

func TestGatewayMachinesRESTAndGRPC(t *testing.T) {
	// Verify gateway admin works even when legacy operator token is unset.
	for _, op := range []forgeauth.Credentials{forgeauth.StaticToken(testOperatorToken), nil} {
		f := newFixture(t, op, forgeauth.StaticToken(testGatewayToken))

		// Admin CRUD over REST.
		w := doREST(f.rest, http.MethodPost, "/v1/machines", `{"name":"GW Worker"}`, testGatewayToken, "admin-1", "admin", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("REST CreateMachine admin = %d %s", w.Code, w.Body)
		}
		var enrolled pb.MachineEnrollment
		if err := protojson.Unmarshal(w.Body.Bytes(), &enrolled); err != nil || enrolled.MachineId == "" {
			t.Fatalf("unmarshal enrollment: %v %s", err, w.Body)
		}
		if w := doREST(f.rest, http.MethodGet, "/v1/machines", "", testGatewayToken, "admin-1", "admin", nil); w.Code != http.StatusOK {
			t.Fatalf("REST ListMachines admin = %d", w.Code)
		}
		if w := doREST(f.rest, http.MethodPost, "/v1/machines/"+enrolled.MachineId+"/retry", "", testGatewayToken, "admin-1", "admin", nil); w.Code != http.StatusOK {
			t.Fatalf("REST RetryMachineEnrollment admin = %d", w.Code)
		}
		if w := doREST(f.rest, http.MethodGet, "/v1/chat-machines", "", testGatewayToken, "admin-1", "admin", nil); w.Code != http.StatusOK {
			t.Fatalf("REST ListChatMachines admin = %d", w.Code)
		}

		// Member is allowed on ListChatMachines and gets 403 / PERMISSION_DENIED on machine CRUD.
		if w := doREST(f.rest, http.MethodGet, "/v1/chat-machines", "", testGatewayToken, "member-1", "member", nil); w.Code != http.StatusOK {
			t.Fatalf("REST ListChatMachines member = %d", w.Code)
		}
		spoofAdmin := http.Header{"Grpc-Metadata-X-Forge-User-Role": []string{"admin"}}
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodPost, "/v1/machines", `{"name":"Denied"}`},
			{http.MethodGet, "/v1/machines", ""},
			{http.MethodPost, "/v1/machines/" + enrolled.MachineId + "/retry", ""},
			{http.MethodDelete, "/v1/machines/" + enrolled.MachineId, ""},
		} {
			if w := doREST(f.rest, tc.method, tc.path, tc.body, testGatewayToken, "member-1", "member", spoofAdmin); w.Code != http.StatusForbidden {
				t.Fatalf("REST %s %s member = %d, want 403", tc.method, tc.path, w.Code)
			}
		}

		// gRPC admin CRUD and member PERMISSION_DENIED.
		adminCtx := rpcCtx(t, testGatewayToken, "admin-1", "admin")
		memberCtx := rpcCtx(t, testGatewayToken, "member-1", "member")
		if _, err := f.machines.ListChatMachines(memberCtx, &pb.ListChatMachinesRequest{}); err != nil {
			t.Fatalf("gRPC ListChatMachines member = %v", err)
		}
		for _, err := range []error{
			func() error {
				_, e := f.machines.CreateMachine(memberCtx, &pb.CreateMachineRequest{Name: "No"})
				return e
			}(),
			func() error { _, e := f.machines.ListMachines(memberCtx, &pb.ListMachinesRequest{}); return e }(),
			func() error {
				_, e := f.machines.RetryMachineEnrollment(memberCtx, &pb.RetryMachineEnrollmentRequest{MachineId: enrolled.MachineId})
				return e
			}(),
			func() error {
				_, e := f.machines.RevokeMachine(memberCtx, &pb.RevokeMachineRequest{MachineId: enrolled.MachineId})
				return e
			}(),
		} {
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("gRPC member machine op = %v, want PermissionDenied", err)
			}
		}
		created, err := f.machines.CreateMachine(adminCtx, &pb.CreateMachineRequest{Name: "RPC Worker"})
		if err != nil {
			t.Fatalf("gRPC CreateMachine admin = %v", err)
		}
		if _, err := f.machines.ListMachines(adminCtx, &pb.ListMachinesRequest{}); err != nil {
			t.Fatalf("gRPC ListMachines admin = %v", err)
		}
		if _, err := f.machines.RetryMachineEnrollment(adminCtx, &pb.RetryMachineEnrollmentRequest{MachineId: created.GetEnrollment().GetMachineId()}); err != nil {
			t.Fatalf("gRPC RetryMachineEnrollment admin = %v", err)
		}
		if _, err := f.machines.RevokeMachine(adminCtx, &pb.RevokeMachineRequest{MachineId: created.GetEnrollment().GetMachineId()}); err != nil {
			t.Fatalf("gRPC RevokeMachine admin = %v", err)
		}
		if w := doREST(f.rest, http.MethodDelete, "/v1/machines/"+enrolled.MachineId, "", testGatewayToken, "admin-1", "admin", nil); w.Code != http.StatusOK {
			t.Fatalf("REST RevokeMachine admin = %d", w.Code)
		}
	}
}

func TestGatewayRejectsMalformedSpoofedAndDisabledIdentity(t *testing.T) {
	enabled := newFixture(t, forgeauth.StaticToken(testOperatorToken), forgeauth.StaticToken(testGatewayToken))
	disabled := newFixture(t, forgeauth.StaticToken(testOperatorToken), nil)

	// Disabled gateway rejects gateway bearer on REST and gRPC.
	for _, path := range []string{"/v1/chat-metadata", "/v1/chat-machines", "/v1/machines"} {
		if w := doREST(disabled.rest, http.MethodGet, path, "", testGatewayToken, "admin-1", "admin", nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("disabled gateway GET %s = %d, want 401", path, w.Code)
		}
	}
	gwCtx := rpcCtx(t, testGatewayToken, "admin-1", "admin")
	if _, err := disabled.chats.ListChatMetadata(gwCtx, &pb.ListChatMetadataRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("disabled gateway gRPC metadata = %v", err)
	}
	if _, err := disabled.machines.ListMachines(gwCtx, &pb.ListMachinesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("disabled gateway gRPC machines = %v", err)
	}

	// Spoofing identity with chat bearer never elevates to operator.
	if w := doREST(enabled.rest, http.MethodGet, "/v1/machines", "", testChatToken, "admin-1", "admin", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("chat bearer with spoofed admin headers = %d, want 401", w.Code)
	}
	if _, err := enabled.machines.ListMachines(rpcCtx(t, testChatToken, "admin-1", "admin"), &pb.ListMachinesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("chat bearer gRPC with spoofed admin headers = %v", err)
	}

	// Grpc-Metadata-* headers and malformed/duplicate gateway identity headers are rejected on HTTP.
	badREST := []struct {
		name   string
		bearer string
		userID string
		role   string
		extra  http.Header
	}{
		{"missing user id", testGatewayToken, "", "admin", nil},
		{"bad user id", testGatewayToken, "bad/id", "admin", nil},
		{"missing role", testGatewayToken, "admin-1", "", nil},
		{"uppercase role", testGatewayToken, "admin-1", "ADMIN", nil},
		{"unknown role", testGatewayToken, "admin-1", "owner", nil},
		{"duplicate user id", testGatewayToken, "admin-1", "admin", http.Header{"X-Forge-User-Id": []string{"admin-2"}}},
		{"duplicate role", testGatewayToken, "admin-1", "admin", http.Header{"X-Forge-User-Role": []string{"member"}}},
		{"duplicate auth", testGatewayToken, "admin-1", "admin", http.Header{"Authorization": []string{"Bearer " + testGatewayToken}}},
		{
			"grpc-metadata identity only",
			testGatewayToken, "", "",
			http.Header{
				"Grpc-Metadata-X-Forge-User-Id":   []string{"admin-1"},
				"Grpc-Metadata-X-Forge-User-Role": []string{"admin"},
			},
		},
		{
			"grpc-metadata authorization",
			"", "admin-1", "admin",
			http.Header{"Grpc-Metadata-Authorization": []string{"Bearer " + testGatewayToken}},
		},
	}
	for _, tc := range badREST {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/v1/chat-metadata", "/v1/chat-machines", "/v1/machines"} {
				if w := doREST(enabled.rest, http.MethodGet, path, "", tc.bearer, tc.userID, tc.role, tc.extra); w.Code != http.StatusUnauthorized {
					t.Fatalf("%s GET %s = %d, want 401", tc.name, path, w.Code)
				}
			}
		})
	}

	// Malformed/duplicate gRPC metadata is rejected with Unauthenticated.
	badRPC := []context.Context{
		rpcCtx(t, testGatewayToken, "", "admin"),
		rpcCtx(t, testGatewayToken, "bad/id", "admin"),
		rpcCtx(t, testGatewayToken, "admin-1", "Admin"),
		rpcCtx(t, testGatewayToken, "admin-1", "admin", "x-forge-user-id", "admin-2"),
		rpcCtx(t, testGatewayToken, "admin-1", "admin", "x-forge-user-role", "member"),
		rpcCtx(t, testGatewayToken, "admin-1", "admin", "authorization", "Bearer "+testGatewayToken),
	}
	for _, ctx := range badRPC {
		if _, err := enabled.chats.ListChatMetadata(ctx, &pb.ListChatMetadataRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("bad gRPC metadata ListChatMetadata = %v", err)
		}
		if _, err := enabled.machines.ListMachines(ctx, &pb.ListMachinesRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("bad gRPC metadata ListMachines = %v", err)
		}
	}
}

func ptr[T any](v T) *T { return &v }
