package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-repositories/library/repositories"
	pb "github.com/r59q/forge-tools/forge-tools-management/service/managementpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestGatewaySettings(t *testing.T) {
	empty := func(string) string { return "" }

	s, err := parse(nil, empty, io.Discard)
	if err != nil || s.gatewayTokenFile != "" || s.gatewayTokenEnv != "" {
		t.Fatalf("default gateway settings: %+v %v", s, err)
	}

	s, err = parse([]string{"--gateway-token-file=/run/secrets/gw"}, empty, io.Discard)
	if err != nil || s.gatewayTokenFile != "/run/secrets/gw" || s.gatewayTokenEnv != "" {
		t.Fatalf("gateway file flag: %+v %v", s, err)
	}

	s, err = parse([]string{"--gateway-token-env=MY_GW_TOKEN"}, empty, io.Discard)
	if err != nil || s.gatewayTokenEnv != "MY_GW_TOKEN" || s.gatewayTokenFile != "" {
		t.Fatalf("gateway env flag: %+v %v", s, err)
	}

	envMap := map[string]string{"FORGE_MANAGEMENT_GATEWAY_TOKEN_FILE": "/env/gw"}
	getenv := func(k string) string { return envMap[k] }
	s, err = parse(nil, getenv, io.Discard)
	if err != nil || s.gatewayTokenFile != "/env/gw" {
		t.Fatalf("gateway file env: %+v %v", s, err)
	}
	s, err = parse([]string{"--gateway-token-file=/flag/gw"}, getenv, io.Discard)
	if err != nil || s.gatewayTokenFile != "/flag/gw" {
		t.Fatalf("gateway flag precedence: %+v %v", s, err)
	}

	// Reject configuring both sources via flags, env, or mixed.
	if _, err := parse([]string{"--gateway-token-file=/a", "--gateway-token-env=B"}, empty, io.Discard); err == nil {
		t.Fatal("accepted both gateway token flags")
	}
	if _, err := parse([]string{"--gateway-token-env=B"}, getenv, io.Discard); err == nil {
		t.Fatal("accepted mixed gateway token file env and env flag")
	}

	var help bytes.Buffer
	if _, err := parse([]string{"--help"}, empty, &help); !errors.Is(err, flag.ErrHelp) ||
		!strings.Contains(help.String(), "gateway-token-file") || !strings.Contains(help.String(), "gateway-token-env") {
		t.Fatal("missing gateway flags in help output")
	}
}

func TestGatewayTokenSeparation(t *testing.T) {
	opToken := "operator-synthetic-token-1234567890"
	gwToken := "gateway-synthetic-token-12345678901"
	adminToken := "admin-synthetic-token-1234567890123"

	opFile := writeToken(t, opToken)
	gwFile := writeToken(t, gwToken)
	adminFile := writeToken(t, adminToken)
	badFile := writeToken(t, "bad secret\nvalue")
	emptyFile := writeToken(t, "")

	base := settings{
		grpcAddress:      "127.0.0.1:0",
		httpAddress:      "127.0.0.1:0",
		tokenFile:        opFile,
		gatewayTokenFile: gwFile,
		timeout:          time.Second,
	}

	cases := []struct {
		name   string
		mutate func(*settings)
	}{
		{
			name:   "empty gateway token",
			mutate: func(s *settings) { s.gatewayTokenFile = emptyFile },
		},
		{
			name:   "invalid gateway token",
			mutate: func(s *settings) { s.gatewayTokenFile = badFile },
		},
		{
			name:   "gateway equals operator",
			mutate: func(s *settings) { s.gatewayTokenFile = opFile },
		},
		{
			name: "gateway equals repositories backend",
			mutate: func(s *settings) {
				s.repositoriesAddress = "127.0.0.1:1"
				s.repositoriesTokenFile = gwFile
			},
		},
		{
			name: "gateway equals issues backend",
			mutate: func(s *settings) {
				s.issuesAddress = "127.0.0.1:1"
				s.issuesTokenFile = gwFile
			},
		},
		{
			name: "gateway equals actions backend",
			mutate: func(s *settings) {
				s.actionsAddress = "127.0.0.1:1"
				s.actionsTokenFile = gwFile
			},
		},
		{
			name: "gateway equals reactor backend",
			mutate: func(s *settings) {
				s.reactorAddress = "127.0.0.1:1"
				s.reactorTokenFile = gwFile
			},
		},
		{
			name: "gateway equals connector admin",
			mutate: func(s *settings) {
				s.connectorAddress = "127.0.0.1:1"
				s.connectorTokenFile = gwFile
			},
		},
		{
			name: "gateway equals connector client token",
			mutate: func(s *settings) {
				s.connectorAddress = "127.0.0.1:1"
				s.connectorTokenFile = adminFile
				s.clients = []serviceClient{{name: "forge-connector-proxy", file: gwFile}}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := base
			tc.mutate(&s)
			err := run(context.Background(), s, nil)
			if err == nil {
				t.Fatalf("%s: expected startup failure", tc.name)
			}
			if strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "secret") {
				t.Fatalf("%s: error leaked token value: %v", tc.name, err)
			}
		})
	}

	// Rotated collision between backend token and gateway token must fail before RPC.
	backendFile := writeToken(t, "backend-synthetic-token-1234567890")
	op := forgeauth.FileToken(opFile)
	gw := forgeauth.FileToken(gwFile)
	reader, closeReader, err := (settings{
		repositoriesAddress:   "127.0.0.1:1",
		repositoriesTokenFile: backendFile,
	}).repositoryReader(context.Background(), op, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReader()

	if err := os.WriteFile(backendFile, []byte(gwToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.List(context.Background(), repositories.ListOptions{}); err == nil {
		t.Fatal("rotation allowed shared gateway/backend credential")
	}
}

func TestGatewayEndToEndAndRotation(t *testing.T) {
	opFile := writeToken(t, "operator-synthetic")
	gwFile := writeToken(t, "gateway-synthetic-1")

	addresses := startManagement(t, settings{
		grpcAddress:      "127.0.0.1:0",
		httpAddress:      "127.0.0.1:0",
		tokenFile:        opFile,
		gatewayTokenFile: gwFile,
		timeout:          5 * time.Second,
	})

	doREST := func(token, userID, role string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://"+addresses[1].String()+"/v1/repositories", nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if userID != "" {
			req.Header.Set("X-Forge-User-Id", userID)
		}
		if role != "" {
			req.Header.Set("X-Forge-User-Role", role)
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)

		return resp.StatusCode
	}

	if code := doREST("gateway-synthetic-1", "alice_1", "admin"); code != http.StatusOK {
		t.Fatalf("REST gateway admin = %d", code)
	}
	if code := doREST("gateway-synthetic-1", "bob_1", "member"); code != http.StatusForbidden {
		t.Fatalf("REST gateway member = %d", code)
	}
	if code := doREST("operator-synthetic", "", ""); code != http.StatusOK {
		t.Fatalf("REST operator = %d", code)
	}
	if code, _ := httpGet(t, addresses[1], "/", true); code != http.StatusOK {
		t.Fatalf("web Basic = %d", code)
	}

	// Direct gRPC with gateway admin and member.
	conn, err := grpc.NewClient(addresses[0].String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	client := pb.NewManagementServiceClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	adminCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"authorization", "Bearer gateway-synthetic-1",
		"x-forge-user-id", "alice_1",
		"x-forge-user-role", "admin",
	))
	if _, err := client.ListRepositories(adminCtx, &pb.ListRepositoriesRequest{}); err != nil {
		cancel()
		t.Fatalf("gRPC gateway admin = %v", err)
	}
	memberCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"authorization", "Bearer gateway-synthetic-1",
		"x-forge-user-id", "bob_1",
		"x-forge-user-role", "member",
	))
	if _, err := client.ListRepositories(memberCtx, &pb.ListRepositoriesRequest{}); status.Code(err) != codes.PermissionDenied {
		cancel()
		t.Fatalf("gRPC gateway member = %v", err)
	}
	cancel()

	// Rotate gateway token file without restart.
	if err := os.WriteFile(gwFile, []byte("gateway-synthetic-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := doREST("gateway-synthetic-1", "alice_1", "admin"); code != http.StatusUnauthorized {
		t.Fatalf("old gateway token after rotation = %d", code)
	}
	if code := doREST("gateway-synthetic-2", "alice_1", "admin"); code != http.StatusOK {
		t.Fatalf("new gateway token after rotation = %d", code)
	}
}
