package oauthhttp_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/internal/oauthhttp"
)

func TestValidateEndpointURL(t *testing.T) {
	valid := []struct {
		name      string
		raw       string
		allowLoop bool
	}{
		{name: "https", raw: "https://idp.example.com/auth", allowLoop: false},
		{name: "loopback_ipv4", raw: "http://127.0.0.1:8080/auth", allowLoop: true},
		{name: "loopback_ipv6", raw: "http://[::1]:8080/auth", allowLoop: true},
		{name: "loopback_localhost", raw: "http://localhost:8080/auth", allowLoop: true},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			u, err := oauthhttp.ValidateEndpointURL(tc.raw, tc.allowLoop)
			if err != nil {
				t.Fatalf("ValidateEndpointURL(%q, %v) failed: %v", tc.raw, tc.allowLoop, err)
			}
			if u == nil {
				t.Fatal("expected non-nil URL")
			}
		})
	}

	invalid := []struct {
		name      string
		raw       string
		allowLoop bool
	}{
		{name: "empty", raw: "", allowLoop: true},
		{name: "whitespace", raw: " https://idp.example.com", allowLoop: false},
		{name: "http_default_disallowed", raw: "http://127.0.0.1:8080/auth", allowLoop: false},
		{name: "http_non_loopback_with_opt_in", raw: "http://idp.example.com/auth", allowLoop: true},
		{name: "http_private_ip_with_opt_in", raw: "http://10.0.0.1/auth", allowLoop: true},
		{name: "embedded_creds", raw: "https://user:pass@idp.example.com/auth", allowLoop: false},
		{name: "fragment", raw: "https://idp.example.com/auth#frag", allowLoop: false},
		{name: "ftp_scheme", raw: "ftp://idp.example.com/auth", allowLoop: true},
		{name: "missing_host", raw: "https:///auth", allowLoop: false},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if _, err := oauthhttp.ValidateEndpointURL(tc.raw, tc.allowLoop); !errors.Is(err, oauthhttp.ErrInvalidURL) {
				t.Fatalf("ValidateEndpointURL(%q, %v) = %v, want ErrInvalidURL", tc.raw, tc.allowLoop, err)
			}
		})
	}
}

func TestDoBlocksRedirectsAndEnforcesBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/large":
			_, _ = w.Write(bytes.Repeat([]byte("a"), 128))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	client := oauthhttp.NewClient(srv.Client(), 2*time.Second)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/redirect", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, _, err := oauthhttp.Do(t.Context(), client, req, 64); !errors.Is(err, oauthhttp.ErrRedirectBlocked) {
		t.Fatalf("redirect err = %v, want ErrRedirectBlocked", err)
	}

	largeReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/large", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, _, err := oauthhttp.Do(t.Context(), client, largeReq, 64); !errors.Is(err, oauthhttp.ErrResponseTooLarge) {
		t.Fatalf("large body err = %v, want ErrResponseTooLarge", err)
	}
}

func TestSanitizeErrorCode(t *testing.T) {
	if got := oauthhttp.ExtractOAuthErrorCode([]byte(`{"error":"invalid_grant","access_token":"secret"}`)); got != "invalid_grant" {
		t.Fatalf("ExtractOAuthErrorCode = %q, want invalid_grant", got)
	}
	if got := oauthhttp.ExtractOAuthErrorCode([]byte(`{"error":"has spaces and secret=xyz"}`)); got != "" {
		t.Fatalf("ExtractOAuthErrorCode unsafe = %q, want empty", got)
	}
	if got := oauthhttp.SanitizeErrorCode(strings.Repeat("a", 80)); len(got) != 64 {
		t.Fatalf("SanitizeErrorCode long len = %d, want 64", len(got))
	}
}
