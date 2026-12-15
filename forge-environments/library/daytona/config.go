// Package daytona rents on-demand Daytona sandboxes for the environments broker.
//
// Provider implements environments.Provider for the on-demand segment. Client
// is the authenticated vendor connection that remote work and preview access
// reuse. Vendor access never goes through forge-connector sessions.
package daytona

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

// Vendor is the broker vendor name for Daytona providers.
const Vendor = "daytona"

// DefaultAPIURL is the public Daytona API.
const DefaultAPIURL = "https://app.daytona.io/api"

// DefaultDemoTTL is the default lifetime of a temporary Daytona demo link when
// neither the demo request nor the rental specifies an expiration.
const DefaultDemoTTL = time.Hour

// MaxDemoTTL is the maximum lifetime Daytona accepts for a signed preview URL.
const MaxDemoTTL = 24 * time.Hour

const (
	defaultPollInterval = 2 * time.Second
	defaultReadyTimeout = 5 * time.Minute
	defaultHTTPTimeout  = 90 * time.Second
	minDemoTTL          = time.Second
	redacted            = "[REDACTED]"
)

// ErrConfig means the Daytona configuration is missing or malformed.
// Errors that wrap it also wrap environments.ErrInvalid.
var ErrConfig = errors.New("daytona: invalid configuration")

// Secret holds a credential. It formats as [REDACTED] so it never leaks
// through fmt, logs or JSON.
type Secret string

// String returns a redacted placeholder.
func (Secret) String() string { return redacted }

// GoString returns a redacted placeholder.
func (Secret) GoString() string { return redacted }

// Format writes a redacted placeholder for every fmt verb.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// LogValue returns a redacted placeholder for log/slog.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText returns a redacted placeholder.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Config configures a Daytona Client and Provider. Inject values from the
// service; the library never reads the environment or secret stores.
type Config struct {
	// APIKey authenticates every request. Required.
	APIKey Secret
	// APIURL is the Daytona API base URL. Defaults to DefaultAPIURL.
	// It must use https, except for loopback hosts in tests.
	APIURL string
	// OrganizationID is sent as X-Daytona-Organization-ID when set.
	OrganizationID string
	// Snapshot is the default sandbox snapshot. Spec.Image overrides it.
	Snapshot string
	// Target is the default region. Spec.Region overrides it.
	Target string
	// AutoStopMinutes sets Daytona's idle auto-stop. Nil keeps the vendor
	// default (15 minutes); 0 disables it.
	AutoStopMinutes *int
	// HTTPClient sends requests. Redirects are always refused.
	HTTPClient *http.Client
	// PollInterval is the wait between readiness checks. Defaults to 2s.
	PollInterval time.Duration
	// ReadyTimeout bounds each wait for a state change. Defaults to 5m.
	ReadyTimeout time.Duration
	// DemoTTL is the default lifetime for temporary signed preview links when
	// neither the demo request nor the rental sets an expiration. Defaults to
	// DefaultDemoTTL (1h) and must not exceed MaxDemoTTL (24h).
	DemoTTL time.Duration
	// Now returns the current time in UTC. Defaults to time.Now().UTC().
	Now func() time.Time
}

type settings struct {
	apiURL       *url.URL
	apiKey       string
	orgID        string
	snapshot     string
	target       string
	autoStop     *int
	http         *http.Client
	pollInterval time.Duration
	readyTimeout time.Duration
	demoTTL      time.Duration
	now          func() time.Time
}

func (c Config) resolve() (settings, error) {
	key := string(c.APIKey)
	if key == "" {
		return settings{}, configError("api key is required")
	}
	if !headerSafe(key) || !headerSafe(c.OrganizationID) {
		return settings{}, configError("credentials contain invalid characters")
	}

	apiURL, err := parseBaseURL(c.APIURL, DefaultAPIURL)
	if err != nil {
		return settings{}, err
	}
	if err = validateDefaults(c); err != nil {
		return settings{}, err
	}

	return settings{
		apiURL:       apiURL,
		apiKey:       key,
		orgID:        c.OrganizationID,
		snapshot:     c.Snapshot,
		target:       c.Target,
		autoStop:     cloneInt(c.AutoStopMinutes),
		http:         noRedirectClient(c.HTTPClient),
		pollInterval: orDefault(c.PollInterval, defaultPollInterval),
		readyTimeout: orDefault(c.ReadyTimeout, defaultReadyTimeout),
		demoTTL:      orDefault(c.DemoTTL, DefaultDemoTTL),
		now:          resolveNow(c.Now),
	}, nil
}

func validateDefaults(c Config) error {
	if c.PollInterval < 0 || c.ReadyTimeout < 0 {
		return configError("intervals must not be negative")
	}
	if c.DemoTTL < 0 {
		return configError("demo ttl must not be negative")
	}
	if c.DemoTTL > 0 && c.DemoTTL < minDemoTTL {
		return configError("demo ttl must be at least 1s")
	}
	if c.DemoTTL > MaxDemoTTL {
		return configError("demo ttl exceeds 24h limit")
	}
	if c.AutoStopMinutes != nil && *c.AutoStopMinutes < 0 {
		return configError("auto-stop minutes must not be negative")
	}
	if strings.ContainsAny(c.Snapshot+c.Target, "\x00\r\n") {
		return configError("snapshot and target must be single-line")
	}

	return nil
}

func configError(msg string) error {
	return fmt.Errorf("%w: %s: %w", ErrConfig, msg, environments.ErrInvalid)
}

// parseBaseURL accepts https URLs, or http for loopback hosts only, so the
// API key is never sent in clear text to a remote host.
func parseBaseURL(raw, fallback string) (*url.URL, error) {
	if raw == "" {
		raw = fallback
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, configError("api url must be an absolute URL without credentials or query")
	}
	if !secureScheme(u) {
		return nil, configError("api url must use https")
	}

	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func secureScheme(u *url.URL) bool {
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return isLoopback(u.Hostname())
	default:
		return false
	}
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func headerSafe(s string) bool {
	return !strings.ContainsAny(s, "\x00\r\n\t ")
}

func noRedirectClient(c *http.Client) *http.Client {
	out := &http.Client{Timeout: defaultHTTPTimeout}
	if c != nil {
		cp := *c
		out = &cp
	}

	out.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return out
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d == 0 {
		return fallback
	}

	return d
}

func cloneInt(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p
	return &v
}

func resolveNow(fn func() time.Time) func() time.Time {
	if fn != nil {
		return func() time.Time { return fn().UTC() }
	}

	return func() time.Time { return time.Now().UTC() }
}
