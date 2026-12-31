package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
)

const fakeAgyAccountCLI = `#!/bin/sh
set -eu
if [ "$1" = "login" ] && [ "${2:-}" = "--help" ]; then
  echo "Usage: agy login [--no-browser] [--status]"
  exit 0
fi
if [ "$1" = "login" ] && [ "${2:-}" = "--status" ]; then
  token="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
  if [ -f "$token" ] && grep -q "agy-acct-access-secret" "$token"; then
    echo "Signed in with Google."
    exit 0
  fi
  echo "not signed in" >&2
  exit 1
fi
if [ "$1" = "login" ] && [ "${2:-}" = "--no-browser" ]; then
  echo "Open this URL in a browser to sign in with Google:"
  echo "  https://accounts.google.com/o/oauth2/auth?client_id=test&code_challenge=abc&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=st1"
  echo "Paste the authorization code (or full callback URL) and press Enter:"
  IFS= read -r code || exit 1
  if [ "$code" = "valid-oauth-code" ]; then
    mkdir -p "$HOME/.gemini/antigravity-cli"
    printf '{"token":{"access_token":"agy-acct-access-secret","refresh_token":"agy-acct-refresh-secret"}}\n' \
      > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
    chmod 600 "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
    exit 0
  fi
  echo "oauth2: invalid_grant" >&2
  exit 1
fi
if [ -n "${GEMINI_API_KEY:-}" ]; then
  echo "unexpected GEMINI_API_KEY on account turn" >&2
  exit 9
fi
if [ -f "$HOME/.gemini/antigravity-cli/settings.json" ]; then
  echo "unexpected settings.json on account turn" >&2
  exit 10
fi
token="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
if [ ! -f "$token" ]; then
  echo "missing oauth token" >&2
  exit 11
fi
cat >/dev/null
echo '{"event":"init","conversation_id":"acct-conv-1"}'
echo '{"event":"step_update","step_update":{"conversation_id":"acct-conv-1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"account agy-acct-access-secret '"$HOME"'"}}'
echo '{"event":"result","result":{"conversation_id":"acct-conv-1","status":"SUCCESS","response":"account agy-acct-access-secret '"$HOME"'","num_turns":1}}'
`

func TestAgyAccountLoginCompleteAndTurn(t *testing.T) {
	dir := t.TempDir()
	agyPath := filepath.Join(dir, "agy")
	if err := os.WriteFile(agyPath, []byte(fakeAgyAccountCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	e, _ := agyOnlyInstallation(t, agyPath)
	e.args = append(e.args, "--agy-account-login=true")
	g, h, _ := e.start(t)
	c, _ := client(t, g)

	alice := actor{bearer: delegate, operator: true, subject: "alice"}
	bob := actor{bearer: delegate, operator: true, subject: "bob"}

	resp, err := c.ListClients(alice.ctx(t), &pb.ListClientsRequest{Source: "account"})
	wantCode(t, err, codes.OK)
	got := clientByName(t, resp.GetClients(), "agy")
	if !got.GetCanSignIn() || got.GetState() != "needs_setup" || got.GetSource() != "account" {
		t.Fatalf("initial agy account status = %+v", got)
	}

	raw := alice.rest(t, h, "POST", agySignIn+"/start", "", 200)
	var started pb.SignInProgress
	if err := protojson.Unmarshal([]byte(raw), &started); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}
	if started.GetPhase() != "pending" || !started.GetAcceptsInput() ||
		!strings.Contains(started.GetInstruction(), "https://accounts.google.com/o/oauth2/auth?") {
		t.Fatalf("start progress = %+v", &started)
	}

	// Complete with wrong code transitions to denied.
	raw = alice.rest(t, h, "POST", agySignIn+"/complete", `{"input":"bad-code"}`, 200)
	var denied pb.SignInProgress
	if err := protojson.Unmarshal([]byte(raw), &denied); err != nil || denied.GetPhase() != "denied" || denied.GetAcceptsInput() {
		t.Fatalf("denied complete = %q (%v)", raw, err)
	}

	// Restart and complete with valid code.
	alice.rest(t, h, "POST", agySignIn+"/start", "", 200)
	raw = alice.rest(t, h, "POST", agySignIn+"/complete", `{"input":"valid-oauth-code"}`, 200)
	var completed pb.SignInProgress
	if err := protojson.Unmarshal([]byte(raw), &completed); err != nil || completed.GetPhase() != "completed" || completed.GetAcceptsInput() {
		t.Fatalf("completed = %q (%v)", raw, err)
	}

	resp, err = c.ListClients(alice.ctx(t), &pb.ListClientsRequest{Source: "account"})
	wantCode(t, err, codes.OK)
	if st := clientByName(t, resp.GetClients(), "agy").GetState(); st != "ready" {
		t.Fatalf("alice account state = %q, want ready", st)
	}
	resp, err = c.ListClients(bob.ctx(t), &pb.ListClientsRequest{Source: "account"})
	wantCode(t, err, codes.OK)
	if st := clientByName(t, resp.GetClients(), "agy").GetState(); st != "needs_setup" {
		t.Fatalf("bob account state = %q, want needs_setup", st)
	}

	// Create and run an account-backed turn; verify secret and home redaction.
	created, err := c.CreateAgent(alice.ctx(t), &pb.CreateAgentRequest{Client: "agy", CredentialSource: "account"})
	wantCode(t, err, codes.OK)
	a := turn(t, c, alice.ctx(t), created.GetAgent().GetId(), "hello")
	if a.GetError() != "" || a.GetSession() != "acct-conv-1" {
		t.Fatalf("account turn failed: %+v", a)
	}
	page, err := c.ListEvents(alice.ctx(t), &pb.ListEventsRequest{Id: a.GetId()})
	wantCode(t, err, codes.OK)
	eventsJSON, _ := json.Marshal(page.GetEvents())
	if strings.Contains(string(eventsJSON), "agy-acct-access-secret") || !strings.Contains(string(eventsJSON), "account [redacted] [redacted]") {
		t.Fatalf("account turn redaction failed: %s", eventsJSON)
	}

	// Sign out clears credentials.
	alice.rest(t, h, "POST", agySignIn+"/sign-out", "", 200)
	resp, err = c.ListClients(alice.ctx(t), &pb.ListClientsRequest{Source: "account"})
	wantCode(t, err, codes.OK)
	if st := clientByName(t, resp.GetClients(), "agy").GetState(); st != "needs_setup" {
		t.Fatalf("post-signout state = %q, want needs_setup", st)
	}
}
