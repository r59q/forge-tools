package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-environments/library/daytona"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	serviceName                   = "forge-environments-service"
	envPrefix                     = "FORGE_ENVIRONMENTS"
	defaultDataDir                = "./environments-data"
	defaultGRPCListen             = "127.0.0.1:9109"
	defaultHTTPListen             = "127.0.0.1:8099"
	defaultRequestTimeout         = "5m"
	defaultReclaimShutdownTimeout = 5 * time.Second
)

func defaultDaytonaKeyEnv() string {
	return envPrefix + "_DAYTONA_API_KEY"
}

// settings are the shared servicekit settings plus storage, vendor and cleanup settings.
type settings struct {
	servicekit.Settings
	dataDirectory string
	vendor        string
	daytona       daytonaSettings
	reclaim       reclaimSettings
}

type daytonaSettings struct {
	apiKeyFile      string
	apiKeyEnv       string
	apiURL          string
	orgID           string
	snapshot        string
	target          string
	autoStopMinutes *int
	pollInterval    time.Duration
	readyTimeout    time.Duration
	demoTTL         time.Duration
}

type reclaimSettings struct {
	pollInterval    time.Duration
	retryInterval   time.Duration
	shutdownTimeout time.Duration
}

type rawFlags struct {
	autoStop        string
	pollInterval    string
	readyTimeout    string
	demoTTL         string
	reclaimPoll     string
	reclaimRetry    string
	reclaimShutdown string
}

func parse(args []string, getenv func(string) string, help io.Writer) (settings, error) {
	var s settings
	var raw rawFlags
	extra := func(fs *flag.FlagSet, env servicekit.Env) {
		registerFlags(fs, env, &s, &raw)
	}

	shared, err := servicekit.Parse(args, getenv, help, servicekit.Options{
		Name:       serviceName,
		Prefix:     envPrefix,
		GRPCListen: defaultGRPCListen,
		HTTPListen: defaultHTTPListen,
		Timeout:    defaultRequestTimeout,
	}, extra)
	if err != nil {
		return settings{}, err
	}

	s.Settings = shared
	if err := finishSettings(&s, raw); err != nil {
		return settings{}, err
	}

	return s, nil
}

func registerFlags(fs *flag.FlagSet, env servicekit.Env, s *settings, raw *rawFlags) {
	fs.StringVar(&s.dataDirectory, "data-dir", env("DATA_DIR", defaultDataDir), "durable environments state directory")
	fs.StringVar(&s.vendor, "vendor", env("VENDOR", ""), "rental vendor to enable (daytona); empty runs safe mode")

	fs.StringVar(&s.daytona.apiKeyFile, "daytona-api-key-file", env("DAYTONA_API_KEY_FILE", ""),
		"file containing the Daytona API key")
	fs.StringVar(&s.daytona.apiKeyEnv, "daytona-api-key-env", env("DAYTONA_API_KEY_ENV", ""),
		"Daytona API key variable name (default "+defaultDaytonaKeyEnv()+")")
	fs.StringVar(&s.daytona.apiURL, "daytona-api-url", env("DAYTONA_API_URL", ""),
		"Daytona API base URL (default "+daytona.DefaultAPIURL+")")
	fs.StringVar(&s.daytona.orgID, "daytona-org-id", env("DAYTONA_ORG_ID", ""),
		"optional Daytona organization ID")
	fs.StringVar(&s.daytona.snapshot, "daytona-snapshot", env("DAYTONA_SNAPSHOT", ""),
		"default Daytona sandbox snapshot")
	fs.StringVar(&s.daytona.target, "daytona-target", env("DAYTONA_TARGET", ""),
		"default Daytona sandbox target region")
	fs.StringVar(&raw.autoStop, "daytona-auto-stop-minutes", env("DAYTONA_AUTO_STOP_MINUTES", ""),
		"Daytona idle auto-stop minutes (0 disables; empty uses vendor default)")
	fs.StringVar(&raw.pollInterval, "daytona-poll-interval", env("DAYTONA_POLL_INTERVAL", ""),
		"Daytona state polling interval (default 2s)")
	fs.StringVar(&raw.readyTimeout, "daytona-ready-timeout", env("DAYTONA_READY_TIMEOUT", ""),
		"Daytona readiness wait timeout (default 5m)")
	fs.StringVar(&raw.demoTTL, "daytona-demo-ttl", env("DAYTONA_DEMO_TTL", ""),
		"default Daytona temporary demo TTL (1s to 24h; default 1h)")

	fs.StringVar(&raw.reclaimPoll, "reclaim-poll-interval",
		env("RECLAIM_POLL_INTERVAL", environments.DefaultPollInterval.String()),
		"maximum wait between expiration cleanup scans")
	fs.StringVar(&raw.reclaimRetry, "reclaim-retry-interval",
		env("RECLAIM_RETRY_INTERVAL", environments.DefaultRetryInterval.String()),
		"wait before retrying failed expiration cleanups")
	fs.StringVar(&raw.reclaimShutdown, "reclaim-shutdown-timeout",
		env("RECLAIM_SHUTDOWN_TIMEOUT", defaultReclaimShutdownTimeout.String()),
		"drain timeout for an in-flight expiration cleanup during shutdown")
}

func finishSettings(s *settings, raw rawFlags) error {
	if s.dataDirectory == "" {
		return errors.New("invalid startup settings")
	}

	if err := finishReclaim(&s.reclaim, raw); err != nil {
		return err
	}

	return finishVendor(s, raw)
}

func finishReclaim(r *reclaimSettings, raw rawFlags) error {
	var err error
	if r.pollInterval, err = parsePositiveDuration(raw.reclaimPoll, "reclaim-poll-interval"); err != nil {
		return err
	}
	if r.retryInterval, err = parsePositiveDuration(raw.reclaimRetry, "reclaim-retry-interval"); err != nil {
		return err
	}
	if r.shutdownTimeout, err = parseNonNegativeDuration(raw.reclaimShutdown, "reclaim-shutdown-timeout"); err != nil {
		return err
	}

	return nil
}

func finishVendor(s *settings, raw rawFlags) error {
	switch s.vendor {
	case "":
		if s.daytona.hasExplicit(raw) {
			return errors.New("daytona settings require --vendor=daytona")
		}
		return nil
	case daytona.Vendor:
		return finishDaytona(&s.daytona, raw)
	default:
		return errors.New("unsupported vendor; supported: daytona")
	}
}

func (d daytonaSettings) hasExplicit(raw rawFlags) bool {
	return d.apiKeyFile != "" || d.apiKeyEnv != "" || d.apiURL != "" ||
		d.orgID != "" || d.snapshot != "" || d.target != "" ||
		raw.autoStop != "" || raw.pollInterval != "" ||
		raw.readyTimeout != "" || raw.demoTTL != ""
}

func finishDaytona(d *daytonaSettings, raw rawFlags) error {
	if d.apiKeyFile != "" && d.apiKeyEnv != "" {
		return errors.New("choose one daytona API key source")
	}
	if d.apiKeyFile == "" && d.apiKeyEnv == "" {
		d.apiKeyEnv = defaultDaytonaKeyEnv()
	}

	if raw.autoStop != "" {
		mins, err := strconv.Atoi(raw.autoStop)
		if err != nil || mins < 0 {
			return errors.New("invalid daytona-auto-stop-minutes")
		}
		d.autoStopMinutes = &mins
	}

	var err error
	if d.pollInterval, err = parseOptionalDuration(raw.pollInterval, "daytona-poll-interval"); err != nil {
		return err
	}
	if d.readyTimeout, err = parseOptionalDuration(raw.readyTimeout, "daytona-ready-timeout"); err != nil {
		return err
	}
	if d.demoTTL, err = parseOptionalDuration(raw.demoTTL, "daytona-demo-ttl"); err != nil {
		return err
	}
	if d.demoTTL > 0 && (d.demoTTL < time.Second || d.demoTTL > daytona.MaxDemoTTL) {
		return errors.New("invalid daytona-demo-ttl")
	}

	return nil
}

func parsePositiveDuration(raw, name string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s", name)
	}

	return d, nil
}

func parseNonNegativeDuration(raw, name string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid %s", name)
	}

	return d, nil
}

func parseOptionalDuration(raw, name string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}

	return parsePositiveDuration(raw, name)
}

// buildProviders instantiates the configured rental provider through the
// library. When no vendor is selected it returns nil so the service runs in
// safe mode for non-vendor operations.
func buildProviders(ctx context.Context, s settings, now func() time.Time) (map[string]environments.Provider, error) {
	switch s.vendor {
	case "":
		return nil, nil
	case daytona.Vendor:
		p, err := buildDaytona(ctx, s.daytona, now)
		if err != nil {
			return nil, err
		}
		return map[string]environments.Provider{daytona.Vendor: p}, nil
	default:
		return nil, errors.New("unsupported vendor; supported: daytona")
	}
}

func buildDaytona(ctx context.Context, d daytonaSettings, now func() time.Time) (*daytona.Provider, error) {
	tok, err := servicekit.BearerToken(ctx, "daytona", d.apiKeyFile, d.apiKeyEnv)
	if err != nil {
		return nil, err
	}

	rawKey, err := tok.Token(ctx)
	if err != nil {
		return nil, errors.New("daytona token required: configure token file or environment source")
	}

	provider, err := daytona.New(daytona.Config{
		APIKey:          daytona.Secret(rawKey),
		APIURL:          d.apiURL,
		OrganizationID:  d.orgID,
		Snapshot:        d.snapshot,
		Target:          d.target,
		AutoStopMinutes: d.autoStopMinutes,
		PollInterval:    d.pollInterval,
		ReadyTimeout:    d.readyTimeout,
		DemoTTL:         d.demoTTL,
		Now:             now,
	})
	if err != nil {
		return nil, errors.New("invalid daytona configuration")
	}

	return provider, nil
}
