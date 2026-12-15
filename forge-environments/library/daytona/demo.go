package daytona

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	minTCPPort         = 1
	maxTCPPort         = 65535
	maxDemoTTLSeconds  = int(MaxDemoTTL / time.Second)
	reservedToolbox    = 2280
	reservedTerminal   = 22222
	reservedRecording  = 33333
	demoProtocolHTTP   = "http"
	demoProtocolHTTPS  = "https"
	demoProtocolTCP    = "tcp"
	demoHandleSep      = ":"
	signedPreviewRoute = "/ports/%d/signed-preview-url"
)

// SignedPreviewURL is the response from Daytona's signed port preview endpoint.
// Formatting or logging it redacts URL and Token so bearer links never leak.
type SignedPreviewURL struct {
	SandboxID string `json:"sandboxId"`
	Port      int    `json:"port"`
	Token     string `json:"token"`
	URL       string `json:"url"`
}

// String formats non-sensitive fields while redacting URL and Token.
func (s SignedPreviewURL) String() string {
	return fmt.Sprintf(
		"SignedPreviewURL{SandboxID:%q Port:%d URL:%q Token:%q}",
		s.SandboxID, s.Port, redactNonEmpty(s.URL), redactNonEmpty(s.Token),
	)
}

// GoString formats non-sensitive fields while redacting URL and Token.
func (s SignedPreviewURL) GoString() string { return s.String() }

// Format writes the redacted representation for every fmt verb.
func (s SignedPreviewURL) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(s.String())) }

// LogValue returns structured log attributes with URL and Token redacted.
func (s SignedPreviewURL) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("sandbox_id", s.SandboxID),
		slog.Int("port", s.Port),
		slog.String("url", redactNonEmpty(s.URL)),
		slog.String("token", redactNonEmpty(s.Token)),
	)
}

// SignedPreviewURL requests a time-limited, port-scoped signed preview URL for
// a running sandbox. expiresInSeconds must be between 1 and 86400 (24 hours).
func (c *Client) SignedPreviewURL(ctx context.Context, handle string, port, expiresInSeconds int) (SignedPreviewURL, error) {
	if err := validateDemoPort(port); err != nil {
		return SignedPreviewURL{}, err
	}
	if expiresInSeconds < 1 || expiresInSeconds > maxDemoTTLSeconds {
		return SignedPreviewURL{}, fmt.Errorf("%w: daytona demo ttl must be between 1s and %s", environments.ErrInvalid, MaxDemoTTL)
	}

	var out SignedPreviewURL
	route := sandboxPath(handle, fmt.Sprintf(signedPreviewRoute+"?expiresInSeconds=%d", port, expiresInSeconds))
	if err := c.API(ctx, http.MethodGet, route, nil, &out); err != nil {
		return SignedPreviewURL{}, err
	}

	return out, nil
}

// ExpireSignedPreviewURL revokes a previously issued signed preview token for
// port on handle. Any error returned redacts both the API key and token.
func (c *Client) ExpireSignedPreviewURL(ctx context.Context, handle string, port int, token string) error {
	if err := validateDemoPort(port); err != nil {
		return err
	}
	if token == "" || strings.ContainsAny(token, "\x00\r\n") {
		return fmt.Errorf("%w: invalid daytona preview token", environments.ErrInvalid)
	}

	escaped := url.PathEscape(token)
	target := c.cfg.apiURL.String() + sandboxPath(handle, fmt.Sprintf(signedPreviewRoute+"/%s/expire", port, escaped))
	return c.doRaw(ctx, http.MethodPost, target, "", nil, maxResponseBytes, false, nil, token, escaped)
}

// OpenDemo issues a temporary, port-scoped signed preview URL for a running
// Daytona sandbox without making the sandbox public.
//
// Anyone holding the returned URL can open the chosen port in a browser without
// Daytona or forge credentials until ExpiresAt arrives, CloseDemo is called, or
// the rental is stopped, restarted, deleted or expired.
func (p *Provider) OpenDemo(ctx context.Context, handle string, req environments.DemoRequest) (environments.DemoAllocation, error) {
	if err := p.validateDemoRequest(req); err != nil {
		return environments.DemoAllocation{}, err
	}

	secs, effectiveExp, err := p.demoLifetime(req.ExpiresAt)
	if err != nil {
		return environments.DemoAllocation{}, err
	}

	sb, err := p.Resolve(ctx, handle)
	if err != nil {
		return environments.DemoAllocation{}, err
	}

	signed, err := p.client.SignedPreviewURL(ctx, sb.ID, req.Port, secs)
	if err != nil {
		return environments.DemoAllocation{}, fmt.Errorf("daytona: open demo: %w", err)
	}

	alloc, err := p.buildDemoAllocation(sb, req.Port, secs, effectiveExp, signed)
	if err != nil {
		return alloc, err
	}

	return alloc, nil
}

// CloseDemo revokes the temporary signed preview token encoded in demoHandle.
func (p *Provider) CloseDemo(ctx context.Context, handle, demoHandle string) error {
	port, token, err := decodeDemoHandle(demoHandle)
	if err != nil {
		return err
	}
	if err = p.client.ExpireSignedPreviewURL(ctx, handle, port, token); err != nil {
		return fmt.Errorf("daytona: close demo: %w", err)
	}

	return nil
}

func (p *Provider) validateDemoRequest(req environments.DemoRequest) error {
	if err := validateDemoPort(req.Port); err != nil {
		return err
	}

	proto := strings.ToLower(strings.TrimSpace(req.Protocol))
	switch proto {
	case "", demoProtocolHTTP, demoProtocolHTTPS:
	case demoProtocolTCP:
		return fmt.Errorf("%w: daytona demo previews support http/https browser endpoints, not tcp", environments.ErrUnsupported)
	default:
		return fmt.Errorf("%w: unsupported demo protocol %q", environments.ErrInvalid, req.Protocol)
	}

	if strings.Contains(req.Name, p.client.cfg.apiKey) {
		return fmt.Errorf("%w: demo name must not contain provider credentials", environments.ErrInvalid)
	}

	return nil
}

func (p *Provider) demoLifetime(requested *time.Time) (int, time.Time, error) {
	now := p.now()
	if requested == nil {
		ttl := p.client.cfg.demoTTL
		secs := int(ttl / time.Second)
		return secs, now.Add(time.Duration(secs) * time.Second), nil
	}
	if requested.IsZero() {
		return 0, time.Time{}, fmt.Errorf("%w: demo expiration must not be zero", environments.ErrInvalid)
	}

	remaining := requested.UTC().Sub(now)
	if remaining <= 0 {
		return 0, time.Time{}, fmt.Errorf("%w: demo expiration has passed", environments.ErrExpired)
	}

	if remaining > MaxDemoTTL {
		remaining = MaxDemoTTL
	}

	secs := int(remaining / time.Second)
	if secs < 1 {
		secs = 1
	}

	effective := now.Add(time.Duration(secs) * time.Second)
	if effective.After(requested.UTC()) {
		effective = requested.UTC()
	}

	return secs, effective, nil
}

func (p *Provider) buildDemoAllocation(
	sb Sandbox,
	port, secs int,
	effectiveExp time.Time,
	signed SignedPreviewURL,
) (environments.DemoAllocation, error) {
	var demoHandle string
	if signed.Token != "" && !strings.ContainsAny(signed.Token, "\x00\r\n") && !strings.Contains(signed.Token, p.client.cfg.apiKey) {
		demoHandle = encodeDemoHandle(port, signed.Token)
	}
	if demoHandle == "" {
		return environments.DemoAllocation{}, fmt.Errorf("%w: daytona signed preview response missing valid token", environments.ErrProvider)
	}
	if err := validatePreviewURL(signed.URL, p.client.cfg.apiKey); err != nil {
		return environments.DemoAllocation{Handle: demoHandle}, err
	}

	return environments.DemoAllocation{
		Handle:    demoHandle,
		URL:       signed.URL,
		ExpiresAt: &effectiveExp,
		Access:    environments.DemoAccessBearerLink,
		Details: map[string]string{
			"vendor":           Vendor,
			"sandbox_id":       sb.ID,
			"scope":            "port",
			"ttl_seconds":      strconv.Itoa(secs),
			"restart_behavior": "revoked",
			"browser_warning":  "interstitial",
		},
	}, nil
}

func validateDemoPort(port int) error {
	if port < minTCPPort || port > maxTCPPort {
		return fmt.Errorf("%w: demo port must be between %d and %d", environments.ErrInvalid, minTCPPort, maxTCPPort)
	}
	switch port {
	case reservedToolbox, reservedTerminal, reservedRecording:
		return fmt.Errorf("%w: port %d is reserved by daytona", environments.ErrInvalid, port)
	default:
		return nil
	}
}

func validatePreviewURL(raw, apiKey string) error {
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return fmt.Errorf("%w: daytona signed preview response missing url", environments.ErrProvider)
	}
	if strings.Contains(raw, apiKey) {
		return fmt.Errorf("%w: daytona preview url contained provider credentials", environments.ErrProvider)
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: daytona returned malformed preview url", environments.ErrProvider)
	}
	if !secureScheme(u) {
		return fmt.Errorf("%w: daytona preview url must use https", environments.ErrProvider)
	}

	return nil
}

func encodeDemoHandle(port int, token string) string {
	return strconv.Itoa(port) + demoHandleSep + token
}

func decodeDemoHandle(handle string) (int, string, error) {
	portStr, token, ok := strings.Cut(handle, demoHandleSep)
	if !ok || portStr == "" || token == "" || strings.ContainsAny(token, "\x00\r\n") {
		return 0, "", fmt.Errorf("%w: malformed daytona demo handle", environments.ErrInvalid)
	}

	port, err := strconv.Atoi(portStr)
	if err != nil || validateDemoPort(port) != nil {
		return 0, "", fmt.Errorf("%w: malformed daytona demo handle", environments.ErrInvalid)
	}

	return port, token, nil
}

func redactNonEmpty(v string) string {
	if v == "" {
		return ""
	}

	return redacted
}
