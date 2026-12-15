package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

func TestLocalAgentsOnlyServesChatOperations(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("rejected operation reached local Agents")
	}))
	defer local.Close()
	target, _ := url.Parse(local.URL)
	h := web.LocalAgents(target, forgeauth.StaticToken("local-agents"), nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/v1/connections"}, {"GET", "/v1/agents/bad.id"}, {"GET", "/v1/agents/x%2fstream"},
		{"GET", "/v1/agents/../machines"}, {"HEAD", "/v1/agents"}, {"PUT", "/v1/clients/unknown/key"},
		{"GET", "/v1/clients?token=private"}, {"DELETE", "/v1/agents/one"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code < 400 || strings.Contains(w.Body.String(), "private") || w.Header().Get("Location") != "" {
			t.Errorf("unexpected response to %s: %d", tc.method, w.Code)
		}
	}
}

func TestLocalAgentsForwardsAgySetupAndRejectsUnknownClient(t *testing.T) {
	var seen []string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-delegation" {
			t.Errorf("%s %s used unexpected authorization", r.Method, r.URL.RequestURI())
		}
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" op="+r.Header.Get("X-Forge-Operator")+" sub="+r.Header.Get("X-Forge-Subscriber"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer local.Close()
	target, _ := url.Parse(local.URL)
	h := web.LocalAgents(target, forgeauth.StaticToken("local-agents"), forgeauth.StaticToken("local-delegation"))

	allowed := []struct{ method, path, op, sub string }{
		{"GET", "/v1/clients", "true", ""},
		{"GET", "/v1/clients?source=account", "", "alice"},
		{"POST", "/v1/clients/agy/key/verify", "true", ""},
		{"PUT", "/v1/clients/agy/key", "true", ""},
		{"DELETE", "/v1/clients/agy/key", "true", ""},
		{"PUT", "/v1/clients/agy/source", "true", ""},
		{"POST", "/v1/clients/agy/sign-in/start", "true", "alice"},
		{"GET", "/v1/clients/agy/sign-in", "true", "alice"},
		{"POST", "/v1/clients/agy/sign-in/cancel", "true", "alice"},
		{"POST", "/v1/clients/agy/sign-in/sign-out", "true", "alice"},
	}
	for _, tc := range allowed {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.op != "" {
			r.Header.Set("X-Forge-Operator", tc.op)
		}
		if tc.sub != "" {
			r.Header.Set("X-Forge-Subscriber", tc.sub)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d, want 200", tc.method, tc.path, w.Code)
		}
	}
	if len(seen) != len(allowed) {
		t.Fatalf("forwarded %d requests, want %d", len(seen), len(allowed))
	}

	before := len(seen)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/v1/clients/other/sign-in/start"},
		{"HEAD", "/v1/clients/agy/sign-in"},
		{"GET", "/v1/clients/agy/sign-in?source=account"},
		{"GET", "/v1/clients/agy/key"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Errorf("%s %s returned %d, want error", tc.method, tc.path, w.Code)
		}
	}
	if len(seen) != before {
		t.Fatal("rejected agy or unknown setup route reached local Agents")
	}
}
