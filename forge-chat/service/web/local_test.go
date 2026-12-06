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
