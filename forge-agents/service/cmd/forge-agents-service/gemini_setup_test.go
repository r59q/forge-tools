package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
)

const geminiKey = "/v1/clients/gemini/key"

type geminiResponse struct{ next http.RoundTripper }

func (f geminiResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "generativelanguage.googleapis.com" {
		return f.next.RoundTrip(req)
	}
	switch req.Header.Get("x-goog-api-key") {
	case "gemini-synthetic-saved", "gemini-synthetic-competing-env":
		if req.Method == http.MethodGet && req.URL.RequestURI() == "/v1beta/models?pageSize=1" &&
			req.URL.Scheme == "https" && req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}
	}
	return &http.Response{StatusCode: http.StatusBadRequest,
		Body: io.NopCloser(strings.NewReader("synthetic-private-diagnostic"))}, nil
}

func fakeGemini(t *testing.T) {
	t.Helper()
	actual := http.DefaultTransport
	http.DefaultTransport = geminiResponse{next: actual}
	t.Cleanup(func() { http.DefaultTransport = actual })
	t.Setenv("GOOGLE_API_KEY", "synthetic-competing-google-key")
	t.Setenv("GOOGLE_GENAI_USE_GCA", "true")
	t.Setenv("GOOGLE_GENAI_USE_VERTEXAI", "true")
	t.Setenv("GEMINI_CLI_HOME", "/unselected/profile")
}

func TestGeminiKeyTurnsAfterRestart(t *testing.T) {
	e := setupInstallation(t)
	t.Setenv("GEMINI_API_KEY", "gemini-synthetic-competing-env")
	g, h, stop := e.start(t)
	c, ctx := client(t, g)
	op := actor{bearer: delegate, operator: true}

	env, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "gemini", CredentialSource: "environment"})
	wantCode(t, err, codes.OK)
	op.rest(t, h, "POST", geminiKey+"/verify", `{"key":"gemini-synthetic-saved"}`, 200)
	geminiStatus(t, c, actor{bearer: "service"}, "", "environment", "ready")
	op.rest(t, h, "PUT", geminiKey, `{"key":"gemini-synthetic-saved"}`, 200)
	_, err = c.SaveKey(op.ctx(t), &pb.SaveKeyRequest{Client: "gemini", Key: "synthetic-invalid"})
	wantCode(t, err, codes.FailedPrecondition)
	saved, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "gemini"})
	wantCode(t, err, codes.OK)
	savedID, envID := saved.GetAgent().GetId(), env.GetAgent().GetId()
	e.geminiCache(t, "session", savedID)
	stop()

	g, h, _ = e.start(t)
	c, _ = client(t, g)
	shared := actor{bearer: "service"}
	geminiStatus(t, c, shared, "", "saved", "ready")
	checkTurn(t, c, shared, savedID, "saved")
	checkTurn(t, c, shared, envID, "environment")

	t.Setenv("GEMINI_API_KEY", "synthetic-invalid")
	assertGeminiTurnFails(t, c, shared, envID)
	t.Setenv("GEMINI_API_KEY", "gemini-synthetic-competing-env")
	op.rest(t, h, "DELETE", geminiKey, "", 200)
	geminiStatus(t, c, shared, "", "saved", "needs_setup")
	assertGeminiTurnFails(t, c, shared, savedID)
	t.Setenv("GEMINI_API_KEY", "synthetic-invalid")
	op.rest(t, h, "PUT", "/v1/clients/gemini/source", `{"source":"environment"}`, 200)
	geminiStatus(t, c, shared, "", "environment", "needs_attention")
}

func TestGeminiSignInUnavailable(t *testing.T) {
	e := setupInstallation(t)
	t.Setenv("GEMINI_API_KEY", "gemini-synthetic-competing-env")
	_, _, stop := e.start(t)
	e.geminiCache(t, "account", "alice")
	stop()

	g, h, _ := e.start(t)
	c, _ := client(t, g)
	for _, subject := range []string{"alice", "bob"} {
		who := actor{bearer: delegate, subject: subject, operator: true}
		geminiStatus(t, c, who, "account", "", "needs_attention")
		for _, action := range []string{"/start", "/cancel", "/sign-out"} {
			who.rest(t, h, "POST", "/v1/clients/gemini/sign-in"+action, "", 501)
		}
		who.rest(t, h, "GET", "/v1/clients/gemini/sign-in", "", 501)
		_, err := c.CreateAgent(who.ctx(t), &pb.CreateAgentRequest{Client: "gemini", CredentialSource: "account"})
		wantCode(t, err, codes.Unimplemented)
	}
}

func TestGeminiRejectsInsecureSettings(t *testing.T) {
	e := setupInstallation(t)
	t.Setenv("GEMINI_API_KEY", "gemini-synthetic-competing-env")
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.args = append(e.args, "--gemini-settings-file="+path)
	g, _, _ := e.start(t)
	c, ctx := client(t, g)
	op := actor{bearer: delegate, operator: true}
	geminiStatus(t, c, actor{bearer: "service"}, "", "environment", "needs_attention")
	_, err := c.VerifyKey(op.ctx(t), &pb.VerifyKeyRequest{Client: "gemini", Key: "gemini-synthetic-saved"})
	wantCode(t, err, codes.FailedPrecondition)
	a, err := c.CreateAgent(ctx, &pb.CreateAgentRequest{Client: "gemini"})
	wantCode(t, err, codes.OK)
	assertGeminiTurnFails(t, c, actor{bearer: "service"}, a.GetAgent().GetId())
}

func geminiStatus(t *testing.T, c pb.AgentsServiceClient, who actor, scope, source, state string) {
	t.Helper()
	r, err := c.ListClients(who.ctx(t), &pb.ListClientsRequest{Source: scope})
	wantCode(t, err, codes.OK)
	got := r.GetClients()[2]
	if got.GetClient() != "gemini" || got.GetSource() != source || got.GetState() != state ||
		got.GetCanSignIn() || !got.GetCanSaveKey() {
		t.Fatal("incorrect Gemini readiness", got)
	}
}

func (e installation) geminiCache(t *testing.T, kind, id string) {
	t.Helper()
	dir := filepath.Join(e.dataDir, "credentials", fmt.Sprintf("%x", sha256.Sum256([]byte("gemini"))),
		fmt.Sprintf("%s-%x", kind, sha256.Sum256([]byte(id))), ".gemini")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"settings.json":    `{"security":{"auth":{"selectedType":"oauth-personal"}}}`,
		"oauth_creds.json": `{"access_token":"synthetic-native-secret"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertGeminiTurnFails(t *testing.T, c pb.AgentsServiceClient, who actor, id string) {
	t.Helper()
	a := turn(t, c, who.ctx(t), id, "continue")
	if a.GetError() == "" {
		t.Fatal("Gemini fell back from its unusable key")
	}
	checkPublic(t, a.GetError())
}
