package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestGatewaySettingsParsing(t *testing.T) {
	empty := func(string) string { return "" }

	s, err := parse(nil, empty, io.Discard)
	if err != nil || s.gatewayTokenFile != "" || s.gatewayTokenEnv != "" {
		t.Fatalf("default gateway settings: %+v %v", s, err)
	}

	s, err = parse([]string{"--gateway-token-file=/run/secrets/gw"}, empty, io.Discard)
	if err != nil || s.gatewayTokenFile != "/run/secrets/gw" || s.gatewayTokenEnv != "" {
		t.Fatalf("gateway file flag: %+v %v", s, err)
	}

	s, err = parse([]string{"--gateway-token-env=MY_CHAT_GW_TOKEN"}, empty, io.Discard)
	if err != nil || s.gatewayTokenEnv != "MY_CHAT_GW_TOKEN" || s.gatewayTokenFile != "" {
		t.Fatalf("gateway env flag: %+v %v", s, err)
	}

	fileEnv := func(k string) string {
		if k == "FORGE_CHAT_GATEWAY_TOKEN_FILE" {
			return "/env/gw"
		}
		return ""
	}
	s, err = parse(nil, fileEnv, io.Discard)
	if err != nil || s.gatewayTokenFile != "/env/gw" {
		t.Fatalf("gateway file env: %+v %v", s, err)
	}
	s, err = parse([]string{"--gateway-token-file=/flag/gw"}, fileEnv, io.Discard)
	if err != nil || s.gatewayTokenFile != "/flag/gw" {
		t.Fatalf("gateway flag precedence: %+v %v", s, err)
	}

	envVar := func(k string) string {
		if k == "FORGE_CHAT_GATEWAY_TOKEN_ENV" {
			return "CUSTOM_GW"
		}
		return ""
	}
	s, err = parse(nil, envVar, io.Discard)
	if err != nil || s.gatewayTokenEnv != "CUSTOM_GW" {
		t.Fatalf("gateway env var setting: %+v %v", s, err)
	}

	bothEnv := func(k string) string {
		switch k {
		case "FORGE_CHAT_GATEWAY_TOKEN_FILE":
			return "/env/gw"
		case "FORGE_CHAT_GATEWAY_TOKEN_ENV":
			return "CUSTOM_GW"
		default:
			return ""
		}
	}
	for _, tc := range []struct {
		name   string
		args   []string
		getenv func(string) string
	}{
		{"both flags", []string{"--gateway-token-file=/a", "--gateway-token-env=B"}, empty},
		{"both envs", nil, bothEnv},
		{"file env and env flag", []string{"--gateway-token-env=B"}, fileEnv},
		{"env env and file flag", []string{"--gateway-token-file=/a"}, envVar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parse(tc.args, tc.getenv, io.Discard); err == nil {
				t.Fatalf("%s: expected rejection", tc.name)
			}
		})
	}

	var help bytes.Buffer
	if _, err := parse([]string{"--help"}, empty, &help); !errors.Is(err, flag.ErrHelp) ||
		!strings.Contains(help.String(), "gateway-token-file") || !strings.Contains(help.String(), "gateway-token-env") {
		t.Fatal("missing gateway flags in help output")
	}
}

func TestGatewayTokenSeparation(t *testing.T) {
	chatFile := fixtureFile(t, "chat", "chat-synthetic-secret")
	agentsFile := fixtureFile(t, "agents", "agents-synthetic-secret")
	opFile := fixtureFile(t, "operator", "operator-synthetic-secret")
	delFile := fixtureFile(t, "delegation", "delegation-synthetic-secret")
	gwFile := fixtureFile(t, "gateway", "gateway-synthetic-secret")
	emptyFile := fixtureFile(t, "empty", "")
	badFile := fixtureFile(t, "bad", "bad\nsynthetic-secret")

	assetsDir := t.TempDir()
	agentsTarget, _ := url.Parse("http://127.0.0.1:8096")
	t.Setenv("TEST_CHAT_GW_COLLISION", "chat-synthetic-secret")

	base := func(t *testing.T) settings {
		t.Helper()
		return settings{
			Settings: servicekit.Settings{
				GRPCAddress: "127.0.0.1:0",
				HTTPAddress: "127.0.0.1:0",
				TokenFile:   chatFile,
				Timeout:     time.Second,
			},
			access:           delegationFiles{operator: opFile, delegation: delFile},
			assets:           assetsDir,
			data:             t.TempDir(),
			agentsTokenFile:  agentsFile,
			gatewayTokenFile: gwFile,
			agentsURL:        agentsTarget,
			streamTimeout:    time.Second,
		}
	}

	cases := []struct {
		name   string
		mutate func(*settings)
	}{
		{"empty gateway token", func(s *settings) { s.gatewayTokenFile = emptyFile }},
		{"missing gateway file", func(s *settings) { s.gatewayTokenFile = filepath.Join(t.TempDir(), "absent") }},
		{"invalid gateway token", func(s *settings) { s.gatewayTokenFile = badFile }},
		{"missing gateway env", func(s *settings) { s.gatewayTokenFile = ""; s.gatewayTokenEnv = "UNSET_GW_TEST_VAR" }},
		{"gateway collides with chat", func(s *settings) { s.gatewayTokenFile = chatFile }},
		{"gateway env collides with chat", func(s *settings) { s.gatewayTokenFile = ""; s.gatewayTokenEnv = "TEST_CHAT_GW_COLLISION" }},
		{"gateway collides with agents", func(s *settings) { s.gatewayTokenFile = agentsFile }},
		{"gateway collides with operator", func(s *settings) { s.gatewayTokenFile = opFile }},
		{"gateway collides with delegation", func(s *settings) { s.gatewayTokenFile = delFile }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := base(t)
			tc.mutate(&s)
			err := run(t.Context(), s)
			if err == nil {
				t.Fatalf("%s: expected startup error", tc.name)
			}
			if strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatalf("%s: startup error leaked secret: %v", tc.name, err)
			}
		})
	}
}

func TestGatewayServiceEndToEndAndRotation(t *testing.T) {
	const (
		gwInitial = "gateway-initial-token"
		gwRotated = "gateway-rotated-token"
		delegate  = "delegation-live-token"
	)

	var seenOp, seenSub string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+delegate {
			t.Errorf("upstream got wrong Authorization: %q", r.Header.Get("Authorization"))
		}
		seenOp = r.Header.Get("X-Forge-Operator")
		seenSub = r.Header.Get("X-Forge-Subscriber")
		if strings.Contains(r.URL.Path, "/sign-in") {
			_, _ = io.WriteString(w, `{"phase":"pending","instruction":"Approve"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"chat-1"}`)
	}))
	defer upstream.Close()
	agentsTarget, _ := url.Parse(upstream.URL)

	gwPath := filepath.Join(t.TempDir(), "gateway-token")
	if err := os.WriteFile(gwPath, []byte(gwInitial), 0o600); err != nil {
		t.Fatal(err)
	}
	s := settings{
		Settings: servicekit.Settings{
			GRPCAddress: "127.0.0.1:0",
			HTTPAddress: "127.0.0.1:0",
			TokenFile:   fixtureFile(t, "chat", "chat-live-token"),
			Timeout:     2 * time.Second,
		},
		access:           delegationFiles{delegation: fixtureFile(t, "delegate", delegate)},
		assets:           t.TempDir(),
		data:             t.TempDir(),
		agentsTokenFile:  fixtureFile(t, "agents", "agents-live-token"),
		gatewayTokenFile: gwPath,
		agentsURL:        agentsTarget,
		streamTimeout:    2 * time.Second,
	}

	ctx, cancel := context.WithCancel(t.Context())
	type addrs struct{ grpc, http net.Addr }
	readyCh := make(chan addrs, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- serve(ctx, s, func(g, h net.Addr) { readyCh <- addrs{g, h} })
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-doneCh; err != nil {
			t.Errorf("service shutdown error: %v", err)
		}
	})

	a := <-readyCh
	httpBase := "http://" + a.http.String()
	doHTTP := func(method, path, body, bearer, userID, role string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, httpBase+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-Forge-User-Id", userID)
		req.Header.Set("X-Forge-User-Role", role)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	// Built-in server starts disabled until an operator/admin enables it.
	if code := doHTTP("POST", "/v1/agents", `{"client":"codex","credentialSource":"account"}`, gwInitial, "member_1", "member"); code != http.StatusServiceUnavailable {
		t.Fatalf("member agent call before enabling built-in = %d, want 503", code)
	}
	if code := doHTTP("PUT", "/v1/machines/default", `{"name":"Built-in"}`, gwInitial, "member_1", "member"); code != http.StatusForbidden {
		t.Fatalf("member enable built-in = %d, want 403", code)
	}
	if code := doHTTP("PUT", "/v1/machines/default", `{"name":"Built-in"}`, gwInitial, "admin_1", "admin"); code != http.StatusOK {
		t.Fatalf("admin enable built-in = %d, want 200", code)
	}

	// Admin and member HTTP routes.
	if code := doHTTP("POST", "/v1/agents", `{"client":"codex","credentialSource":"account"}`, gwInitial, "member_1", "member"); code != http.StatusOK || seenOp != "" || seenSub != "member_1" {
		t.Fatalf("member agent call: code=%d op=%q sub=%q", code, seenOp, seenSub)
	}
	if code := doHTTP("POST", "/v1/clients/codex/sign-in/start", "", gwInitial, "member_1", "member"); code != http.StatusForbidden {
		t.Fatalf("member sign-in = %d, want 403", code)
	}
	if code := doHTTP("POST", "/v1/clients/codex/sign-in/start", "", gwInitial, "admin_1", "admin"); code != http.StatusOK || seenOp != "true" || seenSub != "admin_1" {
		t.Fatalf("admin sign-in: code=%d op=%q sub=%q", code, seenOp, seenSub)
	}
	if code := doHTTP("POST", "/v1/machines", `{"name":"Node"}`, gwInitial, "member_1", "member"); code != http.StatusForbidden {
		t.Fatalf("member machine create = %d, want 403", code)
	}
	if code := doHTTP("POST", "/v1/machines", `{"name":"Node"}`, gwInitial, "admin_1", "admin"); code != http.StatusOK {
		t.Fatalf("admin machine create = %d, want 200", code)
	}

	// gRPC client against the live listener.
	conn, err := grpc.NewClient(a.grpc.String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	chatClient := pb.NewChatServiceClient(conn)
	machineClient := pb.NewMachineServiceClient(conn)

	memberCtx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs(
		"authorization", "Bearer "+gwInitial, "x-forge-user-id", "member_1", "x-forge-user-role", "member",
	))
	if _, err := chatClient.ListChatMetadata(memberCtx, &pb.ListChatMetadataRequest{}); err != nil {
		t.Fatalf("gRPC member metadata = %v", err)
	}
	if _, err := machineClient.ListMachines(memberCtx, &pb.ListMachinesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("gRPC member ListMachines = %v, want PermissionDenied", err)
	}

	// Rotate the gateway token file dynamically without restarting.
	if err := os.WriteFile(gwPath, []byte(gwRotated), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := doHTTP("GET", "/v1/chat-metadata", "", gwInitial, "member_1", "member"); code != http.StatusUnauthorized {
		t.Fatalf("old gateway token after rotation = %d, want 401", code)
	}
	if code := doHTTP("GET", "/v1/chat-metadata", "", gwRotated, "member_1", "member"); code != http.StatusOK {
		t.Fatalf("rotated gateway token = %d, want 200", code)
	}
	rotatedAdminCtx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs(
		"authorization", "Bearer "+gwRotated, "x-forge-user-id", "admin_1", "x-forge-user-role", "admin",
	))
	if _, err := machineClient.ListMachines(rotatedAdminCtx, &pb.ListMachinesRequest{}); err != nil {
		t.Fatalf("gRPC rotated admin ListMachines = %v", err)
	}
}
