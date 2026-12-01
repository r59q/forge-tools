package web_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	operatorToken = "fixture-operator"
	delegateToken = "fixture-delegate"
	aliceToken    = "fixture-alice-proof"
	bobToken      = "fixture-bob-proof"
	privateOutput = "fixture-private-session-or-cli-output"
)

func delegated(t *testing.T) func(*web.AgentProxy) {
	t.Helper()
	return func(p *web.AgentProxy) {
		p.Delegation.Operator = forgeauth.StaticToken(operatorToken)
		p.Delegation.Token = forgeauth.StaticToken(delegateToken)
		records := fmt.Sprintf(`{"alice":"%x","bob":"%x"}`, sha256.Sum256([]byte(aliceToken)), sha256.Sum256([]byte(bobToken)))
		if err := p.Delegation.LoadSubscribers(strings.NewReader(records)); err != nil {
			t.Fatal(err)
		}
	}
}

func accessRequest(method, path, body, bearer, subscriber string) *http.Request {
	r := request(method, path, body, bearer)
	if subscriber != "" {
		r.Header.Set("X-Forge-Subscriber-Token", subscriber)
	}
	r.Header.Set("X-Forge-Operator", "true")
	r.Header.Set("X-Forge-Subscriber", "alice")
	r.Header.Set("Grpc-Metadata-X-Forge-Subscriber", "alice")
	return r
}

func checkResponse(t *testing.T, h http.Handler, r *http.Request, status int) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Errorf("%s %s returned %d, want %d", r.Method, r.URL.Path, w.Code, status)
	}
	if strings.Contains(r.URL.Path, "/sign-in") && w.Code == http.StatusOK && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("sign-in response can be cached")
	}
	for _, secret := range []string{privateOutput, aliceToken, bobToken, delegateToken, "fixture-api-key"} {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			t.Fatal("response contained private data")
		}
	}
	return w.Body.String()
}

func TestDirectSetupChecksEachMutationAndOnlyReturnsPublicFields(t *testing.T) {
	const pending = `{"phase":"pending","instruction":"Open the provider verification page"}`
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+delegateToken || r.Header.Get("X-Forge-Operator") != "true" ||
			r.Header.Get("X-Forge-Subscriber") != "alice" || r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("invalid authority on setup hop")
		}
		w.Header().Set("X-Private", privateOutput)
		switch {
		case strings.Contains(r.URL.Path, "/sign-in"):
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) != 0 {
				t.Error("unexpected native sign-in payload")
			}
			_, _ = fmt.Fprintf(w, `{"phase":"pending","instruction":"Open the provider verification page","stdout":%q,"session":%q}`, privateOutput, aliceToken)
		case strings.HasSuffix(r.URL.Path, "/v1/clients"):
			_, _ = fmt.Fprintf(w, `{"clients":[{"client":"codex","source":"account","state":"ready","canSignIn":true,"key":%q}],"instruction":%q}`, privateOutput, privateOutput)
		default:
			_, _ = io.WriteString(w, `{"key":"fixture-api-key"}`)
		}
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL+"/internal", delegated(t))
	for _, tc := range []struct{ method, suffix, body string }{
		{"POST", "key/verify", `{"key":"fixture-api-key"}`}, {"PUT", "key", `{"key":"fixture-api-key"}`},
		{"DELETE", "key", ""}, {"PUT", "source", `{"source":"saved"}`},
		{"POST", "sign-in/start", `{"subscriber":"bob","session":"untrusted"}`}, {"GET", "sign-in", ""}, {"POST", "sign-in/cancel", "{}"}, {"POST", "sign-in/sign-out", "{}"},
	} {
		path := "/v1/clients/codex/" + tc.suffix
		before := calls
		for _, bearer := range []string{"", browserToken, delegateToken} {
			checkResponse(t, h, accessRequest(tc.method, path, tc.body, bearer, aliceToken), 401)
		}
		if strings.HasPrefix(tc.suffix, "sign-in") {
			checkResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, ""), 403)
		}
		if tc.method != "GET" {
			r := accessRequest(tc.method, path, tc.body, operatorToken, aliceToken)
			r.Header.Set("Origin", "https://foreign.example")
			checkResponse(t, h, r, 403)
		}
		if calls != before {
			t.Fatal("unauthorized setup reached Agents")
		}
		result := checkResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, aliceToken), 200)
		want := "{}"
		if strings.HasPrefix(tc.suffix, "sign-in") {
			want = pending
		}
		if result != want || calls != before+1 {
			t.Fatal("unexpected setup result")
		}
	}
	list := "/v1/clients?source=account"
	checkResponse(t, h, accessRequest("GET", list, "", browserToken, ""), 403)
	result := checkResponse(t, h, accessRequest("GET", list, "", operatorToken, aliceToken), 200)
	if !strings.Contains(result, `"canSignIn":true`) || strings.Contains(result, "instruction") {
		t.Fatal("unexpected client listing")
	}
}

func TestAccountTurnUsesVerifiedSubscriberOnEveryHop(t *testing.T) {
	owners := make(map[string]string)
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		subject := r.Header.Get("X-Forge-Subscriber")
		token := upstreamToken
		if subject != "" {
			token = delegateToken
		}
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Forge-Operator") != "" ||
			r.Header.Get("Grpc-Metadata-X-Forge-Subscriber") != "" || r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("unexpected Agents authorization")
		}
		// Model the Agents runtime's creation binding and continuation check.
		id := "known"
		if r.URL.Path == "/v1/agents" && subject != "" {
			if subject == "bob" {
				id = "second"
			}
			owners[id] = subject
		} else if strings.HasPrefix(r.URL.Path, "/v1/agents/second/") {
			id = "second"
		}
		if r.URL.Path != "/v1/agents/deployment/messages" && (subject == "" || owners[id] != subject) {
			http.Error(w, privateOutput, http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))
	create := `{"client":"codex","credentialSource":"account"}`
	for _, tc := range []struct {
		method, path, body, proof string
		status                    int
	}{
		{"POST", "/v1/agents", create, "", 403},
		{"POST", "/v1/agents", create, aliceToken, 200},
		{"POST", "/v1/agents", create, bobToken, 200},
		{"POST", "/v1/agents/second/messages", "{}", bobToken, 200},
		{"POST", "/v1/agents/second/messages", "{}", aliceToken, 403},
		{"POST", "/v1/agents/known/messages", `{"text":"continue"}`, aliceToken, 200},
		{"POST", "/v1/agents/known/messages?subscriber=alice", `{"text":"continue","subscriber":"alice"}`, bobToken, 403},
		{"POST", "/v1/agents/known/messages", "{}", "", 403},
		{"POST", "/v1/agents/known/inputs/q", "{}", bobToken, 403},
		{"GET", "/v1/agents/known/stream?after=0", "", bobToken, 403},
		{"POST", "/v1/agents/deployment/messages", "{}", "", 200},
	} {
		checkResponse(t, h, accessRequest(tc.method, tc.path, tc.body, browserToken, tc.proof), tc.status)
	}
	if owners["known"] != "alice" || owners["second"] != "bob" {
		t.Fatal("chat owner did not come from verified credentials")
	}
	before := calls
	for _, proof := range []string{"alice", operatorToken, browserToken} {
		checkResponse(t, h, accessRequest("POST", "/v1/agents/known/messages", "{}", browserToken, proof), 403)
	}
	r := accessRequest("POST", "/v1/agents/known/messages", "{}", browserToken, aliceToken)
	r.Header.Add("X-Forge-Subscriber-Token", bobToken)
	checkResponse(t, h, r, 403)
	if calls != before {
		t.Fatal("invalid subscriber proof reached Agents")
	}
}

func TestSetupRejectsDiagnosticsAndUnexpectedRoutes(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("X-Private", privateOutput)
		switch r.URL.Path {
		case "/v1/clients/gemini/key":
			http.Error(w, privateOutput, http.StatusBadRequest)
		case "/v1/clients/codex/sign-in":
			_, _ = fmt.Fprintf(w, `{"phase":"expired","instruction":%q}`, privateOutput)
		default:
			_, _ = io.WriteString(w, privateOutput)
		}
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))
	checkResponse(t, h, accessRequest("PUT", "/v1/clients/gemini/key", "{}", operatorToken, ""), 400)
	checkResponse(t, h, accessRequest("GET", "/v1/clients", "", browserToken, ""), 502)
	checkResponse(t, h, accessRequest("POST", "/v1/clients/codex/sign-in/start", "", operatorToken, aliceToken), 502)
	checkResponse(t, h, accessRequest("GET", "/v1/clients/codex/sign-in", "", operatorToken, aliceToken), 200)
	before := calls
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/v1/clients/codex/key", 405}, {"POST", "/v1/clients/other/sign-in/start", 404},
		{"HEAD", "/v1/clients/codex/sign-in", 404}, {"GET", "/v1/clients?subscriber=alice", 400},
		{"POST", "/v1/clients/codex/sign-in/start?subscriber=alice", 400},
		{"GET", "/v1/agents/known/turns/1/output", 404},
	} {
		checkResponse(t, h, accessRequest(tc.method, tc.path, "", browserToken, aliceToken), tc.status)
	}
	if calls != before {
		t.Fatal("unexpected route reached Agents")
	}
}

func TestSubscriberRegistryRejectsInvalidRecords(t *testing.T) {
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(aliceToken)))
	for _, data := range []string{"null", "[]", "{}{}", `{"alice":"short"}`,
		fmt.Sprintf(`{"invalid/id":%q}`, digest), fmt.Sprintf(`{"alice":%q,"bob":%q}`, digest, digest)} {
		var d web.Delegation
		if err := d.LoadSubscribers(strings.NewReader(data)); err == nil {
			t.Fatal("expected invalid registry")
		}
	}
}
