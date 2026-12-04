package web_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	invitesPath  = "/v1/subscriber-invites"
	redeemPath   = invitesPath + "/redeem"
	enrolledID   = "New_Account-1"
	createInvite = `{"subscriberId":"` + enrolledID + `"}`
	unusedAgents = "http://127.0.0.1"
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
