package web_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCLISetupRoutesRequireOperatorAndProjectPublicFields(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+delegateToken || r.Header.Get("X-Forge-Operator") != "true" {
			t.Errorf("invalid operator authority on %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("X-Private", privateOutput)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/cli" {
			_, _ = fmt.Fprintf(w, `{"clients":[{"client":"codex","version":"0.169.0","bundledVersion":"0.169.0","managed":false,"updating":false,"canUpdate":true,"internalPath":%q}]}`, privateOutput)
			return
		}
		_, _ = fmt.Fprintf(w, `{"client":"codex","version":"0.180.0","bundledVersion":"0.169.0","managed":true,"updating":false,"canUpdate":true,"stdout":%q}`, privateOutput)
	}))
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))

	routes := []struct{ method, path string }{
		{http.MethodGet, "/v1/cli"},
		{http.MethodPost, "/v1/cli/codex/update"},
		{http.MethodDelete, "/v1/cli/codex"},
	}
	for _, route := range routes {
		before := calls
		for _, bearer := range []string{"", browserToken, delegateToken} {
			checkResponse(t, h, request(route.method, route.path, "", bearer), http.StatusUnauthorized)
		}
		checkResponse(t, h, request(route.method, route.path+"?extra=1", "", operatorToken), http.StatusBadRequest)
		if route.method != http.MethodGet {
			r := request(route.method, route.path, `{"untrusted":true}`, operatorToken)
			r.Header.Set("Origin", "https://foreign.example")
			checkResponse(t, h, r, http.StatusForbidden)
		}
		if calls != before {
			t.Fatalf("unauthorized request on %s %s reached Agents", route.method, route.path)
		}
		body := checkResponse(t, h, request(route.method, route.path, "", operatorToken), http.StatusOK)
		if !strings.Contains(body, `"codex"`) || strings.Contains(body, "internalPath") || strings.Contains(body, "stdout") {
			t.Fatalf("unexpected CLI response projection for %s %s: %s", route.method, route.path, body)
		}
		if calls != before+1 {
			t.Fatalf("expected 1 upstream call for %s %s", route.method, route.path)
		}
	}

	// Unknown clients are rejected before forwarding.
	before := calls
	checkResponse(t, h, request(http.MethodPost, "/v1/cli/unknown/update", "", operatorToken), http.StatusNotFound)
	checkResponse(t, h, request(http.MethodDelete, "/v1/cli/unknown", "", operatorToken), http.StatusNotFound)
	if calls != before {
		t.Fatal("unknown CLI client reached Agents")
	}
	_ = io.Discard
}
