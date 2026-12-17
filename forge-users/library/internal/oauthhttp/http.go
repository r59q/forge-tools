// Package oauthhttp provides safe outbound HTTP helpers shared by login
// provider packages in forge-users/library.
package oauthhttp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultTimeout is the default timeout for outbound OAuth/OIDC HTTP requests.
	DefaultTimeout = 10 * time.Second
	// DefaultMaxResponseBytes is the default cap on outbound HTTP response bodies (1 MiB).
	DefaultMaxResponseBytes int64 = 1 << 20

	dialTimeout           = 5 * time.Second
	tlsHandshakeTimeout   = 5 * time.Second
	idleConnTimeout       = 30 * time.Second
	maxIdleConns          = 32
	maxIdleConnsPerHost   = 8
	maxSanitizedCodeChars = 64
)

var (
	// ErrInvalidURL means an endpoint or redirect URL violates scheme, host, or syntax rules.
	ErrInvalidURL = errors.New("oauthhttp: invalid URL")
	// ErrRedirectBlocked means an outbound provider HTTP call attempted an HTTP redirect.
	ErrRedirectBlocked = errors.New("oauthhttp: HTTP redirects are not allowed")
	// ErrResponseTooLarge means an outbound HTTP response exceeded the configured byte limit.
	ErrResponseTooLarge = errors.New("oauthhttp: response body exceeds size limit")
)

// NewClient returns an *http.Client with safe defaults for timeouts and redirect
// blocking. If custom is non-nil, its Transport and non-zero Timeout/CheckRedirect
// are preserved on a fresh copy without mutating custom.
func NewClient(custom *http.Client, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	if custom == nil {
		return &http.Client{
			Transport:     newDefaultTransport(timeout),
			Timeout:       timeout,
			CheckRedirect: rejectRedirects,
		}
	}

	effectiveTimeout := custom.Timeout
	if effectiveTimeout <= 0 {
		effectiveTimeout = timeout
	}
	checkRedirect := custom.CheckRedirect
	if checkRedirect == nil {
		checkRedirect = rejectRedirects
	}

	transport := custom.Transport
	if transport == nil {
		transport = newDefaultTransport(effectiveTimeout)
	}

	return &http.Client{
		Transport:     transport,
		Timeout:       effectiveTimeout,
		CheckRedirect: checkRedirect,
	}
}

func newDefaultTransport(responseHeaderTimeout time.Duration) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxIdleConns,
		MaxIdleConnsPerHost:   maxIdleConnsPerHost,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ResponseHeaderTimeout: responseHeaderTimeout,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

func rejectRedirects(_ *http.Request, _ []*http.Request) error {
	return ErrRedirectBlocked
}

// ValidateEndpointURL parses rawURL and verifies that it uses https, or plain
// http strictly for loopback hosts when allowInsecureLoopback is true.
// Embedded credentials and URL fragments are always rejected.
func ValidateEndpointURL(rawURL string, allowInsecureLoopback bool) (*url.URL, error) {
	u, err := parseAbsoluteHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if u.Scheme == "http" && allowInsecureLoopback && IsLoopbackHost(u.Hostname()) {
		return u, nil
	}
	return nil, fmt.Errorf("%w: endpoint must use https", ErrInvalidURL)
}

// ValidateRedirectURI parses rawURL and verifies that it is a well-formed
// absolute https URL (or loopback http URL) with no embedded credentials or fragment.
func ValidateRedirectURI(rawURL string) (*url.URL, error) {
	u, err := parseAbsoluteHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if u.Scheme == "http" && IsLoopbackHost(u.Hostname()) {
		return u, nil
	}
	return nil, fmt.Errorf("%w: redirect URI must use https or loopback http", ErrInvalidURL)
}

func parseAbsoluteHTTPURL(rawURL string) (*url.URL, error) {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return nil, fmt.Errorf("%w: empty or whitespace-padded URL", ErrInvalidURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidURL, err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidURL)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: URL fragment is not allowed", ErrInvalidURL)
	}
	return u, nil
}

// IsLoopbackHost reports whether host is localhost or a loopback IP address.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsLoopback()
}

// ReadBody reads up to limit bytes from r, failing with ErrResponseTooLarge if
// more bytes are present.
func ReadBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrResponseTooLarge
	}
	return data, nil
}

// Do executes req with client and reads the bounded response body, always
// closing the response body before returning.
func Do(ctx context.Context, client *http.Client, req *http.Request, maxBytes int64) (int, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req.WithContext(ctx)) //nolint:gosec // Endpoint URL is validated before constructing req.
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := ReadBody(resp.Body, maxBytes)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// ExtractOAuthErrorCode extracts and sanitizes the standard OAuth2 "error" code
// from a JSON response body without ever exposing tokens, secrets, or arbitrary text.
func ExtractOAuthErrorCode(body []byte) string {
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return SanitizeErrorCode(payload.Error)
}

// SanitizeErrorCode filters an OAuth error code to safe ASCII token characters
// of bounded length so untrusted error payloads cannot inject logs or leak secrets.
func SanitizeErrorCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	if len(code) > maxSanitizedCodeChars {
		code = code[:maxSanitizedCodeChars]
	}
	for i := range len(code) {
		c := code[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '_' && c != '-' && c != '.' {
			return ""
		}
	}
	return code
}

// Origin returns the scheme and host portion of u ("scheme://host").
func Origin(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}
