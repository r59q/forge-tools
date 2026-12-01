package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type anthropicResponse struct{ next http.RoundTripper }

func (f anthropicResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.anthropic.com" {
		return f.next.RoundTrip(req)
	}
	status := http.StatusUnauthorized
	switch req.Header.Get("x-api-key") {
	case "competing-client", "claude-synthetic-saved", "claude-synthetic-replacement":
		if req.Method == http.MethodGet && req.URL.Path == "/v1/models" && req.Header.Get("anthropic-version") == "2023-06-01" {
			status = http.StatusOK
		}
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("synthetic-private-diagnostic")), Header: make(http.Header)}, nil
}

func fakeAnthropic(t *testing.T) {
	t.Helper()
	actual := http.DefaultTransport
	http.DefaultTransport = anthropicResponse{next: actual}
	t.Cleanup(func() { http.DefaultTransport = actual })
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "synthetic-competing-oauth")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "synthetic-competing-auth")
	t.Setenv("ANTHROPIC_BASE_URL", "https://invalid.example")
	t.Setenv("CLAUDE_CONFIG_DIR", "/unselected/profile")
}
