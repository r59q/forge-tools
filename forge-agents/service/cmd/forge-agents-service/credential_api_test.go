package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("got %s, want %s", status.Code(err), code)
	}
	if err != nil {
		checkPublic(t, err.Error())
	}
}

func expectProgress(t *testing.T, data, phase string) {
	t.Helper()
	var progress pb.SignInProgress
	if err := protojson.Unmarshal([]byte(data), &progress); err != nil || progress.GetPhase() != phase {
		t.Fatalf("want phase %s, received %s", phase, data)
	}
	if phase == "pending" && progress.GetInstruction() == "" || phase != "pending" && progress.Instruction != nil {
		t.Fatalf("unexpected instruction for %s", phase)
	}
}

func waitSignIn(t *testing.T, who actor, addr, path, phase string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data := who.rest(t, addr, "GET", path, "", 200)
		var progress pb.SignInProgress
		if err := protojson.Unmarshal([]byte(data), &progress); err != nil {
			t.Fatal("invalid progress")
		}
		if progress.GetPhase() != "pending" || time.Now().After(deadline) {
			expectProgress(t, data, phase)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClientSetup(t *testing.T) {
	e := setupInstallation(t)
	g, h, _ := e.start(t)
	c, ordinary := client(t, g)
	op := actor{bearer: delegate, operator: true}
	alice := actor{bearer: delegate, operator: true, subject: "alice"}
	spoof := actor{bearer: "service", operator: true, subject: "alice"}
	const key = "/v1/clients/codex/key"
	const login = "/v1/clients/codex/sign-in"

	list := spoof.rest(t, h, "GET", "/v1/clients", "", 200)
	var clients pb.ListClientsResponse
	if err := protojson.Unmarshal([]byte(list), &clients); err != nil || len(clients.GetClients()) != 3 {
		t.Fatal("invalid client listing", err)
	}
	codex, gemini := clients.GetClients()[1], clients.GetClients()[2]
	if codex.GetClient() != "codex" || codex.GetState() != "ready" || !codex.GetDeploymentKey() || !codex.GetCanSaveKey() || !codex.GetCanSignIn() ||
		gemini.GetState() != "needs_setup" || gemini.GetCanSaveKey() || gemini.GetCanSignIn() {
		t.Fatal(clients.GetClients())
	}
	spoof.rest(t, h, "GET", "/v1/clients?source=account", "", 403)
	spoof.rest(t, h, "PUT", key, `{"key":"codex-synthetic-saved"}`, 403)
	op.rest(t, h, "POST", login+"/start", "", 403)
	actor{bearer: delegate, subject: "alice"}.rest(t, h, "GET", login, "", 403)
	claims := metadata.AppendToOutgoingContext(ordinary, "x-forge-operator", "true", "x-forge-subscriber", "alice")
	_, err := c.SaveKey(claims, &pb.SaveKeyRequest{Client: "codex", Key: "codex-synthetic-saved"})
	wantCode(t, err, codes.PermissionDenied)
	_, err = c.StartSignIn(metadata.AppendToOutgoingContext(alice.ctx(t), "x-forge-subscriber", "bob"), &pb.StartSignInRequest{Client: "codex"})
	wantCode(t, err, codes.PermissionDenied)

	_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "codex"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "gemini", Key: "synthetic-invalid"})
	wantCode(t, err, codes.Unimplemented)
	op.rest(t, h, "POST", key+"/verify", `{"key":"codex-synthetic-saved"}`, 200)
	op.rest(t, h, "PUT", key, `{"key":"codex-synthetic-saved"}`, 200)
	_, err = c.SaveKey(op.ctx(t), &pb.SaveKeyRequest{Client: "codex", Key: "synthetic-invalid"})
	wantCode(t, err, codes.FailedPrecondition)
	_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "claude", Key: "codex-synthetic-saved"})
	wantCode(t, err, codes.FailedPrecondition)
	_, err = c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "claude", Key: "claude-synthetic-saved"})
	wantCode(t, err, codes.OK)

	pending := alice.rest(t, h, "POST", login+"/start", "", 200)
	expectProgress(t, pending, "pending")
	if !strings.Contains(pending, "https://auth.openai.com/codex/device") || !strings.Contains(pending, "ABCD-EFGH") {
		t.Fatal("missing verified device instructions")
	}
	other := actor{bearer: delegate, operator: true, subject: "bob"}
	expectProgress(t, other.rest(t, h, "GET", login, "", 200), "denied")
	if list := alice.rest(t, h, "GET", "/v1/clients?source=account", "", 200); strings.Contains(list, "ABCD-EFGH") {
		t.Fatal("account listing disclosed the device code")
	}
	expectProgress(t, alice.rest(t, h, "POST", login+"/cancel", "", 200), "cancelled")
	expectProgress(t, alice.rest(t, h, "GET", login, "", 200), "cancelled")
	expectProgress(t, alice.rest(t, h, "POST", "/v1/clients/claude/sign-in/start", "", 200), "pending")
	expired, err := c.GetSignIn(alice.ctx(t), &pb.GetSignInRequest{Client: "claude"})
	if err != nil || expired.GetProgress().GetPhase() != "expired" || expired.GetProgress().Instruction != nil {
		t.Fatal("expected expired flow without an instruction")
	}
	expectProgress(t, alice.rest(t, h, "POST", login+"/sign-out", "", 200), "cancelled")
	op.rest(t, h, "DELETE", key, "", 200)
	r, err := c.ListClients(ordinary, &pb.ListClientsRequest{})
	if err != nil || r.GetClients()[1].GetState() != "needs_setup" || r.GetClients()[1].GetSource() != "saved" {
		t.Fatal("removed key fell back to deployment key")
	}
	op.rest(t, h, "PUT", "/v1/clients/codex/source", `{"source":"environment"}`, 200)
}

func TestBoundTurnsAfterRestart(t *testing.T) {
	e := setupInstallation(t)
	g, h, stop := e.start(t)
	c, ordinary := client(t, g)
	alice := actor{bearer: delegate, subject: "alice"}
	bob := actor{bearer: delegate, subject: "bob"}
	op := actor{bearer: delegate, subject: "alice", operator: true}
	p, err := c.StartSignIn(op.ctx(t), &pb.StartSignInRequest{Client: "codex"})
	wantCode(t, err, codes.OK)
	if p.GetProgress().GetPhase() != "pending" {
		t.Fatal("device flow did not start")
	}
	e.deviceReply(t, "complete")
	waitSignIn(t, op, h, "/v1/clients/codex/sign-in", "completed")
	for _, scope := range []struct {
		who   actor
		state string
	}{{alice, "ready"}, {bob, "needs_setup"}} {
		r, err := c.ListClients(scope.who.ctx(t), &pb.ListClientsRequest{Source: "account"})
		if err != nil || r.GetClients()[1].GetState() != scope.state {
			t.Fatal("incorrect account readiness")
		}
	}
	create := `{"client":"codex","credentialSource":"account"}`
	actor{bearer: "service", subject: "alice"}.rest(t, h, "POST", "/v1/agents", create, 403)
	_, err = c.CreateAgent(metadata.AppendToOutgoingContext(ordinary, "x-forge-subscriber", "alice"),
		&pb.CreateAgentRequest{Client: "codex", CredentialSource: "account"})
	wantCode(t, err, codes.PermissionDenied)
	data := alice.rest(t, h, "POST", "/v1/agents", create, 200)
	var account pb.Agent
	if err := protojson.Unmarshal([]byte(data), &account); err != nil || account.GetCredentialSource() != "account" {
		t.Fatal("missing account selection")
	}
	const key = "/v1/clients/codex/key"
	op.rest(t, h, "PUT", key, `{"key":"codex-synthetic-saved"}`, 200)
	saved, err := c.CreateAgent(ordinary, &pb.CreateAgentRequest{Client: "codex", CredentialSource: "saved"})
	wantCode(t, err, codes.OK)
	env, err := c.CreateAgent(ordinary, &pb.CreateAgentRequest{Client: "codex", CredentialSource: "environment"})
	wantCode(t, err, codes.OK)
	stop()

	g, h, _ = e.start(t)
	c, _ = client(t, g)
	path := "/v1/agents/" + account.GetId()
	bob.rest(t, h, "GET", path+"/stream", "", 403)
	_, err = c.SendMessage(bob.ctx(t), &pb.SendMessageRequest{Id: account.GetId(), Text: "continue"})
	wantCode(t, err, codes.PermissionDenied)
	_, err = c.AnswerInput(bob.ctx(t), &pb.AnswerInputRequest{Id: account.GetId()})
	wantCode(t, err, codes.PermissionDenied)
	if listing := bob.rest(t, h, "GET", "/v1/agents", "", 200); strings.Contains(listing, account.GetId()) {
		t.Fatal("another subscriber's chat was listed")
	}
	shared := actor{bearer: "service"}
	checkTurn(t, c, alice, account.GetId(), "account")
	bob.rest(t, h, "POST", path+"/messages", `{"text":"continue"}`, 403)
	checkTurn(t, c, shared, saved.GetAgent().GetId(), "saved")
	checkTurn(t, c, shared, env.GetAgent().GetId(), "environment")
	op.rest(t, h, "PUT", key, `{"key":"codex-synthetic-replacement"}`, 200)
	op.rest(t, h, "PUT", "/v1/clients/codex/source", `{"source":"environment"}`, 200)
	checkTurn(t, c, shared, saved.GetAgent().GetId(), "replacement")
	expectProgress(t, op.rest(t, h, "POST", "/v1/clients/codex/sign-in/sign-out", "", 200), "cancelled")
	r, err := c.ListClients(alice.ctx(t), &pb.ListClientsRequest{Source: "account"})
	if err != nil || r.GetClients()[1].GetState() != "needs_setup" {
		t.Fatal("local sign-out retained account readiness")
	}
	stopped := turn(t, c, alice.ctx(t), account.GetId(), "continue")
	if stopped.GetError() == "" {
		t.Fatal("account turn fell back to the shared key after sign-out")
	}
}

func checkTurn(t *testing.T, c pb.AgentsServiceClient, who actor, id, label string) {
	t.Helper()
	ctx := who.ctx(t)
	a := turn(t, c, ctx, id, "hello")
	if a.GetSession() != "selected" || a.GetError() != "" {
		t.Fatal("selected CLI failed to finish turn")
	}
	raw, err := c.GetTurnOutput(ctx, &pb.GetTurnOutputRequest{Id: id, Turn: a.GetTurns()})
	wantCode(t, err, codes.OK)
	output := string(raw.GetOutput().GetStderr()) + string(raw.GetOutput().GetStdout())
	checkPublic(t, output)
	if strings.Contains(output, "ABCD-EFGH") {
		t.Fatal("turn output disclosed device code")
	}
	page, err := c.ListEvents(ctx, &pb.ListEventsRequest{Id: id})
	wantCode(t, err, codes.OK)
	data, err := json.Marshal(page.GetEvents())
	if err != nil || !strings.Contains(string(data), label+" [redacted]") || strings.Contains(string(data), "ABCD-EFGH") {
		t.Fatal("CLI did not use selected billing source")
	}
	checkPublic(t, string(data))
}

func TestDelegationRequiresSeparateBearer(t *testing.T) {
	e := newInstallation(t)
	path := filepath.Join(t.TempDir(), "delegate")
	s, err := parse(e.args, func(k string) string {
		if k == "FORGE_AGENTS_DELEGATION_TOKEN_FILE" {
			return path
		}
		return ""
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "service"} {
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.apiConfig(t.Context()); err == nil {
			t.Fatal("accepted unusable delegation bearer")
		}
	}
}
