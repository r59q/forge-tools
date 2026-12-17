package web_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	subscribersPath = "/v1/subscribers"
	invitesPath     = "/v1/subscriber-invites"
	redeemPath      = invitesPath + "/redeem"
	enrolledID      = "New_Account-1"
	createInvite    = `{"subscriberId":"` + enrolledID + `"}`
	unusedAgents    = "http://127.0.0.1"
)

func enrollmentHandler(t *testing.T, upstream, dir string) http.Handler {
	t.Helper()
	legacy := fmt.Sprintf(`{"alice":"%x"}`, sha256.Sum256([]byte(aliceToken)))
	registry, err := subscribers.Open(t.Context(), dir, strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := registry.Close(); err != nil {
			t.Error(err)
		}
	})
	h, _ := handler(t, upstream, func(p *web.AgentProxy) {
		p.Delegation = web.Delegation{
			Operator:    forgeauth.StaticToken(operatorToken),
			Token:       forgeauth.StaticToken(delegateToken),
			Subscribers: registry,
		}
	})
	return h
}

func rejectEnrollment(t *testing.T, h http.Handler, r *http.Request, status int, secrets ...string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Errorf("%s %s returned %d, want %d", r.Method, r.URL.Path, w.Code, status)
	}
	if w.Header().Get("Location") != "" || w.Header().Get("Content-Type") == "application/json" {
		t.Error("enrollment error had a redirect or credential response")
	}
	for _, secret := range secrets {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			t.Error("enrollment error exposed a credential")
		}
	}
}

func enrollmentSecret(t *testing.T, h http.Handler, r *http.Request, field string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Location") != "" {
		t.Fatalf("expected an uncached JSON response, got status %d", w.Code)
	}
	var data map[string]string
	if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data) != 1 || data[field] == "" {
		t.Fatalf("expected a response containing only %s", field)
	}
	return data[field]
}

func issueThroughHandler(t *testing.T, h http.Handler) string {
	t.Helper()
	r := request("POST", invitesPath, createInvite, operatorToken)
	r.Header.Set("Origin", "http://"+r.Host)
	return enrollmentSecret(t, h, r, "inviteCode")
}

func TestInviteCreationChecksAuthorityBeforeReservingID(t *testing.T) {
	h := enrollmentHandler(t, unusedAgents, t.TempDir())
	for _, bearer := range []string{"", browserToken, delegateToken, "invalid"} {
		r := accessRequest("POST", invitesPath, createInvite, bearer, aliceToken)
		rejectEnrollment(t, h, r, http.StatusUnauthorized, aliceToken)
	}
	rejectEnrollment(t, h, request("POST", invitesPath, createInvite, ""), http.StatusUnauthorized)
	r := request("POST", invitesPath, createInvite, operatorToken)
	r.Header.Add("Authorization", "Bearer "+browserToken)
	rejectEnrollment(t, h, r, http.StatusUnauthorized)
	r = request("POST", invitesPath, createInvite, operatorToken)
	r.Header.Set("Origin", "https://foreign.example")
	rejectEnrollment(t, h, r, http.StatusForbidden)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", invitesPath, http.StatusMethodNotAllowed},
		{"POST", invitesPath + "/", http.StatusNotFound},
		{"POST", "/v1/%73ubscriber-invites", http.StatusNotFound},
		{"POST", invitesPath + "?", http.StatusBadRequest},
		{"POST", invitesPath + "?subscriberId=alice", http.StatusBadRequest},
	} {
		rejectEnrollment(t, h, request(tc.method, tc.path, createInvite, operatorToken), tc.status)
	}
	for _, body := range []string{"{}", "null", `{"subscriberId":"bad/id"}`, createInvite + `{}`} {
		rejectEnrollment(t, h, request("POST", invitesPath, body, operatorToken), http.StatusBadRequest)
	}
	code := issueThroughHandler(t, h)
	rejectEnrollment(t, h, request("POST", invitesPath, createInvite, operatorToken), http.StatusConflict, code)
	rejectEnrollment(t, h, request("POST", invitesPath, `{"subscriberId":"alice"}`, operatorToken), http.StatusConflict)
}

func TestInviteRedemptionChecksBeforeConsumingCode(t *testing.T) {
	h := enrollmentHandler(t, unusedAgents, t.TempDir())
	code := issueThroughHandler(t, h)
	body := fmt.Sprintf(`{"inviteCode":%q}`, code)
	for _, bearer := range []string{"", "invalid", delegateToken} {
		r := accessRequest("POST", redeemPath, body, bearer, aliceToken)
		rejectEnrollment(t, h, r, http.StatusUnauthorized, code)
	}
	r := request("POST", redeemPath, body, browserToken)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rejectEnrollment(t, h, r, http.StatusForbidden, code)
	rejectEnrollment(t, h, request("GET", redeemPath, body, browserToken), http.StatusMethodNotAllowed, code)
	r = request("POST", redeemPath+"?inviteCode="+code, body, browserToken)
	rejectEnrollment(t, h, r, http.StatusBadRequest, code)
	for _, malformed := range []string{
		"", `{}`, `{"inviteCode":42}`, `{"inviteCode":null}`, `{"inviteCode":"unknown"}`, body + `{}`,
		fmt.Sprintf(`{"inviteCode":%q,"subscriberId":"alice"}`, code),
		fmt.Sprintf(`{"inviteCode":"unknown","inviteCode":%q}`, code),
	} {
		r := request("POST", redeemPath, malformed, browserToken)
		rejectEnrollment(t, h, r, http.StatusBadRequest, code)
	}
	r = request("POST", redeemPath, body, browserToken)
	r.Header.Set("Origin", "http://"+r.Host)
	token := enrollmentSecret(t, h, r, "subscriberToken")
	if token == code {
		t.Fatal("redemption returned the invite as a subscriber token")
	}
}

func TestExpiredInviteCanBeReissuedThroughHandler(t *testing.T) {
	dir := t.TempDir()
	h := enrollmentHandler(t, unusedAgents, dir)
	old := issueThroughHandler(t, h)
	db, err := sql.Open("sqlite", filepath.Join(dir, "subscribers.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), "UPDATE subscribers SET expires = 0 WHERE id = ?", enrolledID); err != nil {
		t.Fatal(err)
	}
	r := request("POST", redeemPath, fmt.Sprintf(`{"inviteCode":%q}`, old), browserToken)
	rejectEnrollment(t, h, r, http.StatusBadRequest, old)
	fresh := issueThroughHandler(t, h)
	if fresh == old {
		t.Fatal("reissue returned the expired code")
	}
}

func TestRedeemedSubscriberCanAccessAccountAndSignIn(t *testing.T) {
	const signIn = "/v1/clients/codex/sign-in/start"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+delegateToken ||
			r.Header.Get("X-Forge-Subscriber") != enrolledID || r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("Agents did not receive only the verified subscriber assertion")
		}
		switch r.URL.Path {
		case "/v1/agents":
			if r.Header.Get("X-Forge-Operator") != "" {
				t.Error("chat bearer gained operator authority")
			}
			_, _ = io.WriteString(w, `{"id":"created"}`)
		case signIn:
			if r.Header.Get("X-Forge-Operator") != "true" {
				t.Error("sign-in lacked the operator assertion")
			}
			_, _ = io.WriteString(w, `{"phase":"pending"}`)
		default:
			t.Error("unexpected request reached Agents")
		}
	}))
	defer upstream.Close()
	h := enrollmentHandler(t, upstream.URL, t.TempDir())
	code := issueThroughHandler(t, h)
	body := fmt.Sprintf(`{"inviteCode":%q}`, code)
	r := request("POST", redeemPath, body, operatorToken)
	token := enrollmentSecret(t, h, r, "subscriberToken")
	rejectEnrollment(t, h, request("POST", redeemPath, body, browserToken), http.StatusBadRequest, code, token)
	rejectEnrollment(t, h, request("POST", invitesPath, createInvite, operatorToken), http.StatusConflict, code, token)
	const account = `{"client":"codex","credentialSource":"account"}`
	checkResponse(t, h, accessRequest("POST", "/v1/agents", account, browserToken, code), http.StatusForbidden)
	checkResponse(t, h, accessRequest("POST", "/v1/agents", account, browserToken, token), http.StatusOK)
	checkResponse(t, h, accessRequest("POST", signIn, "", browserToken, token), http.StatusUnauthorized)
	checkResponse(t, h, accessRequest("POST", signIn, "", operatorToken, ""), http.StatusForbidden)
	checkResponse(t, h, accessRequest("POST", signIn, "", operatorToken, token), http.StatusOK)
}

func provisionThroughHandler(t *testing.T, h http.Handler, body string) (string, string) {
	t.Helper()
	r := request("POST", subscribersPath, body, operatorToken)
	r.Header.Set("Origin", "http://"+r.Host)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Location") != "" {
		t.Fatalf("expected uncached JSON provisioning response, got status %d (%s)", w.Code, w.Body.String())
	}
	var data map[string]string
	if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data) != 2 {
		t.Fatalf("expected only subscriberId and subscriberToken, got %s", w.Body.String())
	}
	id, token := data["subscriberId"], data["subscriberToken"]
	if !store.ValidID(id) {
		t.Fatalf("provisioned invalid subscriberId %q", id)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Fatalf("provisioned invalid 256-bit subscriberToken")
	}
	if strings.Contains(fmt.Sprint(w.Header()), token) {
		t.Fatal("provisioned token appeared in response headers")
	}
	return id, token
}

func TestDirectProvisioningChecksAuthorityAndRequestHygiene(t *testing.T) {
	h := enrollmentHandler(t, unusedAgents, t.TempDir())
	for _, bearer := range []string{"", browserToken, delegateToken, "invalid"} {
		r := accessRequest("POST", subscribersPath, `{}`, bearer, aliceToken)
		rejectEnrollment(t, h, r, http.StatusUnauthorized, aliceToken)
	}
	for _, extra := range []string{browserToken, operatorToken} {
		r := request("POST", subscribersPath, `{}`, operatorToken)
		r.Header.Add("Authorization", "Bearer "+extra)
		rejectEnrollment(t, h, r, http.StatusUnauthorized, operatorToken, browserToken)
	}
	// Even if chat and operator tokens coincide, the chat bearer must never gain operator authority.
	coinciding, _ := handler(t, unusedAgents, func(p *web.AgentProxy) {
		p.Delegation = web.Delegation{
			Operator: forgeauth.StaticToken(browserToken),
			Token:    forgeauth.StaticToken(delegateToken),
		}
	})
	rejectEnrollment(t, coinciding, request("POST", subscribersPath, `{}`, browserToken), http.StatusUnauthorized)

	r := request("POST", subscribersPath, `{}`, operatorToken)
	r.Header.Set("Origin", "https://foreign.example")
	rejectEnrollment(t, h, r, http.StatusForbidden)
	r = request("POST", subscribersPath, `{}`, operatorToken)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rejectEnrollment(t, h, r, http.StatusForbidden)

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", subscribersPath, http.StatusMethodNotAllowed},
		{"POST", subscribersPath + "/", http.StatusNotFound},
		{"POST", "/v1//subscribers", http.StatusNotFound},
		{"POST", "/v1/./subscribers", http.StatusNotFound},
		{"POST", "/v1/%73ubscribers", http.StatusNotFound},
		{"POST", subscribersPath + "?", http.StatusBadRequest},
		{"POST", subscribersPath + "?subscriberId=alice", http.StatusBadRequest},
	} {
		rejectEnrollment(t, h, request(tc.method, tc.path, `{}`, operatorToken), tc.status)
	}

	for _, body := range []string{
		"null", "[]", "42", "{", `{}{}`,
		`{"subscriberId":""}`, `{"subscriberId":null}`, `{"subscriberId":42}`,
		`{"subscriberId":"bad/id"}`, `{"other":"x"}`,
		`{"subscriberId":"ok","extra":"x"}`,
		`{"subscriberId":"first","subscriberId":"second"}`,
		`{"subscriberId":"ok"}{}`,
	} {
		rejectEnrollment(t, h, request("POST", subscribersPath, body, operatorToken), http.StatusBadRequest)
	}

	// Unavailable or read-only registry returns 503.
	noRegistry, _ := handler(t, unusedAgents, func(p *web.AgentProxy) {
		p.Delegation = web.Delegation{Operator: forgeauth.StaticToken(operatorToken)}
	})
	for _, body := range []string{"", `{}`, `{"subscriberId":"valid"}`} {
		rejectEnrollment(t, noRegistry, request("POST", subscribersPath, body, operatorToken), http.StatusServiceUnavailable)
	}
	legacyOnly, _ := handler(t, unusedAgents, delegated(t))
	rejectEnrollment(t, legacyOnly, request("POST", subscribersPath, `{}`, operatorToken), http.StatusServiceUnavailable)
	rejectEnrollment(t, legacyOnly, request("POST", subscribersPath, `{"subscriberId":"fresh"}`, operatorToken), http.StatusServiceUnavailable)
	rejectEnrollment(t, legacyOnly, request("POST", subscribersPath, `{"subscriberId":"alice"}`, operatorToken), http.StatusConflict, aliceToken)

	// Conflicts against legacy, pending invite, and already enrolled IDs.
	pendingCode := issueThroughHandler(t, h)
	rejectEnrollment(t, h, request("POST", subscribersPath, `{"subscriberId":"alice"}`, operatorToken), http.StatusConflict, aliceToken)
	rejectEnrollment(t, h, request("POST", subscribersPath, createInvite, operatorToken), http.StatusConflict, pendingCode)

	autoID1, autoToken1 := provisionThroughHandler(t, h, "")
	autoID2, autoToken2 := provisionThroughHandler(t, h, `{}`)
	if autoID1 == autoID2 || autoToken1 == autoToken2 {
		t.Fatal("auto-generated subscriber provisioning collided")
	}
	explicitID, explicitToken := provisionThroughHandler(t, h, `{"subscriberId":"Direct_Acct-1"}`)
	if explicitID != "Direct_Acct-1" {
		t.Fatalf("unexpected explicit subscriberId %q", explicitID)
	}
	rejectEnrollment(t, h, request("POST", subscribersPath, `{"subscriberId":"Direct_Acct-1"}`, operatorToken), http.StatusConflict, explicitToken)
	rejectEnrollment(t, h, request("POST", invitesPath, `{"subscriberId":"Direct_Acct-1"}`, operatorToken), http.StatusConflict, explicitToken)
}

func TestDirectlyProvisionedSubscriberAccessAndIsolation(t *testing.T) {
	const signIn = "/v1/clients/codex/sign-in/start"
	var seenSubject string
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		seenSubject = r.Header.Get("X-Forge-Subscriber")
		wantAuth := "Bearer " + upstreamToken
		if seenSubject != "" || r.Header.Get("X-Forge-Operator") != "" {
			wantAuth = "Bearer " + delegateToken
		}
		if r.Header.Get("Authorization") != wantAuth || r.Header.Get("X-Forge-Subscriber-Token") != "" ||
			r.Header.Get("Grpc-Metadata-X-Forge-Subscriber") != "" {
			t.Error("Agents did not receive only verified delegated assertions")
		}
		switch r.URL.Path {
		case "/v1/clients":
			if r.URL.RawQuery != "source=account" || seenSubject == "" {
				t.Errorf("unexpected clients request query=%q subject=%q", r.URL.RawQuery, seenSubject)
			}
			_, _ = io.WriteString(w, `{"clients":[{"client":"codex","source":"account","state":"ready","canSignIn":true}]}`)
		case signIn:
			if r.Header.Get("X-Forge-Operator") != "true" || seenSubject == "" {
				t.Error("sign-in lacked operator or subscriber assertion")
			}
			_, _ = io.WriteString(w, `{"phase":"pending"}`)
		case "/v1/agents":
			if r.Header.Get("X-Forge-Operator") != "" {
				t.Error("chat bearer gained operator authority")
			}
			if seenSubject == "" {
				http.Error(w, "Subscriber required", http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, `{"id":"created"}`)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
		}
	}))
	defer upstream.Close()

	h := enrollmentHandler(t, upstream.URL, t.TempDir())
	autoID, autoToken := provisionThroughHandler(t, h, `{}`)
	explicitID, explicitToken := provisionThroughHandler(t, h, `{"subscriberId":"Direct_Sub-2"}`)

	const accountBody = `{"client":"codex","credentialSource":"account"}`
	for _, sub := range []struct{ id, token string }{{autoID, autoToken}, {explicitID, explicitToken}} {
		seenSubject = ""
		checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", operatorToken, sub.token), http.StatusOK)
		if seenSubject != sub.id {
			t.Fatalf("account listing subject = %q, want %q", seenSubject, sub.id)
		}
		seenSubject = ""
		checkNoStoreResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", browserToken, sub.token), http.StatusOK)
		if seenSubject != sub.id {
			t.Fatalf("chat account listing subject = %q, want %q", seenSubject, sub.id)
		}
		seenSubject = ""
		checkNoStoreResponse(t, h, accessRequest("POST", signIn, "", operatorToken, sub.token), http.StatusOK)
		if seenSubject != sub.id {
			t.Fatalf("sign-in subject = %q, want %q", seenSubject, sub.id)
		}
		seenSubject = ""
		checkResponse(t, h, accessRequest("POST", "/v1/agents", accountBody, browserToken, sub.token), http.StatusOK)
		if seenSubject != sub.id {
			t.Fatalf("agent creation subject = %q, want %q", seenSubject, sub.id)
		}
	}

	// Chat-only callers still cannot provision, sign in, or forge another subscriber's identity.
	before := calls
	rejectEnrollment(t, h, accessRequest("POST", subscribersPath, `{}`, browserToken, autoToken), http.StatusUnauthorized, autoToken)
	checkResponse(t, h, accessRequest("POST", signIn, "", browserToken, autoToken), http.StatusUnauthorized)
	checkResponse(t, h, accessRequest("GET", "/v1/clients?source=account", "", browserToken, ""), http.StatusForbidden)
	checkResponse(t, h, accessRequest("POST", signIn, "", operatorToken, ""), http.StatusForbidden)
	checkResponse(t, h, accessRequest("POST", "/v1/agents", accountBody, browserToken, "invalid-proof"), http.StatusForbidden)
	if calls != before {
		t.Fatal("rejected request reached Agents")
	}
	checkResponse(t, h, accessRequest("POST", "/v1/agents", accountBody, browserToken, ""), http.StatusForbidden)
	if seenSubject != "" {
		t.Fatalf("omitted token forwarded subject %q", seenSubject)
	}
}
