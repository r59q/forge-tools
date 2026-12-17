package web_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	gatewayToken = "fixture-gateway-token"
	adminUserID  = "admin_user-01"
	memberUserID = "member_user-02"
)

func gatewayRequest(method, path, body, userID, role string, extra ...func(http.Header)) *http.Request {
	r := request(method, path, body, gatewayToken)
	if userID != "" {
		r.Header.Set("X-Forge-User-Id", userID)
	}
	if role != "" {
		r.Header.Set("X-Forge-User-Role", role)
	}
	for _, fn := range extra {
		fn(r.Header)
	}
	return r
}

func fullGatewayHandler(
	t *testing.T,
	upstream string,
	withOperator, withDelegation bool,
	configure ...func(*web.AgentProxy),
) http.Handler {
	t.Helper()
	dir := t.TempDir()
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = data.Close() })

	reg, err := machines.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reg.Close() })

	legacy := fmt.Sprintf(`{"alice":"%x","bob":"%x"}`, sha256.Sum256([]byte(aliceToken)), sha256.Sum256([]byte(bobToken)))
	subs, err := subscribers.Open(t.Context(), dir, strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subs.Close() })

	chatCred := forgeauth.StaticToken(browserToken)
	gwCred := forgeauth.StaticToken(gatewayToken)
	var opCred forgeauth.Credentials
	if withOperator {
		opCred = forgeauth.StaticToken(operatorToken)
	}

	chats := api.NewMetadata(data, chatCred, time.Second, api.WithGatewayToken(gwCred))
	machineSvc := api.NewMachines(reg, chatCred, opCred, time.Second, api.WithGatewayToken(gwCred))
	rest, err := api.REST(t.Context(), chats, machineSvc)
	if err != nil {
		t.Fatal(err)
	}

	target, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	proxy := web.NewAgentProxy(target, forgeauth.StaticToken(upstreamToken), time.Second, 3*time.Second)
	proxy.Delegation = web.Delegation{
		Operator:    opCred,
		Gateway:     gwCred,
		Subscribers: subs,
	}
	if withDelegation {
		proxy.Delegation.Token = forgeauth.StaticToken(delegateToken)
	}
	for _, fn := range configure {
		fn(proxy)
	}
	return web.Handler(fstest.MapFS{"index.html": {Data: []byte("<p>chat</p>")}}, rest, proxy, chatCred)
}

func TestGatewayAdminAndMemberSetupAndClients(t *testing.T) {
	var calls int
	var lastOp, lastSub string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		lastOp = r.Header.Get("X-Forge-Operator")
		lastSub = r.Header.Get("X-Forge-Subscriber")
		if r.Header.Get("Authorization") != "Bearer "+delegateToken {
			t.Errorf("upstream Authorization = %q, want delegation token", r.Header.Get("Authorization"))
		}
		for _, forbidden := range []string{
			"X-Forge-User-Id", "X-Forge-User-Role", "X-Forge-Subscriber-Token",
			"Grpc-Metadata-X-Forge-User-Id", "Grpc-Metadata-X-Forge-User-Role",
		} {
			if r.Header.Get(forbidden) != "" {
				t.Errorf("upstream received forbidden header %s", forbidden)
			}
		}
		switch {
		case strings.Contains(r.URL.Path, "/sign-in"):
			_, _ = io.WriteString(w, `{"phase":"pending","instruction":"Approve sign-in"}`)
		case strings.HasSuffix(r.URL.Path, "/v1/clients"):
			_, _ = io.WriteString(w, `{"clients":[{"client":"codex","source":"account","state":"ready","canSignIn":true}]}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer upstream.Close()

	// Verify with and without legacy operator token configured.
	for _, withOperator := range []bool{true, false} {
		h := fullGatewayHandler(t, upstream.URL, withOperator, true)

		for _, prefix := range []string{"/v1", "/v1/chat-machines/default"} {
			// Both admin and member can list shared and account client readiness without X-Forge-Subscriber-Token.
			for _, tc := range []struct {
				userID, role, wantOp string
			}{
				{adminUserID, "admin", "true"},
				{memberUserID, "member", ""},
			} {
				for _, query := range []string{"", "?source=account"} {
					r := gatewayRequest("GET", prefix+"/clients"+query, "", tc.userID, tc.role, func(hdr http.Header) {
						// Client-supplied subscriber token must be ignored on gateway requests.
						hdr.Set("X-Forge-Subscriber-Token", aliceToken)
					})
					checkNoStoreResponse(t, h, r, http.StatusOK)
					if lastSub != tc.userID || lastOp != tc.wantOp {
						t.Fatalf("%s GET %s/clients%s forwarded op=%q sub=%q, want op=%q sub=%q",
							tc.role, prefix, query, lastOp, lastSub, tc.wantOp, tc.userID)
					}
				}
			}

			// Admin can perform all setup mutations and native sign-in without X-Forge-Subscriber-Token;
			// member receives 403 and never reaches upstream.
			mutations := []struct{ method, suffix, body string }{
				{"POST", "key/verify", `{"key":"fixture-api-key"}`},
				{"PUT", "key", `{"key":"fixture-api-key"}`},
				{"DELETE", "key", ""},
				{"PUT", "source", `{"source":"saved"}`},
				{"POST", "sign-in/start", ""},
				{"GET", "sign-in", ""},
				{"POST", "sign-in/cancel", ""},
				{"POST", "sign-in/sign-out", ""},
			}
			for _, tc := range mutations {
				path := prefix + "/clients/codex/" + tc.suffix
				before := calls
				memberReq := gatewayRequest(tc.method, path, tc.body, memberUserID, "member", func(hdr http.Header) {
					hdr.Set("X-Forge-Subscriber-Token", aliceToken)
					hdr.Set("Grpc-Metadata-X-Forge-User-Role", "admin")
				})
				checkResponse(t, h, memberReq, http.StatusForbidden)
				if calls != before {
					t.Fatalf("member setup %s %s reached upstream", tc.method, path)
				}

				adminReq := gatewayRequest(tc.method, path, tc.body, adminUserID, "admin", func(hdr http.Header) {
					hdr.Set("X-Forge-Subscriber-Token", aliceToken)
					hdr.Add("X-Forge-Subscriber-Token", bobToken)
				})
				checkNoStoreResponse(t, h, adminReq, http.StatusOK)
				if calls != before+1 || lastOp != "true" || lastSub != adminUserID {
					t.Fatalf("admin setup %s %s forwarded op=%q sub=%q", tc.method, path, lastOp, lastSub)
				}
			}
		}
	}
}

func TestGatewayAgentsStreamsAndSubscriberBinding(t *testing.T) {
	next := make(chan struct{})
	owners := make(map[string]string)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+delegateToken {
			t.Errorf("agent upstream Authorization = %q, want delegation token", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Forge-Operator") != "" {
			t.Errorf("agent route %s received unexpected X-Forge-Operator", r.URL.Path)
		}
		for _, forbidden := range []string{"X-Forge-Subscriber-Token", "X-Forge-User-Id", "X-Forge-User-Role"} {
			if r.Header.Get(forbidden) != "" {
				t.Errorf("agent route received forbidden header %s", forbidden)
			}
		}
		sub := r.Header.Get("X-Forge-Subscriber")
		if sub == "" {
			http.Error(w, "subscriber missing", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/v1/agents/stream-chat/stream" {
			if r.URL.RawQuery != "after=42" || sub != memberUserID {
				t.Errorf("stream query=%q sub=%q", r.URL.RawQuery, sub)
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = fmt.Fprintln(w, `{"event":{"seq":"43"}}`)
			_ = http.NewResponseController(w).Flush()
			<-next
			_, _ = fmt.Fprintln(w, `{"event":{"seq":"44"}}`)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/agents" {
			id := "chat-" + sub
			owners[id] = sub
			_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/agents/chat-") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/agents/"), "/")
			if owners[parts[0]] != sub {
				http.Error(w, "wrong owner", http.StatusForbidden)
				return
			}
		}
		_, _ = fmt.Fprintf(w, `{"subscriber":%q}`, sub)
	}))
	defer upstream.Close()

	h := fullGatewayHandler(t, upstream.URL, true, true)
	createBody := `{"client":"codex","credentialSource":"account"}`

	// Both admin and member create and access their own account-backed chats without X-Forge-Subscriber-Token.
	for _, tc := range []struct{ id, role string }{
		{adminUserID, "admin"},
		{memberUserID, "member"},
	} {
		// Include another subscriber's valid token and an invalid token to prove they are ignored.
		ignoreProof := func(hdr http.Header) {
			hdr.Set("X-Forge-Subscriber-Token", aliceToken)
			hdr.Add("X-Forge-Subscriber-Token", "invalid-proof")
		}
		got := checkResponse(t, h, gatewayRequest("POST", "/v1/agents", createBody, tc.id, tc.role, ignoreProof), http.StatusOK)
		if got != fmt.Sprintf(`{"id":"chat-%s"}`, tc.id) {
			t.Fatalf("create response for %s = %s", tc.role, got)
		}
		for _, route := range []struct{ method, path, body string }{
			{"GET", "/v1/agents", ""},
			{"GET", "/v1/agents/chat-" + tc.id, ""},
			{"GET", "/v1/agents/chat-" + tc.id + "/events", ""},
			{"POST", "/v1/agents/chat-" + tc.id + "/messages", `{"text":"hi"}`},
			{"POST", "/v1/agents/chat-" + tc.id + "/inputs/req1", `{"answer":"ok"}`},
			{"POST", "/v1/agents/chat-" + tc.id + "/stop", `{}`},
		} {
			got := checkResponse(t, h, gatewayRequest(route.method, route.path, route.body, tc.id, tc.role, ignoreProof), http.StatusOK)
			if got != fmt.Sprintf(`{"subscriber":%q}`, tc.id) {
				t.Fatalf("%s %s (%s) = %s", route.method, route.path, tc.role, got)
			}
		}
	}

	// Cross-user isolation: member cannot touch admin's chat even when supplying admin's or alice's token.
	checkResponse(t, h, gatewayRequest("POST", "/v1/agents/chat-"+adminUserID+"/messages", `{}`, memberUserID, "member", func(hdr http.Header) {
		hdr.Set("X-Forge-Subscriber-Token", aliceToken)
	}), http.StatusForbidden)

	// Verify streaming for gateway member.
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/agents/stream-chat/stream?after=42", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+gatewayToken)
	req.Header.Set("X-Forge-User-Id", memberUserID)
	req.Header.Set("X-Forge-User-Role", "member")
	req.Header.Set("X-Forge-Subscriber-Token", aliceToken)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gateway stream status = %d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "{\"event\":{\"seq\":\"43\"}}\n" {
		t.Fatalf("first stream line = %q, %v", line, err)
	}
	close(next)
	line, err = reader.ReadString('\n')
	if err != nil || line != "{\"event\":{\"seq\":\"44\"}}\n" {
		t.Fatalf("second stream line = %q, %v", line, err)
	}
}

func TestGatewayPairedWorkerDispatch(t *testing.T) {
	type observed struct {
		path, query, op, sub string
	}
	var seen []observed
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, forbidden := range []string{
			"Authorization", "X-Forge-Subscriber-Token", "X-Forge-User-Id", "X-Forge-User-Role",
			"Grpc-Metadata-X-Forge-Subscriber", "Grpc-Metadata-X-Forge-User-Id",
		} {
			if r.Header.Get(forbidden) != "" {
				t.Errorf("worker received forbidden header %s", forbidden)
			}
		}
		seen = append(seen, observed{
			path:  r.URL.Path,
			query: r.URL.RawQuery,
			op:    r.Header.Get("X-Forge-Operator"),
			sub:   r.Header.Get("X-Forge-Subscriber"),
		})
		switch {
		case strings.Contains(r.URL.Path, "/sign-in"):
			_, _ = io.WriteString(w, `{"phase":"pending","instruction":"Approve worker"}`)
		case r.URL.Path == "/v1/clients":
			_, _ = io.WriteString(w, `{"clients":[{"client":"codex","source":"account","state":"ready","canSignIn":true}]}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer worker.Close()
	workerURL, _ := url.Parse(worker.URL)

	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("paired worker request reached default upstream")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer legacy.Close()

	// Note: even without default Delegation.Token, paired worker dispatch works for gateway users.
	h := fullGatewayHandler(t, legacy.URL, false, false, func(p *web.AgentProxy) {
		p.Dispatch = func(machine string, r *http.Request) (*http.Response, error) {
			if machine != workerA {
				return nil, web.ErrMachineOffline
			}
			r.URL.Scheme, r.URL.Host = workerURL.Scheme, workerURL.Host
			return http.DefaultTransport.RoundTrip(r)
		}
	})

	spoofProof := func(hdr http.Header) { hdr.Set("X-Forge-Subscriber-Token", aliceToken) }

	// Admin setup on paired worker sends X-Forge-Operator=true and X-Forge-Subscriber=<adminUserID>.
	checkNoStoreResponse(t, h, gatewayRequest("POST", workerPath(workerA, "/clients/codex/sign-in/start"), "", adminUserID, "admin", spoofProof), http.StatusOK)
	checkNoStoreResponse(t, h, gatewayRequest("PUT", workerPath(workerA, "/clients/codex/source"), `{"source":"saved"}`, adminUserID, "admin", spoofProof), http.StatusOK)
	// Admin agent turn on paired worker sends X-Forge-Subscriber=<adminUserID> and NO X-Forge-Operator.
	checkResponse(t, h, gatewayRequest("POST", workerPath(workerA, "/agents"), `{"client":"codex","credentialSource":"account"}`, adminUserID, "admin", spoofProof), http.StatusOK)

	// Member client readiness and agent turn on paired worker send X-Forge-Subscriber=<memberUserID> and NO X-Forge-Operator.
	checkNoStoreResponse(t, h, gatewayRequest("GET", workerPath(workerA, "/clients?source=account"), "", memberUserID, "member", spoofProof), http.StatusOK)
	checkResponse(t, h, gatewayRequest("POST", workerPath(workerA, "/agents/a1/messages"), `{"text":"hi"}`, memberUserID, "member", spoofProof), http.StatusOK)

	// Member operator setup on paired worker is rejected with 403 before dispatch.
	before := len(seen)
	checkResponse(t, h, gatewayRequest("POST", workerPath(workerA, "/clients/codex/sign-in/start"), "", memberUserID, "member", spoofProof), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("PUT", workerPath(workerA, "/clients/codex/key"), `{"key":"k"}`, memberUserID, "member", spoofProof), http.StatusForbidden)
	if len(seen) != before {
		t.Fatal("member setup reached paired worker")
	}

	want := []observed{
		{path: "/v1/clients/codex/sign-in/start", op: "true", sub: adminUserID},
		{path: "/v1/clients/codex/source", op: "true", sub: adminUserID},
		{path: "/v1/agents", op: "", sub: adminUserID},
		{path: "/v1/clients", query: "source=account", op: "", sub: memberUserID},
		{path: "/v1/agents/a1/messages", op: "", sub: memberUserID},
	}
	if len(seen) != len(want) {
		t.Fatalf("worker observations = %+v, want %+v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("worker observation[%d] = %+v, want %+v", i, seen[i], want[i])
		}
	}
}

func TestGatewayMetadataMachinesAndSubscriberEnrollment(t *testing.T) {
	h := fullGatewayHandler(t, unusedAgents, true, true)

	// Metadata works for admin and member over both legacy and machine-qualified routes.
	for _, tc := range []struct{ id, role, path string }{
		{adminUserID, "admin", "/v1/chat-metadata"},
		{memberUserID, "member", "/v1/chat-machines/" + workerA + "/chat-metadata"},
	} {
		checkResponse(t, h, gatewayRequest("PATCH", tc.path+"/c1", `{"archived":true}`, tc.id, tc.role), http.StatusOK)
		got := checkResponse(t, h, gatewayRequest("GET", tc.path, "", tc.id, tc.role), http.StatusOK)
		if !strings.Contains(got, `"archived":true`) {
			t.Fatalf("GET %s (%s) = %s", tc.path, tc.role, got)
		}
	}

	// Machine directory works for admin and member; CRUD works for admin and returns 403 for member.
	for _, tc := range []struct{ id, role string }{{adminUserID, "admin"}, {memberUserID, "member"}} {
		checkResponse(t, h, gatewayRequest("GET", "/v1/chat-machines", "", tc.id, tc.role), http.StatusOK)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, gatewayRequest("POST", "/v1/machines", `{"name":"Admin worker"}`, adminUserID, "admin"))
	if w.Code != http.StatusOK {
		t.Fatalf("admin POST /v1/machines = %d %s", w.Code, w.Body)
	}
	var enrolled pb.MachineEnrollment
	if err := protojson.Unmarshal(w.Body.Bytes(), &enrolled); err != nil || enrolled.MachineId == "" {
		t.Fatalf("unmarshal enrollment: %v", err)
	}
	checkResponse(t, h, gatewayRequest("GET", "/v1/machines", "", adminUserID, "admin"), http.StatusOK)
	checkResponse(t, h, gatewayRequest("POST", "/v1/machines/"+enrolled.MachineId+"/retry", "", adminUserID, "admin"), http.StatusOK)
	checkResponse(t, h, gatewayRequest("POST", "/v1/machines", `{"name":"Denied"}`, memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("GET", "/v1/machines", "", memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("POST", "/v1/machines/"+enrolled.MachineId+"/retry", "", memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("DELETE", "/v1/machines/"+enrolled.MachineId, "", memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("DELETE", "/v1/machines/"+enrolled.MachineId, "", adminUserID, "admin"), http.StatusOK)

	// Subscriber enrollment: admin allowed, member gets 403 on operator routes and 200 on redeem.
	checkResponse(t, h, gatewayRequest("POST", subscribersPath, `{}`, adminUserID, "admin"), http.StatusOK)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, gatewayRequest("POST", invitesPath, `{"subscriberId":"gw_sub_1"}`, adminUserID, "admin"))
	if w.Code != http.StatusOK {
		t.Fatalf("admin POST /v1/subscriber-invites = %d %s", w.Code, w.Body)
	}
	var inv map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &inv); err != nil || inv["inviteCode"] == "" {
		t.Fatalf("unexpected invite response: %s", w.Body)
	}
	checkResponse(t, h, gatewayRequest("POST", subscribersPath, `{}`, memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("POST", invitesPath, `{"subscriberId":"gw_sub_2"}`, memberUserID, "member"), http.StatusForbidden)
	checkResponse(t, h, gatewayRequest("POST", redeemPath, fmt.Sprintf(`{"inviteCode":%q}`, inv["inviteCode"]), memberUserID, "member"), http.StatusOK)
}

func TestGatewayFailsClosedWithoutDelegationToken(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	h := fullGatewayHandler(t, upstream.URL, true, false)
	for _, tc := range []struct{ method, path, body, userID, role string }{
		{"GET", "/v1/clients", "", memberUserID, "member"},
		{"GET", "/v1/clients?source=account", "", memberUserID, "member"},
		{"POST", "/v1/agents", `{"client":"codex"}`, memberUserID, "member"},
		{"POST", "/v1/agents", `{"client":"codex","credentialSource":"account"}`, adminUserID, "admin"},
		{"POST", "/v1/clients/codex/sign-in/start", "", adminUserID, "admin"},
		{"PUT", "/v1/clients/codex/source", `{"source":"saved"}`, adminUserID, "admin"},
	} {
		checkResponse(t, h, gatewayRequest(tc.method, tc.path, tc.body, tc.userID, tc.role), http.StatusServiceUnavailable)
	}
	if calls != 0 {
		t.Fatalf("default upstream received %d calls without Delegation.Token", calls)
	}

	// Metadata and machine directory still work without Delegation.Token.
	checkResponse(t, h, gatewayRequest("GET", "/v1/chat-metadata", "", memberUserID, "member"), http.StatusOK)
	checkResponse(t, h, gatewayRequest("GET", "/v1/chat-machines", "", memberUserID, "member"), http.StatusOK)
}

func TestGatewayHeaderSpoofingAndLegacyIsolation(t *testing.T) {
	var upstreamSub, upstreamOp string
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		upstreamSub = r.Header.Get("X-Forge-Subscriber")
		upstreamOp = r.Header.Get("X-Forge-Operator")
		_, _ = io.WriteString(w, `{"id":"ok"}`)
	}))
	defer upstream.Close()

	// Without gateway configured, gateway bearer is rejected everywhere.
	disabled, _ := handler(t, upstream.URL, delegated(t))
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/v1/chat-metadata", ""},
		{"GET", "/v1/agents", ""},
		{"GET", "/v1/clients", ""},
		{"POST", "/v1/clients/codex/sign-in/start", ""},
		{"POST", subscribersPath, `{}`},
	} {
		checkResponse(t, disabled, gatewayRequest(tc.method, tc.path, tc.body, adminUserID, "admin"), http.StatusUnauthorized)
	}

	h := fullGatewayHandler(t, upstream.URL, true, true)

	// Spoofed identity headers on chat bearer never grant operator access or bind subscriber subject.
	spoofAdmin := func(hdr http.Header) {
		hdr.Set("X-Forge-User-Id", adminUserID)
		hdr.Set("X-Forge-User-Role", "admin")
		hdr.Set("Grpc-Metadata-X-Forge-User-Id", adminUserID)
		hdr.Set("Grpc-Metadata-X-Forge-User-Role", "admin")
	}
	r := request("POST", "/v1/agents", `{"client":"codex"}`, browserToken)
	spoofAdmin(r.Header)
	checkResponse(t, h, r, http.StatusOK)
	if upstreamSub != "" || upstreamOp != "" {
		t.Fatalf("chat bearer trusted spoofed gateway headers: op=%q sub=%q", upstreamOp, upstreamSub)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/clients/codex/sign-in/start", ""},
		{"PUT", "/v1/clients/codex/source", `{"source":"saved"}`},
		{"POST", "/v1/machines", `{"name":"spoof"}`},
		{"POST", subscribersPath, `{}`},
		{"POST", invitesPath, `{"subscriberId":"spoof_1"}`},
	} {
		req := request(tc.method, tc.path, tc.body, browserToken)
		spoofAdmin(req.Header)
		checkResponse(t, h, req, http.StatusUnauthorized)
	}

	// Spoofed identity headers on operator bearer never bind subscriber subject or unlock chat-only routes.
	before := calls
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/v1/clients/codex/sign-in/start", "", http.StatusForbidden},
		{"GET", "/v1/clients?source=account", "", http.StatusForbidden},
		{"GET", "/v1/agents", "", http.StatusUnauthorized},
		{"GET", "/v1/chat-metadata", "", http.StatusUnauthorized},
	} {
		req := request(tc.method, tc.path, tc.body, operatorToken)
		spoofAdmin(req.Header)
		checkResponse(t, h, req, tc.want)
	}

	// Malformed, missing, duplicate, or Grpc-Metadata-only gateway headers are rejected with 401.
	badRequests := []*http.Request{
		gatewayRequest("GET", "/v1/agents", "", "", "admin"),
		gatewayRequest("GET", "/v1/agents", "", "bad/id", "admin"),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, ""),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, "Admin"),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, "owner"),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, "admin", func(hdr http.Header) {
			hdr.Add("X-Forge-User-Id", memberUserID)
		}),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, "admin", func(hdr http.Header) {
			hdr.Add("X-Forge-User-Role", "member")
		}),
		gatewayRequest("GET", "/v1/agents", "", adminUserID, "admin", func(hdr http.Header) {
			hdr.Add("Authorization", "Bearer "+gatewayToken)
		}),
		gatewayRequest("GET", "/v1/agents", "", "", "", func(hdr http.Header) {
			hdr.Set("Grpc-Metadata-X-Forge-User-Id", adminUserID)
			hdr.Set("Grpc-Metadata-X-Forge-User-Role", "admin")
		}),
		request("GET", "/v1/agents", "", ""),
	}
	badRequests[len(badRequests)-1].Header.Set("Grpc-Metadata-Authorization", "Bearer "+gatewayToken)
	badRequests[len(badRequests)-1].Header.Set("X-Forge-User-Id", adminUserID)
	badRequests[len(badRequests)-1].Header.Set("X-Forge-User-Role", "admin")

	for _, req := range badRequests {
		checkResponse(t, h, req, http.StatusUnauthorized)
	}
	if calls != before {
		t.Fatalf("rejected spoofed/malformed requests reached upstream (%d -> %d)", before, calls)
	}
}
