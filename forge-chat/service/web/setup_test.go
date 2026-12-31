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

func checkNoStoreResponse(t *testing.T, h http.Handler, r *http.Request, status int) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Errorf("%s %s returned %d, want %d", r.Method, r.URL.Path, w.Code, status)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%s %s Cache-Control = %q, want no-store", r.Method, r.URL.Path, w.Header().Get("Cache-Control"))
	}
	for _, secret := range []string{privateOutput, aliceToken, bobToken, delegateToken, "fixture-api-key"} {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			t.Fatal("response contained private data")
		}
	}
	return w.Body.String()
}

func TestClientListingProjectsAgyAndRejectsInvalidEntries(t *testing.T) {
	sharedBody := fmt.Sprintf(`{"clients":[`+
		`{"client":"agy","source":"environment","state":"ready","deploymentKey":true,"canSaveKey":false,"canSignIn":true,"secret":%q},`+
		`{"client":"codex","source":"saved","state":"needs_attention","deploymentKey":false,"canSaveKey":true,"canSignIn":true},`+
		`{"client":"claude","source":"","state":"needs_setup","deploymentKey":false,"canSaveKey":true,"canSignIn":false},`+
		`{"client":"gemini","source":"environment","state":"ready","deploymentKey":true,"canSaveKey":true,"canSignIn":false}`+
		`],"instruction":%q}`, privateOutput, privateOutput)
	accountBody := fmt.Sprintf(`{"clients":[`+
		`{"client":"agy","source":"account","state":"needs_setup","deploymentKey":false,"canSaveKey":false,"canSignIn":true,"session":%q},`+
		`{"client":"codex","source":"account","state":"ready","deploymentKey":false,"canSaveKey":true,"canSignIn":true}`+
		`],"instruction":%q}`, privateOutput, privateOutput)

	wantShared := `{"clients":[` +
		`{"client":"agy","source":"environment","state":"ready","deploymentKey":true,"canSaveKey":false,"canSignIn":true},` +
		`{"client":"codex","source":"saved","state":"needs_attention","deploymentKey":false,"canSaveKey":true,"canSignIn":true},` +
		`{"client":"claude","source":"","state":"needs_setup","deploymentKey":false,"canSaveKey":true,"canSignIn":false},` +
		`{"client":"gemini","source":"environment","state":"ready","deploymentKey":true,"canSaveKey":true,"canSignIn":false}]}`
	wantAccount := `{"clients":[` +
		`{"client":"agy","source":"account","state":"needs_setup","deploymentKey":false,"canSaveKey":false,"canSignIn":true},` +
		`{"client":"codex","source":"account","state":"ready","deploymentKey":false,"canSaveKey":true,"canSignIn":true}]}`

	replyBody := sharedBody
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Private", privateOutput)
		w.Header().Set("Cache-Control", "public, max-age=300")
		if r.URL.RawQuery == "source=account" {
			if r.Header.Get("X-Forge-Subscriber") != "alice" || r.Header.Get("Authorization") != "Bearer "+delegateToken {
				t.Error("subscriber listing lost verified subscriber authority")
			}
			_, _ = io.WriteString(w, replyBody)
			return
		}
		_, _ = io.WriteString(w, replyBody)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))

	for _, prefix := range []string{"/v1", "/v1/chat-machines/default"} {
		replyBody = sharedBody
		for _, bearer := range []string{browserToken, operatorToken} {
			got := checkNoStoreResponse(t, h, accessRequest("GET", prefix+"/clients", "", bearer, ""), 200)
			if got != wantShared {
				t.Fatalf("shared listing for %s = %s, want %s", prefix, got, wantShared)
			}
		}
		checkNoStoreResponse(t, h, accessRequest("GET", prefix+"/clients", "", "", ""), 401)
		checkNoStoreResponse(t, h, accessRequest("GET", prefix+"/clients?source=account", "", browserToken, ""), 403)

		replyBody = accountBody
		for _, bearer := range []string{browserToken, operatorToken} {
			got := checkNoStoreResponse(t, h, accessRequest("GET", prefix+"/clients?source=account", "", bearer, aliceToken), 200)
			if got != wantAccount {
				t.Fatalf("account listing for %s = %s, want %s", prefix, got, wantAccount)
			}
		}
	}

	for _, invalid := range []string{
		fmt.Sprintf(`{"clients":[{"client":"agy","source":"environment","state":"ready"},{"client":"other","source":"environment","state":"ready"}],"note":%q}`, privateOutput),
		fmt.Sprintf(`{"clients":[{"client":"agy","source":"oauth","state":"ready"}],"note":%q}`, privateOutput),
		fmt.Sprintf(`{"clients":[{"client":"agy","source":"account","state":"broken"}],"note":%q}`, privateOutput),
	} {
		replyBody = invalid
		checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients", "", browserToken, ""), 502)
		checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", browserToken, aliceToken), 502)
	}
}

func TestAgySetupRoutesEnforceAccessAndProjectResponses(t *testing.T) {
	const pending = `{"phase":"pending","instruction":"Complete Antigravity sign-in","acceptsInput":true}`
	var calls int
	var mode string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+delegateToken || r.Header.Get("X-Forge-Operator") != "true" ||
			r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("invalid authority on agy setup hop")
		}
		w.Header().Set("X-Private", privateOutput)
		w.Header().Set("Cache-Control", "public, max-age=60")
		switch mode {
		case "not_implemented":
			http.Error(w, privateOutput, http.StatusNotImplemented)
			return
		case "redirect":
			http.Redirect(w, r, "https://redirect.example/private", http.StatusFound)
			return
		case "unauthorized":
			http.Error(w, privateOutput, http.StatusUnauthorized)
			return
		case "completed":
			_, _ = fmt.Fprintf(w, `{"phase":"completed","instruction":%q,"stdout":%q}`, privateOutput, privateOutput)
			return
		}
		if strings.Contains(r.URL.Path, "/sign-in") {
			if r.Header.Get("X-Forge-Subscriber") != "alice" {
				t.Error("agy sign-in missing verified subscriber")
			}
			body, err := io.ReadAll(r.Body)
			if strings.HasSuffix(r.URL.Path, "/sign-in/complete") {
				if err != nil || string(body) != `{"input":"oauth-code-123"}` {
					t.Errorf("agy sign-in complete payload = %q (%v)", string(body), err)
				}
				_, _ = fmt.Fprintf(w, `{"phase":"completed","instruction":%q,"acceptsInput":true,"stdout":%q}`, privateOutput, privateOutput)
				return
			}
			if err != nil || len(body) != 0 {
				t.Error("unexpected agy sign-in payload")
			}
			_, _ = fmt.Fprintf(w, `{"phase":"pending","instruction":"Complete Antigravity sign-in","acceptsInput":true,"stdout":%q,"session":%q}`, privateOutput, aliceToken)
			return
		}
		if r.Header.Get("X-Forge-Subscriber") != "" {
			t.Error("shared agy setup sent unexpected subscriber")
		}
		_, _ = io.WriteString(w, `{"key":"fixture-api-key"}`)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL+"/internal", delegated(t))

	routes := []struct{ method, suffix, body string }{
		{"POST", "key/verify", `{"key":"fixture-api-key"}`},
		{"PUT", "key", `{"key":"fixture-api-key"}`},
		{"DELETE", "key", ""},
		{"PUT", "source", `{"source":"environment"}`},
		{"POST", "sign-in/start", `{"subscriber":"bob"}`},
		{"POST", "sign-in/complete", `{"input":"oauth-code-123"}`},
		{"GET", "sign-in", ""},
		{"POST", "sign-in/cancel", "{}"},
		{"POST", "sign-in/sign-out", "{}"},
	}

	for _, prefix := range []string{"/v1", "/v1/chat-machines/default"} {
		for _, tc := range routes {
			path := prefix + "/clients/agy/" + tc.suffix
			signIn := strings.HasPrefix(tc.suffix, "sign-in")
			proof := ""
			if signIn {
				proof = aliceToken
			}
			before := calls
			for _, bearer := range []string{"", browserToken, delegateToken} {
				checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, bearer, proof), 401)
			}
			if signIn {
				checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, ""), 403)
				checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, "invalid"), 403)
			}
			if tc.method != "GET" {
				r := accessRequest(tc.method, path, tc.body, operatorToken, proof)
				r.Header.Set("Origin", "https://foreign.example")
				checkResponse(t, h, r, 403)
			}
			if calls != before {
				t.Fatalf("unauthorized agy setup reached upstream for %s %s", tc.method, path)
			}

			result := checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, proof), 200)
			want := "{}"
			if tc.suffix == "sign-in/complete" {
				want = `{"phase":"completed"}`
			} else if signIn {
				want = pending
			}
			if result != want || calls != before+1 {
				t.Fatalf("%s %s = %q (calls %d->%d), want %q", tc.method, path, result, before, calls, want)
			}
		}
	}

	mode = "not_implemented"
	if got := checkNoStoreResponse(t, h, accessRequest("POST", "/v1/clients/agy/sign-in/start", "", operatorToken, aliceToken), 501); got != "" {
		t.Fatalf("501 body = %q, want empty", got)
	}
	mode = "redirect"
	checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients/agy/sign-in", "", operatorToken, aliceToken), 502)
	mode = "unauthorized"
	checkNoStoreResponse(t, h, accessRequest("PUT", "/v1/clients/agy/key", `{"key":"fixture-api-key"}`, operatorToken, ""), 502)
	mode = "completed"
	if got := checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients/agy/sign-in", "", operatorToken, aliceToken), 200); got != `{"phase":"completed"}` {
		t.Fatalf("completed agy sign-in = %q", got)
	}

	before := calls
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/v1/clients/agy/key", 405},
		{"HEAD", "/v1/clients/agy/sign-in", 404},
		{"POST", "/v1/clients/agy/sign-in/start?subscriber=alice", 400},
		{"POST", "/v1/clients/agy/extra", 404},
		{"GET", "/v1/chat-machines/default/clients/agy/key", 405},
		{"POST", "/v1/chat-machines/default/clients/other/sign-in/start", 404},
	} {
		checkResponse(t, h, accessRequest(tc.method, tc.path, "", operatorToken, aliceToken), tc.status)
	}
	if calls != before {
		t.Fatal("unrelated agy route reached upstream")
	}
}

func TestClientListingProjectsAndValidatesModels(t *testing.T) {
	validBody := fmt.Sprintf(`{"clients":[`+
		`{"client":"codex","source":"account","state":"ready","deploymentKey":false,"canSaveKey":true,"canSignIn":true,`+
		`"models":[{"id":"gpt-6-astra","displayName":"GPT-6-Astra","description":"Frontier model","efforts":["low","high","max"],"defaultEffort":"high","secret":%q}]}]}`,
		privateOutput)
	wantValid := `{"clients":[` +
		`{"client":"codex","source":"account","state":"ready","deploymentKey":false,"canSaveKey":true,"canSignIn":true,` +
		`"models":[{"id":"gpt-6-astra","displayName":"GPT-6-Astra","description":"Frontier model","efforts":["low","high","max"],"defaultEffort":"high"}]}]}`

	replyBody := validBody
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, replyBody)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))

	got := checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", browserToken, aliceToken), 200)
	if got != wantValid {
		t.Fatalf("projected models = %s, want %s", got, wantValid)
	}

	replyBody = `{"clients":[{"client":"agy","source":"environment","state":"needs_setup","deploymentKey":false,"canSaveKey":true,"canSignIn":true,"models":[]}]}`
	wantEmpty := replyBody
	gotEmpty := checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients", "", operatorToken, ""), 200)
	if gotEmpty != wantEmpty {
		t.Fatalf("projected empty models = %s, want %s", gotEmpty, wantEmpty)
	}

	for _, invalid := range []string{
		`{"clients":[{"client":"codex","source":"account","state":"ready","models":[{"id":"-flag"}]}]}`,
		`{"clients":[{"client":"codex","source":"account","state":"ready","models":[{"id":"ok","efforts":["low"],"defaultEffort":"high"}]}]}`,
		`{"clients":[{"client":"codex","source":"account","state":"ready","models":[{"id":"ok","displayName":"bad\nname"}]}]}`,
	} {
		replyBody = invalid
		checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", browserToken, aliceToken), 502)
	}
}
