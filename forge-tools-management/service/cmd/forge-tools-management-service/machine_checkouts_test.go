package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	brokerpb "github.com/r59q/forge-tools/forge-connector/library/brokerpb"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	pb "github.com/r59q/forge-tools/forge-tools-management/service/managementpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	testProxyURL = "https://proxy.example.test"
	operator     = "operator-synthetic"
)

func TestMachineCheckoutProvisioning(t *testing.T) {
	m, address, forgeURL := startBroker(t, 0)
	ctx := t.Context()
	f, err := m.RegisterForge(ctx, broker.Forge{Kind: forgeauth.GitHub, BaseURL: forgeURL + "/api/v3"})
	if err != nil {
		t.Fatal(err)
	}
	first := addCheckoutConnection(t, m, f.ID, "first")
	second := addCheckoutConnection(t, m, f.ID, "second")
	handler := startCheckoutProvisioner(t, address)
	body, err := json.Marshal(map[string][]broker.ID{"connectionIds": {first, first}})
	if err != nil {
		t.Fatal(err)
	}
	const one = "/v1/machine-checkouts/worker-one"
	const two = "/v1/machine-checkouts/worker-two"
	machineCheckoutRequest(t, handler, http.MethodPut, one, "", string(body), http.StatusUnauthorized)
	machineCheckoutRequest(t, handler, http.MethodPut, one, operator, "{}", http.StatusBadRequest)
	machineCheckoutRequest(t, handler, http.MethodPut, one, operator, `{"connectionIds":["unknown"]}`, http.StatusNotFound)
	a := provisionCheckout(t, handler, one, string(body))
	b := provisionCheckout(t, handler, two, string(body))
	if a == b {
		t.Fatal("machine tokens must be independent")
	}
	assertCheckoutScope(t, m, a, first, second)
	assertCheckoutScope(t, m, b, first, second)
	assertBrokerPermissions(t, address, a, first)

	machineCheckoutRequest(t, handler, http.MethodDelete, one, a, "", http.StatusUnauthorized)
	replaced := provisionCheckout(t, handler, one, string(body))
	assertCheckoutDenied(t, m, a)
	assertCheckoutScope(t, m, replaced, first, second)
	for range 2 {
		machineCheckoutRequest(t, handler, http.MethodDelete, one, operator, "", http.StatusOK)
	}
	assertCheckoutDenied(t, m, replaced)
	assertCheckoutScope(t, m, b, first, second)
}

func startCheckoutProvisioner(t *testing.T, address string) string {
	t.Helper()
	t.Setenv("MANAGEMENT_TEST_ADMIN", "admin-synthetic")
	s, err := parse([]string{
		"--token-file=" + writeToken(t, operator),
		"--http-listen=127.0.0.1:0", "--grpc-listen=127.0.0.1:0",
		"--connector-address=" + address, "--connector-insecure=true", "--connector-admin-token-env=MANAGEMENT_TEST_ADMIN",
		"--machine-checkout-proxy-url=" + testProxyURL + "/",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + startManagement(t, s)[1].String()
}

func addCheckoutConnection(t *testing.T, m *broker.Manager, forgeID broker.ID, name string) broker.ID {
	t.Helper()
	conn, err := m.CreateConnection(t.Context(), forgeID, name, "forge-synthetic")
	if err != nil {
		t.Fatal(err)
	}
	return conn.ID
}

func provisionCheckout(t *testing.T, base, path, body string) string {
	t.Helper()
	raw := machineCheckoutRequest(t, base, http.MethodPut, path, operator, body, http.StatusOK)
	var grant pb.ProvisionMachineCheckoutResponse
	if err := protojson.Unmarshal(raw, &grant); err != nil || grant.GetProxyUrl() != testProxyURL || grant.GetToken() == "" {
		t.Fatal("invalid machine checkout response")
	}
	return grant.GetToken()
}

func machineCheckoutRequest(t *testing.T, base, method, path, token, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s status = %d, want %d with no-store", method, path, res.StatusCode, want)
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertCheckoutScope(t *testing.T, m *broker.Manager, token string, allowed, denied broker.ID) {
	t.Helper()
	grant, err := m.VerifyClient(t.Context(), forgeauth.StaticToken(token), allowed)
	if err != nil || !grant.CheckoutOnly || grant.AllConnections || grant.CanIssueTokens || len(grant.Connections) != 1 {
		t.Fatalf("unexpected grant scope: %v", err)
	}
	if _, err := m.VerifyClient(t.Context(), forgeauth.StaticToken(token), denied); !errors.Is(err, broker.ErrForbidden) {
		t.Fatalf("out-of-scope grant: %v", err)
	}
}

func assertCheckoutDenied(t *testing.T, m *broker.Manager, token string) {
	t.Helper()
	if _, err := m.ClientConnections(t.Context(), forgeauth.StaticToken(token)); !errors.Is(err, broker.ErrUnauthorized) {
		t.Fatalf("withdrawn grant: %v", err)
	}
}

func assertBrokerPermissions(t *testing.T, address, token string, id broker.ID) {
	t.Helper()
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := brokerpb.NewBrokerServiceClient(conn)
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+token)
	req := &brokerpb.VerifyClientRequest{ConnectionId: string(id)}
	if _, err := client.VerifyClient(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("general proxy access: %v", err)
	}
	req.GitFetch = true
	if _, err := client.VerifyClient(ctx, req); err != nil {
		t.Fatalf("fetch verification: %v", err)
	}
	if _, err := client.IssueToken(ctx, &brokerpb.IssueTokenRequest{ConnectionId: string(id)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("forge token issuance: %v", err)
	}
	if _, err := client.ListClients(ctx, &brokerpb.ListClientsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("broker administration: %v", err)
	}
}
