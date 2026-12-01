package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
)

func TestCodexDeviceFailures(t *testing.T) {
	e := setupInstallation(t)
	g, h, _ := e.start(t)
	c, _ := client(t, g)
	alice := actor{bearer: delegate, subject: "alice", operator: true}
	const login = "/v1/clients/codex/sign-in"

	for _, reply := range []string{"denied", "expired"} {
		if err := os.Remove(e.codexPath + ".device"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		expectProgress(t, alice.rest(t, h, "POST", login+"/start", "", 200), "pending")
		e.deviceReply(t, reply)
		waitSignIn(t, alice, h, login, reply)
	}
	e.deviceReply(t, "unsupported")
	_, err := c.StartSignIn(alice.ctx(t), &pb.StartSignInRequest{Client: "codex"})
	wantCode(t, err, codes.Unimplemented)
	if profiles, err := filepath.Glob(filepath.Join(e.dataDir, "credentials", "*", "account-*", "auth.json")); err != nil || len(profiles) != 0 {
		t.Fatal("failed sign-in installed an account cache")
	}
}

func TestCodexDeviceCapability(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "unsupported"}[enabled], func(t *testing.T) {
			e := setupInstallation(t)
			if enabled {
				e.args = append(e.args, "--codex-path="+filepath.Join(filepath.Dir(e.codexPath), "gemini"))
			} else {
				e.args = append(e.args, "--codex-device-auth=false")
			}
			g, h, _ := e.start(t)
			c, ctx := client(t, g)
			list, err := c.ListClients(ctx, &pb.ListClientsRequest{})
			if err != nil || list.GetClients()[1].GetCanSignIn() || !list.GetClients()[1].GetCanSaveKey() {
				t.Fatal("expected key setup only")
			}
			alice := actor{bearer: delegate, subject: "alice", operator: true}
			_, err = c.StartSignIn(alice.ctx(t), &pb.StartSignInRequest{Client: "codex"})
			wantCode(t, err, codes.Unimplemented)
			alice.rest(t, h, "PUT", "/v1/clients/codex/key", `{"key":"codex-synthetic-saved"}`, 200)
		})
	}
}

func TestCodexInvalidDeploymentKey(t *testing.T) {
	e := setupInstallation(t)
	t.Setenv("OPENAI_API_KEY", "synthetic-invalid")
	g, _, _ := e.start(t)
	c, ctx := client(t, g)
	list, err := c.ListClients(ctx, &pb.ListClientsRequest{})
	if err != nil || list.GetClients()[1].GetState() != "needs_attention" || !list.GetClients()[1].GetDeploymentKey() {
		t.Fatal("invalid deployment key should need attention")
	}
	created, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "codex"})
	wantCode(t, err, codes.OK)
	result := turn(t, c, ctx, created.GetAgent().GetId(), "hello")
	if result.GetError() == "" || result.GetSession() != "" || strings.Contains(result.GetError(), "synthetic-invalid") {
		t.Fatal("invalid key reached the CLI or was disclosed")
	}
}
