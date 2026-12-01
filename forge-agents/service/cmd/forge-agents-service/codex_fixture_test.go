package main

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type openAIResponse struct{ next http.RoundTripper }

func (f openAIResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.openai.com" {
		return f.next.RoundTrip(req)
	}
	status := http.StatusUnauthorized
	switch req.Header.Get("Authorization") {
	case "Bearer client-credential", "Bearer codex-synthetic-saved", "Bearer codex-synthetic-replacement":
		if req.Method == http.MethodGet && req.URL.Path == "/v1/models" {
			status = http.StatusOK
		}
	}
	return &http.Response{StatusCode: status,
		Body: io.NopCloser(strings.NewReader("synthetic-private-diagnostic")), Header: make(http.Header)}, nil
}

func fakeOpenAI(t *testing.T) {
	t.Helper()
	actual := http.DefaultTransport
	http.DefaultTransport = openAIResponse{next: actual}
	t.Cleanup(func() { http.DefaultTransport = actual })
}

func (e installation) deviceReply(t *testing.T, reply string) {
	t.Helper()
	if err := os.WriteFile(e.codexPath+".device", []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
}
