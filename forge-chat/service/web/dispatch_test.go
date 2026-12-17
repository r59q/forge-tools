package web_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/web"
)

const (
	workerA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	workerB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func workerPath(machine, operation string) string {
	return "/v1/chat-machines/" + machine + operation
}

func workerHandler(t *testing.T, servers map[string]http.Handler) http.Handler {
	t.Helper()
	targets := make(map[string]*url.URL)
	for id, serve := range servers {
		s := httptest.NewServer(serve)
		t.Cleanup(s.Close)
		u, err := url.Parse(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		targets[id] = u
	}
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("worker request reached the configured upstream")
		w.WriteHeader(500)
	}))
	t.Cleanup(legacy.Close)
	h, _ := handler(t, legacy.URL, delegated(t), func(p *web.AgentProxy) {
		p.Dispatch = func(machine string, r *http.Request) (*http.Response, error) {
			if r.URL.IsAbs() || r.URL.Host != "" || r.Host != "" || r.RequestURI != "" || len(r.Trailer) != 0 {
				t.Error("worker request contains browser addressing or trailers")
			}
			for _, name := range []string{"Authorization", "X-Forge-Subscriber-Token", "Cookie", "Grpc-Metadata-X-Forge-Subscriber"} {
				if r.Header.Get(name) != "" {
					t.Errorf("worker received %s", name)
				}
			}
			target := targets[machine]
			if target == nil {
				return nil, web.ErrMachineOffline
			}
			r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
			return http.DefaultTransport.RoundTrip(r)
		}
	})
	return h
}

func TestMachineChatDispatch(t *testing.T) {
	workers := make(map[string]http.Handler)
	for _, id := range []string{workerA, workerB} {
		workers[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Forge-Subscriber") != "alice" || r.Header.Get("X-Forge-Operator") != "" {
				http.Error(w, "wrong authority", http.StatusForbidden)
				return
			}
			body, _ := io.ReadAll(r.Body)
			_, _ = fmt.Fprintf(w, "%s %s %s %s", id, r.Method, r.URL.RequestURI(), body)
		})
	}
	h := workerHandler(t, workers)
	for _, id := range []string{workerA, workerB} {
		for _, tc := range []struct{ method, route, body string }{
			{"GET", "/agents", ""}, {"POST", "/agents", `{"client":"codex","credentialSource":"account"}`},
			{"GET", "/agents/same", ""}, {"POST", "/agents/same/messages", `{"text":"hello"}`},
			{"GET", "/agents/same/events?after=4&limit=2", ""}, {"POST", "/agents/same/inputs/q", `{"answer":"ok"}`},
			{"POST", "/agents/same/stop", "{}"},
		} {
			r := accessRequest(tc.method, workerPath(id, tc.route), tc.body, browserToken, aliceToken)
			r.Header.Set("Cookie", "fixture-cookie")
			got := checkResponse(t, h, r, 200)
			if want := id + " " + tc.method + " /v1" + tc.route + " " + tc.body; got != want {
				t.Fatalf("routed request = %q, want %q", got, want)
			}
		}
	}
	path := workerPath(workerA, "/agents/same/messages")
	for _, tc := range []struct {
		bearer, proof string
		code          int
	}{
		{operatorToken, aliceToken, 401}, {browserToken, "invalid", 403}, {browserToken, bobToken, 403},
	} {
		checkResponse(t, h, accessRequest("POST", path, "{}", tc.bearer, tc.proof), tc.code)
	}
}

func TestMachineSetupIsIndependent(t *testing.T) {
	workers := make(map[string]http.Handler)
	for _, id := range []string{workerA, workerB} {
		started := false
		workers[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Forge-Subscriber") != "alice" {
				w.WriteHeader(403)
				return
			}
			switch r.URL.RequestURI() {
			case "/v1/clients/codex/sign-in/start":
				if r.Header.Get("X-Forge-Operator") != "true" || r.ContentLength != 0 {
					t.Error("invalid setup request")
				}
				started = true
				_, _ = fmt.Fprintf(w, `{"phase":"pending","instruction":%q,"session":%q}`, id, privateOutput)
			case "/v1/clients?source=account":
				state := "needs_setup"
				if started {
					state = "ready"
				}
				_, _ = fmt.Fprintf(w, `{"clients":[{"client":"codex","source":"account","state":%q,"key":%q}]}`, state, privateOutput)
			default:
				t.Errorf("unexpected setup request %s", r.URL)
			}
		})
	}
	h := workerHandler(t, workers)
	start := func(id, bearer, proof string, status int) string {
		return checkResponse(t, h, accessRequest("POST", workerPath(id, "/clients/codex/sign-in/start"),
			`{"subscriber":"forged"}`, bearer, proof), status)
	}
	state := func(id, want string) {
		t.Helper()
		got := checkResponse(t, h, accessRequest("GET", workerPath(id, "/clients?source=account"), "", browserToken, aliceToken), 200)
		if !strings.Contains(got, `"state":"`+want+`"`) {
			t.Errorf("unexpected readiness %s", got)
		}
	}
	for _, id := range []string{workerA, workerB} {
		start(id, browserToken, aliceToken, 401)
		start(id, operatorToken, "", 403)
		start(id, operatorToken, "invalid", 403)
		state(id, "needs_setup")
		if result := start(id, operatorToken, aliceToken, 200); result != fmt.Sprintf(`{"phase":"pending","instruction":%q}`, id) {
			t.Fatalf("wrong device instruction: %s", result)
		}
		state(id, "ready")
	}
}

func TestMachineOfflineDoesNotFallBack(t *testing.T) {
	h := workerHandler(t, nil)
	for _, route := range []string{"/agents/same", "/agents/same/stream?after=8", "/clients"} {
		r := accessRequest("GET", workerPath(workerB, route), "", browserToken, "")
		if got := checkResponse(t, h, r, 503); got != `{"code":"machine_offline"}` {
			t.Errorf("unexpected offline error %q", got)
		}
	}
	legacy, _ := handler(t, "http://127.0.0.1")
	w := call(legacy, "GET", workerPath(workerA, "/agents"), "", browserToken)
	if w.Code != 503 || w.Body.String() != `{"code":"machine_offline"}` {
		t.Fatal("unconfigured worker dispatcher did not report offline")
	}
}

func TestMachineStreamResumeAndCancellation(t *testing.T) {
	cancelled := make(chan struct{})
	h := workerHandler(t, map[string]http.Handler{
		workerA: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("stream reached wrong worker") }),
		workerB: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RequestURI() != "/v1/agents/same/stream?after=9" || r.Header.Get("X-Forge-Subscriber") != "alice" {
				t.Error("stream lost cursor or subscriber")
			}
			_, _ = fmt.Fprintln(w, `{"event":{"seq":"10"}}`)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(cancelled)
		}),
	})
	s := httptest.NewServer(h)
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", s.URL+workerPath(workerB, "/agents/same/stream?after=9"), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+browserToken)
	r.Header.Set("X-Forge-Subscriber-Token", aliceToken)
	reply, err := s.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reply.Body.Close() }()
	line, err := bufio.NewReader(reply.Body).ReadString('\n')
	if err != nil || line != "{\"event\":{\"seq\":\"10\"}}\n" {
		t.Fatalf("live event = %q, %v", line, err)
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("worker stream remained open after client cancellation")
	}
}

func TestConfiguredMachineServesLegacyChat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/v1/agents/legacy" || r.Header.Get("Authorization") != "Bearer "+upstreamToken {
			t.Error("legacy chat lost its configured upstream or authority")
		}
		_, _ = io.WriteString(w, `{"id":"legacy"}`)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL+"/internal", func(p *web.AgentProxy) {
		p.Dispatch = func(string, *http.Request) (*http.Response, error) {
			t.Error("legacy chat reached worker transport")
			return nil, web.ErrMachineOffline
		}
	})
	for _, path := range []string{"/v1/agents/legacy", workerPath("default", "/agents/legacy")} {
		w := call(h, "GET", path, "", browserToken)
		if w.Code != 200 || w.Body.String() != `{"id":"legacy"}` {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
}

func TestMachineDispatchRejectsInvalidAuthorityLocally(t *testing.T) {
	h, _ := handler(t, "http://127.0.0.1", delegated(t), func(p *web.AgentProxy) {
		p.Dispatch = func(string, *http.Request) (*http.Response, error) {
			t.Error("rejected request reached worker dispatch")
			return nil, web.ErrMachineOffline
		}
	})
	start := workerPath(workerA, "/clients/codex/sign-in/start")
	messages := workerPath(workerB, "/agents/same/messages")
	for _, tc := range []struct {
		method, path, bearer, proof string
		code                        int
	}{
		{"POST", start, browserToken, aliceToken, 401}, {"POST", start, operatorToken, "", 403},
		{"GET", workerPath(workerA, "/clients?source=account"), browserToken, "", 403},
		{"POST", messages, operatorToken, aliceToken, 401}, {"POST", messages, browserToken, "invalid", 403},
		{"POST", workerPath("unknown", "/agents"), browserToken, aliceToken, 404},
		{"GET", workerPath(workerA, "/agents/same/turns/1/output"), browserToken, aliceToken, 404},
	} {
		checkResponse(t, h, accessRequest(tc.method, tc.path, "", tc.bearer, tc.proof), tc.code)
	}
	r := accessRequest("POST", messages, "{}", browserToken, aliceToken)
	r.Header.Add("X-Forge-Subscriber-Token", bobToken)
	checkResponse(t, h, r, 403)
	r = accessRequest("POST", start, "", operatorToken, aliceToken)
	r.Header.Set("Origin", "https://foreign.example")
	checkResponse(t, h, r, 403)
}

func TestMachineAgySetupForwardsAndEnforcesAccess(t *testing.T) {
	const pending = `{"phase":"pending","instruction":"Approve Antigravity on worker"}`
	var calls int
	var listingBody string
	workers := map[string]http.Handler{
		workerA: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("X-Private", privateOutput)
			if r.URL.Path == "/v1/clients" {
				if r.URL.RawQuery == "source=account" && r.Header.Get("X-Forge-Subscriber") != "alice" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				_, _ = io.WriteString(w, listingBody)
				return
			}
			if r.Header.Get("X-Forge-Operator") != "true" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if strings.Contains(r.URL.Path, "/sign-in") {
				if r.Header.Get("X-Forge-Subscriber") != "alice" || r.ContentLength != 0 {
					t.Error("invalid worker agy sign-in request")
				}
				_, _ = fmt.Fprintf(w, `{"phase":"pending","instruction":"Approve Antigravity on worker","session":%q}`, privateOutput)
				return
			}
			if r.Header.Get("X-Forge-Subscriber") != "" {
				t.Error("shared worker agy setup sent unexpected subscriber")
			}
			_, _ = io.WriteString(w, `{"key":"fixture-api-key"}`)
		}),
	}
	h := workerHandler(t, workers)

	listingBody = fmt.Sprintf(`{"clients":[`+
		`{"client":"agy","source":"account","state":"ready","deploymentKey":false,"canSaveKey":false,"canSignIn":true,"key":%q},`+
		`{"client":"codex","source":"account","state":"needs_setup","deploymentKey":false,"canSaveKey":true,"canSignIn":true}`+
		`]}`, privateOutput)
	wantListing := `{"clients":[` +
		`{"client":"agy","source":"account","state":"ready","deploymentKey":false,"canSaveKey":false,"canSignIn":true},` +
		`{"client":"codex","source":"account","state":"needs_setup","deploymentKey":false,"canSaveKey":true,"canSignIn":true}]}`
	if got := checkNoStoreResponse(t, h, accessRequest("GET", workerPath(workerA, "/clients?source=account"), "", browserToken, aliceToken), 200); got != wantListing {
		t.Fatalf("worker account listing = %s, want %s", got, wantListing)
	}
	listingBody = `{"clients":[{"client":"agy","source":"environment","state":"ready"},{"client":"unknown","source":"environment","state":"ready"}]}`
	checkNoStoreResponse(t, h, accessRequest("GET", workerPath(workerA, "/clients"), "", browserToken, ""), 502)

	for _, tc := range []struct{ method, suffix, body string }{
		{"POST", "key/verify", `{"key":"fixture-api-key"}`},
		{"PUT", "key", `{"key":"fixture-api-key"}`},
		{"DELETE", "key", ""},
		{"PUT", "source", `{"source":"saved"}`},
		{"POST", "sign-in/start", `{"subscriber":"bob"}`},
		{"GET", "sign-in", ""},
		{"POST", "sign-in/cancel", "{}"},
		{"POST", "sign-in/sign-out", "{}"},
	} {
		path := workerPath(workerA, "/clients/agy/"+tc.suffix)
		signIn := strings.HasPrefix(tc.suffix, "sign-in")
		proof := ""
		if signIn {
			proof = aliceToken
		}
		before := calls
		checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, browserToken, proof), 401)
		if signIn {
			checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, ""), 403)
		}
		if tc.method != "GET" {
			r := accessRequest(tc.method, path, tc.body, operatorToken, proof)
			r.Header.Set("Origin", "https://foreign.example")
			checkResponse(t, h, r, 403)
		}
		if calls != before {
			t.Fatalf("unauthorized worker agy setup reached worker for %s %s", tc.method, path)
		}
		got := checkNoStoreResponse(t, h, accessRequest(tc.method, path, tc.body, operatorToken, proof), 200)
		want := "{}"
		if signIn {
			want = pending
		}
		if got != want || calls != before+1 {
			t.Fatalf("worker %s %s = %q, want %q", tc.method, path, got, want)
		}
	}

	before := calls
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", workerPath(workerA, "/clients/agy/key"), 405},
		{"POST", workerPath(workerA, "/clients/other/sign-in/start"), 404},
		{"POST", workerPath(workerA, "/clients/agy/extra"), 404},
	} {
		checkResponse(t, h, accessRequest(tc.method, tc.path, "", operatorToken, aliceToken), tc.code)
	}
	if calls != before {
		t.Fatal("rejected worker agy route reached worker")
	}
}

func TestMachineCheckoutErrorCodes(t *testing.T) {
	status := http.StatusBadRequest
	workers := map[string]http.Handler{
		workerA: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body, _ := io.ReadAll(r.Body); len(body) == 0 {
				t.Error("checkout error inspection lost request body")
			}
			if status == http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"ok-chat"}`)
				return
			}
			http.Error(w, "upstream "+privateOutput, status)
		}),
		workerB: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "upstream "+privateOutput, status)
		}),
	}
	scopes := map[string][]string{workerA: nil, workerB: {"allowed-conn"}}
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "legacy "+privateOutput, http.StatusBadRequest)
	}))
	t.Cleanup(legacy.Close)
	targets := make(map[string]*url.URL)
	for id, serve := range workers {
		s := httptest.NewServer(serve)
		t.Cleanup(s.Close)
		targets[id], _ = url.Parse(s.URL)
	}
	h, _ := handler(t, legacy.URL, delegated(t), func(p *web.AgentProxy) {
		p.Dispatch = func(machine string, r *http.Request) (*http.Response, error) {
			r.URL.Scheme, r.URL.Host = targets[machine].Scheme, targets[machine].Host
			return http.DefaultTransport.RoundTrip(r)
		}
		p.CheckoutConnections = func(_ context.Context, id string) ([]string, error) {
			return scopes[id], nil
		}
	})

	checkoutBody := func(source string) string {
		return fmt.Sprintf(`{"client":"codex","credentialSource":"account","workspace":{"kind":"checkout","repository":{"source":%q,"path":"org/repo"}}}`, source)
	}
	if got := checkResponse(t, h, accessRequest("POST", workerPath(workerA, "/agents"), checkoutBody("allowed-conn"), browserToken, aliceToken), 400); got != `{"code":"checkout_not_configured"}` {
		t.Fatalf("unconfigured checkout = %q", got)
	}
	status = http.StatusNotFound
	if got := checkResponse(t, h, accessRequest("POST", workerPath(workerB, "/agents"), checkoutBody("other-conn"), browserToken, aliceToken), 404); got != `{"code":"checkout_connection_denied"}` {
		t.Fatalf("denied checkout connection = %q", got)
	}
	status = http.StatusBadRequest
	if got := checkResponse(t, h, accessRequest("POST", workerPath(workerB, "/agents"), checkoutBody("allowed-conn"), browserToken, aliceToken), 400); got != "" {
		t.Fatalf("allowed checkout failure should stay stripped: %q", got)
	}
	if got := checkResponse(t, h, accessRequest("POST", workerPath(workerA, "/agents"), `{"client":"codex"}`, browserToken, aliceToken), 400); got != "" {
		t.Fatalf("non-checkout failure should stay stripped: %q", got)
	}
	status = http.StatusOK
	if got := checkResponse(t, h, accessRequest("POST", workerPath(workerA, "/agents"), checkoutBody("allowed-conn"), browserToken, aliceToken), 200); got != `{"id":"ok-chat"}` {
		t.Fatalf("successful request = %q", got)
	}
}
