package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
)

const claudeLogin = "/v1/clients/claude/sign-in"

func (e installation) claudeProfile(t *testing.T, subject string) string {
	t.Helper()
	root := filepath.Join(e.dataDir, "credentials", fmt.Sprintf("%x", sha256.Sum256([]byte("claude"))),
		fmt.Sprintf("account-%x", sha256.Sum256([]byte(subject))))
	matches, err := filepath.Glob(filepath.Join(root, "login-*"))
	if err != nil || len(matches) != 1 {
		t.Fatal("expected one isolated profile")
	}
	return matches[0]
}

func nativeMethod(t *testing.T, dir, method string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "test-method"), []byte(method), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeAssistedTurn(t *testing.T) {
	e := setupInstallation(t)
	_, h, stop := e.start(t)
	alice := actor{bearer: delegate, subject: "alice", operator: true}
	bob := actor{bearer: delegate, subject: "bob", operator: true}
	list := alice.rest(t, h, "GET", "/v1/clients?source=account", "", 200)
	if strings.Contains(list, "login-") {
		t.Fatal("listing exposed setup instructions")
	}
	reply := alice.rest(t, h, "POST", claudeLogin+"/start", "", 200)
	dir := e.claudeProfile(t, "alice")
	expectProgress(t, reply, "pending")
	if !strings.Contains(reply, "claude auth login --claudeai") || !strings.Contains(reply, filepath.Base(dir)) {
		t.Fatal("missing terminal instructions")
	}
	expectProgress(t, bob.rest(t, h, "GET", claudeLogin, "", 200), "denied")
	nativeMethod(t, dir, "claude.ai")
	expectProgress(t, alice.rest(t, h, "GET", claudeLogin, "", 200), "completed")
	stop()
	g, h, _ := e.start(t)
	c, _ := client(t, g)
	for _, scope := range []struct {
		who   actor
		state string
	}{{alice, "ready"}, {bob, "needs_setup"}} {
		r, err := c.ListClients(scope.who.ctx(t), &pb.ListClientsRequest{Source: "account"})
		if err != nil || r.GetClients()[0].GetState() != scope.state || !r.GetClients()[0].GetCanSignIn() {
			t.Fatal("incorrect account readiness", err)
		}
	}
	a, err := c.CreateAgent(alice.ctx(t), &pb.CreateAgentRequest{Client: "claude", CredentialSource: "account"})
	wantCode(t, err, codes.OK)
	id := a.GetAgent().GetId()
	_, err = c.SendMessage(bob.ctx(t), &pb.SendMessageRequest{Id: id, Text: "hello"})
	wantCode(t, err, codes.PermissionDenied)
	checkTurn(t, c, alice, id, "account")
	for _, method := range []string{"expired", "api_key", "none"} {
		nativeMethod(t, dir, method)
		r, err := c.ListClients(alice.ctx(t), &pb.ListClientsRequest{Source: "account"})
		if err != nil || r.GetClients()[0].GetState() == "ready" {
			t.Fatal("unusable account is ready")
		}
		result := turn(t, c, alice.ctx(t), id, "hello")
		if result.GetError() == "" {
			t.Fatal("unusable account launched a turn")
		}
		checkPublic(t, result.GetError())
	}
	expectProgress(t, alice.rest(t, h, "POST", claudeLogin+"/start", "", 200), "pending")
	next := e.claudeProfile(t, "alice")
	if next == dir {
		t.Fatal("retried with the unusable profile")
	}
	nativeMethod(t, next, "claude.ai")
	expectProgress(t, alice.rest(t, h, "GET", claudeLogin, "", 200), "completed")
	expectProgress(t, alice.rest(t, h, "POST", claudeLogin+"/sign-out", "", 200), "cancelled")
	if _, err := os.Stat(next); !os.IsNotExist(err) {
		t.Fatal("local login survived sign-out")
	}
}

func TestClaudeAssistedFailures(t *testing.T) {
	e := setupInstallation(t)
	_, h, _ := e.start(t)
	alice := actor{bearer: delegate, subject: "alice", operator: true}
	for _, phase := range []string{"cancelled", "denied", "expired"} {
		expectProgress(t, alice.rest(t, h, "POST", claudeLogin+"/start", "", 200), "pending")
		dir := e.claudeProfile(t, "alice")
		switch phase {
		case "cancelled":
			expectProgress(t, alice.rest(t, h, "POST", claudeLogin+"/cancel", "", 200), phase)
		case "denied":
			if err := os.WriteFile(filepath.Join(dir, "login-failed"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		case "expired":
			// Advance the persisted deadline, even though the CLI now reports a login.
			path := filepath.Join(filepath.Dir(dir), "setup.json")
			b, err := json.Marshal(map[string]any{"Phase": "pending", "Profile": filepath.Base(dir), "Deadline": time.Now().Add(-time.Second)})
			if err != nil || os.WriteFile(path, b, 0o600) != nil {
				t.Fatal("set deadline")
			}
			nativeMethod(t, dir, "claude.ai")
		}
		expectProgress(t, alice.rest(t, h, "GET", claudeLogin, "", 200), phase)
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("stale login survived")
		}
	}
}

func TestClaudeKeyTurns(t *testing.T) {
	e := setupInstallation(t)
	e.args = append(e.args, "--claude-assisted-login=false")
	g, h, _ := e.start(t)
	c, ctx := client(t, g)
	op := actor{bearer: delegate, subject: "alice", operator: true}
	r, err := c.ListClients(ctx, &pb.ListClientsRequest{})
	if err != nil || !r.GetClients()[0].GetCanSaveKey() || r.GetClients()[0].GetCanSignIn() || r.GetClients()[0].GetState() != "ready" {
		t.Fatal("expected deployment-key setup")
	}
	_, err = c.StartSignIn(op.ctx(t), &pb.StartSignInRequest{Client: "claude"})
	wantCode(t, err, codes.Unimplemented)
	env, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "claude", CredentialSource: "environment"})
	wantCode(t, err, codes.OK)
	const key = "/v1/clients/claude/key"
	op.rest(t, h, "PUT", key, `{"key":"claude-synthetic-saved"}`, 200)
	_, err = c.SaveKey(op.ctx(t), &pb.SaveKeyRequest{Client: "claude", Key: "synthetic-invalid"})
	wantCode(t, err, codes.FailedPrecondition)
	saved, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "claude"})
	wantCode(t, err, codes.OK)
	shared := actor{bearer: "service"}
	checkTurn(t, c, shared, saved.GetAgent().GetId(), "saved")
	checkTurn(t, c, shared, env.GetAgent().GetId(), "environment")
	op.rest(t, h, "PUT", key, `{"key":"claude-synthetic-replacement"}`, 200)
	checkTurn(t, c, shared, saved.GetAgent().GetId(), "replacement")
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-invalid")
	r, err = c.ListClients(ctx, &pb.ListClientsRequest{})
	if err != nil || r.GetClients()[0].GetState() != "ready" {
		t.Fatal("saved source changed with environment")
	}
	result := turn(t, c, ctx, env.GetAgent().GetId(), "continue")
	if result.GetError() == "" {
		t.Fatal("invalid deployment key started a turn")
	}
	checkPublic(t, result.GetError())
	op.rest(t, h, "PUT", "/v1/clients/claude/source", `{"source":"environment"}`, 200)
	r, err = c.ListClients(ctx, &pb.ListClientsRequest{})
	if err != nil || r.GetClients()[0].GetState() != "needs_attention" {
		t.Fatal("invalid deployment key reported ready")
	}
}
