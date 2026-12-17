package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	agyKey         = "/v1/clients/agy/key"
	agySignIn      = "/v1/clients/agy/sign-in"
	fakeAgyMCPName = "fake-agy-mcp"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == fakeAgyMCPName {
		os.Exit(runFakeAgyMCP())
	}
	os.Exit(m.Run())
}

type agyResponse struct {
	mu                sync.Mutex
	valid             map[string]bool
	passThroughGemini bool
	next              http.RoundTripper
}

func (f *agyResponse) setValid(key string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.valid[key] = ok
}

func (f *agyResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "generativelanguage.googleapis.com" {
		return f.next.RoundTrip(req)
	}
	key := req.Header.Get("x-goog-api-key")
	f.mu.Lock()
	ok := f.valid[key]
	f.mu.Unlock()
	if ok && req.Method == http.MethodGet &&
		req.URL.RequestURI() == "/v1beta/models?pageSize=1" &&
		req.URL.Scheme == "https" && req.Header.Get("Authorization") == "" {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}
	if f.passThroughGemini && (key == "gemini-synthetic-saved" || key == "gemini-synthetic-competing-env") {
		return f.next.RoundTrip(req)
	}
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader("synthetic-private-diagnostic")),
	}, nil
}

func fakeAgy(t *testing.T, passThroughGemini bool) *agyResponse {
	t.Helper()
	rt := &agyResponse{
		valid: map[string]bool{
			"agy-synthetic-competing-env": true,
			"agy-synthetic-saved":         true,
			"agy-synthetic-replacement":   true,
		},
		passThroughGemini: passThroughGemini,
		next:              http.DefaultTransport,
	}
	actual := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = actual })
	t.Setenv("GOOGLE_API_KEY", "synthetic-competing-google-key")
	t.Setenv("AGY_ADC_AUTH", "1")
	t.Setenv("AGY_LLM_GATEWAY_URL", "http://127.0.0.1:1")
	t.Setenv("AGY_LLM_GATEWAY_API_KEY", "synthetic-competing-gateway-key")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/unselected/adc.json")
	t.Setenv("CLOUD_CODE_URL", "http://127.0.0.1:2")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:4")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:5")
	t.Setenv("MCP_TOOL_TIMEOUT", "999")
	t.Setenv("FORGE_AGENTS_GEMINI_MCP_URL", "http://127.0.0.1:9/mcp")
	t.Setenv("FORGE_AGENTS_GEMINI_MCP_TOKEN", "synthetic-competing-mcp-token")
	t.Setenv("FORGE_AGENTS_GEMINI_MCP_TIMEOUT", "999")
	return rt
}

func agyOnlyInstallation(t *testing.T, agyPath string) (installation, *agyResponse) {
	t.Helper()
	models := fakeAgy(t, false)
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "delegate")
	if err := os.WriteFile(tokenPath, []byte(delegate), 0o600); err != nil {
		t.Fatal(err)
	}
	if agyPath == "" {
		agyPath = filepath.Join(dir, "agy")
		data, err := os.ReadFile("testdata/agy-credential.sh")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(agyPath, data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FORGE_AGENTS_TOKEN", "service")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "client-credential")
	t.Setenv("ANTHROPIC_API_KEY", "competing-client")

	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() {
		log.SetOutput(previous)
		checkPublic(t, logs.String())
	})

	dataDir := filepath.Join(t.TempDir(), "agents")
	return installation{
		dataDir: dataDir,
		args: []string{
			"--data-dir=" + dataDir,
			"--delegation-token-file=" + tokenPath,
			"--clients=agy",
			"--agy-path=" + agyPath,
			// Disabled clients require no installed binary.
			"--claude-path=/nonexistent/claude",
			"--codex-path=/nonexistent/codex",
			"--gemini-path=/nonexistent/gemini",
			"--grpc-listen=127.0.0.1:0",
			"--http-listen=127.0.0.1:0",
		},
	}, models
}

func agyMixedInstallation(t *testing.T) (installation, *agyResponse) {
	t.Helper()
	e := setupInstallation(t)
	models := fakeAgy(t, true)
	dir := t.TempDir()
	agyPath := filepath.Join(dir, "agy")
	data, err := os.ReadFile("testdata/agy-credential.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyPath, data, 0o700); err != nil {
		t.Fatal(err)
	}
	e.args = append(e.args, "--clients=agy,claude,codex,gemini", "--agy-path="+agyPath)
	return e, models
}

func TestAgySelectionAndMixedListing(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		name := "alone"
		if mixed {
			name = "mixed"
		}
		t.Run(name, func(t *testing.T) {
			var e installation
			if mixed {
				e, _ = agyMixedInstallation(t)
			} else {
				e, _ = agyOnlyInstallation(t, "")
			}
			_, _, stop := e.start(t)
			e.agyCache(t, "account", "alice")
			stop()

			g, h, _ := e.start(t)
			c, _ := client(t, g)
			shared := actor{bearer: "service"}
			spoof := actor{bearer: "service", operator: true, subject: "alice"}
			subOnly := actor{bearer: delegate, subject: "alice"}
			op := actor{bearer: delegate, operator: true}
			alice := actor{bearer: delegate, operator: true, subject: "alice"}

			wantCount := 1
			if mixed {
				wantCount = 4
			}
			got := checkAgyListingParity(t, c, h, shared, "", wantCount, "environment", "needs_setup", false)
			if got.GetClient() != "agy" {
				t.Fatalf("unexpected client: %+v", got)
			}

			// Ordinary/spoofed service bearer cannot read account scope or mutate setup.
			spoof.rest(t, h, "GET", "/v1/clients?source=account", "", 403)
			spoof.rest(t, h, "POST", agyKey+"/verify", `{"key":"agy-synthetic-saved"}`, 403)
			spoof.rest(t, h, "PUT", agyKey, `{"key":"agy-synthetic-saved"}`, 403)
			spoof.rest(t, h, "DELETE", agyKey, "", 403)
			spoof.rest(t, h, "PUT", "/v1/clients/agy/source", `{"source":"environment"}`, 403)
			spoof.rest(t, h, "POST", agySignIn+"/start", "", 403)
			_, err := c.SaveKey(spoof.ctx(t), &pb.SaveKeyRequest{Client: "agy", Key: "agy-synthetic-saved"})
			wantCode(t, err, codes.PermissionDenied)

			// Verified subscriber without operator authority can list account scope but cannot mutate.
			checkAgyListingParity(t, c, h, subOnly, "account", wantCount, "", "needs_attention", false)
			subOnly.rest(t, h, "PUT", agyKey, `{"key":"agy-synthetic-saved"}`, 403)
			subOnly.rest(t, h, "POST", agySignIn+"/start", "", 403)
			subOnly.rest(t, h, "GET", agySignIn, "", 403)

			// Operator key validation: blank rejected with 400/InvalidArgument, invalid with 400/FailedPrecondition.
			_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "agy", Key: " "})
			wantCode(t, err, codes.InvalidArgument)
			_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "agy", Key: "synthetic-invalid"})
			wantCode(t, err, codes.FailedPrecondition)
			op.rest(t, h, "POST", agyKey+"/verify", `{"key":"agy-synthetic-saved"}`, 200)
			checkAgyListingParity(t, c, h, shared, "", wantCount, "environment", "needs_setup", false)
			op.rest(t, h, "PUT", agyKey, `{"key":"agy-synthetic-saved"}`, 200)
			checkAgyListingParity(t, c, h, shared, "", wantCount, "saved", "ready", false)

			// In mixed mode, saving an agy key leaves gemini's source and state independent.
			if mixed {
				r, err := c.ListClients(shared.ctx(t), &pb.ListClientsRequest{})
				wantCode(t, err, codes.OK)
				gem := clientByName(t, r.GetClients(), "gemini")
				if gem.GetSource() != "environment" || gem.GetState() != "needs_setup" || !gem.GetCanSaveKey() || gem.GetCanSignIn() {
					t.Fatalf("saving agy key altered gemini status: %+v", gem)
				}
			}

			// Native sign-in and account-bound agents are unimplemented (501/Unimplemented) even with cached OAuth.
			for _, who := range []actor{alice, {bearer: delegate, operator: true, subject: "bob"}} {
				checkAgyListingParity(t, c, h, who, "account", wantCount, "", "needs_attention", false)
				for _, action := range []string{"/start", "/cancel", "/sign-out"} {
					who.rest(t, h, "POST", agySignIn+action, "", 501)
				}
				who.rest(t, h, "GET", agySignIn, "", 501)
				_, err := c.StartSignIn(who.ctx(t), &pb.StartSignInRequest{Client: "agy"})
				wantCode(t, err, codes.Unimplemented)
				_, err = c.GetSignIn(who.ctx(t), &pb.GetSignInRequest{Client: "agy"})
				wantCode(t, err, codes.Unimplemented)
				_, err = c.CancelSignIn(who.ctx(t), &pb.CancelSignInRequest{Client: "agy"})
				wantCode(t, err, codes.Unimplemented)
				_, err = c.SignOut(who.ctx(t), &pb.SignOutRequest{Client: "agy"})
				wantCode(t, err, codes.Unimplemented)
				_, err = c.CreateAgent(who.ctx(t), &pb.CreateAgentRequest{Client: "agy", CredentialSource: "account"})
				wantCode(t, err, codes.Unimplemented)
			}
		})
	}
}

func TestAgyKeyTurnsRestartAndSourceLoss(t *testing.T) {
	e, models := agyOnlyInstallation(t, "")
	t.Setenv("GEMINI_API_KEY", "agy-synthetic-competing-env")
	g, h, stop := e.start(t)
	c, ctx := client(t, g)
	shared := actor{bearer: "service"}
	op := actor{bearer: delegate, operator: true}

	checkAgyListingParity(t, c, h, shared, "", 1, "environment", "ready", true)
	envAgent, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "agy", CredentialSource: "environment"})
	wantCode(t, err, codes.OK)
	envID := envAgent.GetAgent().GetId()
	checkAgyTurn(t, c, shared, e, envID, "environment", 1)

	op.rest(t, h, "POST", agyKey+"/verify", `{"key":"agy-synthetic-saved"}`, 200)
	checkAgyListingParity(t, c, h, shared, "", 1, "environment", "ready", true)
	op.rest(t, h, "PUT", agyKey, `{"key":"agy-synthetic-saved"}`, 200)
	_, err = c.SaveKey(op.ctx(t), &pb.SaveKeyRequest{Client: "agy", Key: "synthetic-invalid"})
	wantCode(t, err, codes.FailedPrecondition)

	savedAgent, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "agy"})
	wantCode(t, err, codes.OK)
	if savedAgent.GetAgent().GetCredentialSource() != "saved" {
		t.Fatalf("default source = %q, want saved", savedAgent.GetAgent().GetCredentialSource())
	}
	savedID := savedAgent.GetAgent().GetId()
	checkAgyTurn(t, c, shared, e, savedID, "saved", 1)

	// Plant competing OAuth cache files and tampered settings before restart.
	e.agyCache(t, "session", savedID)
	stop()

	// Restart on the same data directory and resume both agents.
	g, h, _ = e.start(t)
	c, _ = client(t, g)
	checkAgyListingParity(t, c, h, shared, "", 1, "saved", "ready", true)
	checkAgyTurn(t, c, shared, e, savedID, "saved", 2)
	checkAgyTurn(t, c, shared, e, envID, "environment", 2)

	// Replace saved key and confirm resumed turn uses replacement key.
	op.rest(t, h, "PUT", agyKey, `{"key":"agy-synthetic-replacement"}`, 200)
	checkAgyTurn(t, c, shared, e, savedID, "replacement", 3)

	// Revoking the active saved key reports needs_attention and blocks launch with no fallback.
	models.setValid("agy-synthetic-replacement", false)
	checkAgyListingParity(t, c, h, shared, "", 1, "saved", "needs_attention", true)
	assertAgyTurnFailsWithoutLaunch(t, c, shared, savedID)

	// Removing the saved key reports needs_setup and never falls back to deployment key.
	op.rest(t, h, "DELETE", agyKey, "", 200)
	checkAgyListingParity(t, c, h, shared, "", 1, "saved", "needs_setup", true)
	assertAgyTurnFailsWithoutLaunch(t, c, shared, savedID)

	// Loss of deployment key: env-bound agent fails with no fallback, source switch reports needs_setup.
	op.rest(t, h, "PUT", "/v1/clients/agy/source", `{"source":"environment"}`, 200)
	t.Setenv("GEMINI_API_KEY", "")
	checkAgyListingParity(t, c, h, shared, "", 1, "environment", "needs_setup", false)
	assertAgyTurnFailsWithoutLaunch(t, c, shared, envID)

	// Rejected deployment key reports needs_attention and never leaks diagnostics.
	t.Setenv("GEMINI_API_KEY", "synthetic-invalid")
	checkAgyListingParity(t, c, h, shared, "", 1, "environment", "needs_attention", true)
	assertAgyTurnFailsWithoutLaunch(t, c, shared, envID)
}

func TestAgyScopedMCPToolsReachInvocation(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), fakeAgyMCPName)
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	e, _ := agyOnlyInstallation(t, link)
	t.Setenv("GEMINI_API_KEY", "agy-synthetic-competing-env")
	g, _, _ := e.start(t)
	c, ctx := client(t, g)

	// agy rejects Policy.Ask because it cannot pause for permission prompts headlessly.
	_, err = c.CreateAgent(ctx, &pb.CreateAgentRequest{
		Client: "agy",
		Policy: &pb.Policy{Mode: "edit", Ask: true},
	})
	wantCode(t, err, codes.InvalidArgument)

	created, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{
		Client: "agy",
		Policy: &pb.Policy{Mode: "edit"},
	})
	wantCode(t, err, codes.OK)
	id := created.GetAgent().GetId()

	if _, err := c.SendMessage(ctx, &pb.SendMessageRequest{Id: id, Text: "ask"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, err := c.GetAgent(ctx, &pb.GetAgentRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		if r.GetAgent().GetState() == "waiting_input" {
			break
		}
		if r.GetAgent().GetState() == "idle" || time.Now().After(deadline) {
			t.Fatalf("expected waiting_input, got %+v", r.GetAgent())
		}
		time.Sleep(10 * time.Millisecond)
	}

	page, err := c.ListEvents(ctx, &pb.ListEventsRequest{Id: id})
	wantCode(t, err, codes.OK)
	var reqID string
	for _, ev := range page.GetEvents() {
		if ev.GetKind() == "input_request" && ev.GetRequestKind() == "question" && ev.GetText() == "Deploy target?" {
			reqID = ev.GetRequestId()
		}
	}
	if reqID == "" {
		t.Fatalf("missing ask_user input_request in %+v", page.GetEvents())
	}
	if _, err := c.AnswerInput(ctx, &pb.AnswerInputRequest{Id: id, RequestId: reqID, Text: "production"}); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(10 * time.Second)
	var done *pb.Agent
	for {
		r, err := c.GetAgent(ctx, &pb.GetAgentRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		if r.GetAgent().GetState() == "idle" {
			done = r.GetAgent()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("agent did not finish: %+v", r.GetAgent())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done.GetError() != "" || done.GetSession() != "mcp-conv-1" {
		t.Fatalf("unexpected finished agent: %+v", done)
	}
	page, err = c.ListEvents(ctx, &pb.ListEventsRequest{Id: id})
	wantCode(t, err, codes.OK)
	data, err := json.Marshal(page.GetEvents())
	if err != nil || !strings.Contains(string(data), "answered:production approve:unknown-tool") {
		t.Fatalf("scoped MCP turn events = %s (%v)", data, err)
	}
	checkPublic(t, string(data))
}

func checkAgyListingParity(
	t *testing.T,
	c pb.AgentsServiceClient,
	httpAddr string,
	who actor,
	scope string,
	wantCount int,
	wantSource, wantState string,
	wantDeploy bool,
) *pb.ClientStatus {
	t.Helper()
	grpcResp, err := c.ListClients(who.ctx(t), &pb.ListClientsRequest{Source: scope})
	wantCode(t, err, codes.OK)

	path := "/v1/clients"
	if scope != "" {
		path += "?source=" + scope
	}
	raw := who.rest(t, httpAddr, "GET", path, "", 200)
	var restResp pb.ListClientsResponse
	if err := protojson.Unmarshal([]byte(raw), &restResp); err != nil {
		t.Fatalf("unmarshal REST ListClients: %v", err)
	}
	if !proto.Equal(grpcResp, &restResp) {
		t.Fatalf("REST and gRPC ListClients disagree:\ngRPC: %+v\nREST: %+v", grpcResp, &restResp)
	}
	if len(grpcResp.GetClients()) != wantCount {
		t.Fatalf("client count = %d, want %d (%+v)", len(grpcResp.GetClients()), wantCount, grpcResp.GetClients())
	}
	got := clientByName(t, grpcResp.GetClients(), "agy")
	if got.GetSource() != wantSource || got.GetState() != wantState ||
		got.GetDeploymentKey() != wantDeploy || !got.GetCanSaveKey() || got.GetCanSignIn() {
		t.Fatalf("unexpected agy status: got %+v, want source=%q state=%q deploy=%v canSaveKey=true canSignIn=false",
			got, wantSource, wantState, wantDeploy)
	}
	return got
}

func clientByName(t *testing.T, list []*pb.ClientStatus, name string) *pb.ClientStatus {
	t.Helper()
	for _, c := range list {
		if c.GetClient() == name {
			return c
		}
	}
	t.Fatalf("client %q not found in %+v", name, list)
	return nil
}

func (e installation) agySessionHome(id string) string {
	return filepath.Join(
		e.dataDir, "credentials",
		fmt.Sprintf("%x", sha256.Sum256([]byte("agy"))),
		fmt.Sprintf("session-%x", sha256.Sum256([]byte(id))),
	)
}

func (e installation) agyCache(t *testing.T, kind, id string) {
	t.Helper()
	dir := filepath.Join(
		e.dataDir, "credentials",
		fmt.Sprintf("%x", sha256.Sum256([]byte("agy"))),
		fmt.Sprintf("%s-%x", kind, sha256.Sum256([]byte(id))),
		".gemini", "antigravity-cli",
	)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"settings.json":                           `{"modelProvider":""}`,
		"antigravity-oauth-token":                 `{"token":{"access_token":"synthetic-native-secret"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified":         `{"token":{"access_token":"synthetic-native-refresh"},"auth_method":"consumer"}`,
		"antigravity-oauth-token-unified-session": "1",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkAgyTurn(t *testing.T, c pb.AgentsServiceClient, who actor, e installation, id, label string, wantTurns int32) {
	t.Helper()
	ctx := who.ctx(t)
	a := turn(t, c, ctx, id, "hello")
	if a.GetSession() != "selected" || a.GetError() != "" || a.GetTurns() != wantTurns {
		t.Fatalf("agy turn failed: %+v", a)
	}
	raw, err := c.GetTurnOutput(ctx, &pb.GetTurnOutputRequest{Id: id, Turn: a.GetTurns()})
	wantCode(t, err, codes.OK)
	output := string(raw.GetOutput().GetStderr()) + string(raw.GetOutput().GetStdout())
	checkPublic(t, output)
	home := e.agySessionHome(id)
	if strings.Contains(output, home) {
		t.Fatalf("turn output leaked private session home %q", home)
	}
	page, err := c.ListEvents(ctx, &pb.ListEventsRequest{Id: id})
	wantCode(t, err, codes.OK)
	data, err := json.Marshal(page.GetEvents())
	if err != nil || !strings.Contains(string(data), label+" [redacted] [redacted]") {
		t.Fatalf("agy turn did not record redacted %q response: %s (%v)", label, data, err)
	}
	checkPublic(t, string(data))
	if strings.Contains(string(data), home) {
		t.Fatalf("transcript leaked private session home %q", home)
	}
}

func assertAgyTurnFailsWithoutLaunch(t *testing.T, c pb.AgentsServiceClient, who actor, id string) {
	t.Helper()
	ctx := who.ctx(t)
	a := turn(t, c, ctx, id, "continue")
	if a.GetError() == "" {
		t.Fatal("agy fell back from its unusable key")
	}
	checkPublic(t, a.GetError())
	_, err := c.GetTurnOutput(ctx, &pb.GetTurnOutputRequest{Id: id, Turn: a.GetTurns()})
	wantCode(t, err, codes.NotFound)
}

func runFakeAgyMCP() int {
	_, _ = io.ReadAll(os.Stdin)
	var runDir, runSettings string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--add-dir":
			if i+1 < len(args) {
				runDir = args[i+1]
				i++
			}
		case "--settings":
			if i+1 < len(args) {
				runSettings = args[i+1]
				i++
			}
		}
	}
	if runDir == "" || runSettings == "" {
		fmt.Fprintln(os.Stderr, "missing --add-dir or --settings")
		return 2
	}
	var cfg struct {
		MCPServers map[string]struct {
			ServerURL    string            `json:"serverUrl"`
			Headers      map[string]string `json:"headers"`
			EnabledTools []string          `json:"enabledTools"`
		} `json:"mcpServers"`
	}
	raw, err := os.ReadFile(filepath.Join(runDir, ".agents", "mcp_config.json"))
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		fmt.Fprintln(os.Stderr, "invalid mcp_config.json")
		return 3
	}
	srv, ok := cfg.MCPServers["forge-agents"]
	if !ok || srv.ServerURL == "" || srv.Headers["Authorization"] == "" {
		fmt.Fprintln(os.Stderr, "missing forge-agents MCP server")
		return 4
	}
	wantTools := []string{"ask_user", "spawn_agent", "list_agents", "send_message", "wait_agents", "stop_agent"}
	if !slices.Equal(srv.EnabledTools, wantTools) {
		fmt.Fprintf(os.Stderr, "unexpected enabledTools: %v\n", srv.EnabledTools)
		return 5
	}
	answer, isErr := callMCPTool(srv.ServerURL, srv.Headers["Authorization"], "ask_user", map[string]any{"question": "Deploy target?"})
	if isErr {
		fmt.Fprintf(os.Stderr, "ask_user failed: %s\n", answer)
		return 6
	}
	approveRes, approveErr := callMCPTool(srv.ServerURL, srv.Headers["Authorization"], "approve", map[string]any{"tool_name": "run_command"})
	approveTag := "allowed"
	if approveErr && strings.Contains(approveRes, "unknown tool") {
		approveTag = "unknown-tool"
	}
	text := fmt.Sprintf("answered:%s approve:%s", answer, approveTag)
	fmt.Println(`{"event":"init","conversation_id":"mcp-conv-1"}`)
	step, _ := json.Marshal(map[string]any{
		"event": "step_update",
		"step_update": map[string]any{
			"conversation_id": "mcp-conv-1",
			"step_index":      1,
			"state":           "DONE",
			"step_type":       "agent_response",
			"text_delta":      text,
		},
	})
	fmt.Println(string(step))
	res, _ := json.Marshal(map[string]any{
		"event": "result",
		"result": map[string]any{
			"conversation_id": "mcp-conv-1",
			"status":          "SUCCESS",
			"response":        text,
			"num_turns":       1,
		},
	})
	fmt.Println(string(res))
	return 0
}

func callMCPTool(url, auth, name string, args map[string]any) (string, bool) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err.Error(), true
	}
	req.Header.Set("Authorization", auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error(), true
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return resp.Status, true
	}
	if out.Error != nil {
		return out.Error.Message, true
	}
	if len(out.Result.Content) == 0 {
		return "", out.Result.IsError
	}
	return out.Result.Content[0].Text, out.Result.IsError
}
