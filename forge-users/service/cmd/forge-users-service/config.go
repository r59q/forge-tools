package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-users/library/users"
	"github.com/r59q/forge-tools/forge-users/service/authhttp"
)

const (
	serviceName                  = "forge-users-service"
	envPrefix                    = "FORGE_USERS"
	defaultDataDir               = "./users-data"
	defaultGRPCListen            = "127.0.0.1:9110"
	defaultHTTPListen            = "127.0.0.1:8100"
	defaultRequestTimeout        = "30s"
	defaultBootstrapCodeEnv      = envPrefix + "_BOOTSTRAP_CODE"
	defaultOIDCClientSecretEnv   = envPrefix + "_OIDC_CLIENT_SECRET"
	defaultGitHubClientSecretEnv = envPrefix + "_GITHUB_CLIENT_SECRET"
	defaultOIDCProviderID        = "oidc"
	defaultPruneInterval         = 15 * time.Minute
)

type settings struct {
	servicekit.Settings
	dataDir                   string
	publicURL                 string
	sessionTTL                time.Duration
	inviteTTL                 time.Duration
	flowTTL                   time.Duration
	cookieName                string
	cookieSecure              authhttp.CookieSecureMode
	bootstrapCodeFile         string
	bootstrapCodeEnv          string
	allowInsecureLoopbackHTTP bool
	oidc                      oidcFlagSettings
	oidcProvidersFile         string
	github                    githubFlagSettings
}

type oidcFlagSettings struct {
	id               string
	displayName      string
	issuer           string
	clientID         string
	clientSecretFile string
	clientSecretEnv  string
	scopes           string
	clientAuthMethod string
}

type githubFlagSettings struct {
	id               string
	displayName      string
	clientID         string
	clientSecretFile string
	clientSecretEnv  string
	authorizeURL     string
	tokenURL         string
	apiBaseURL       string
}

type rawFlags struct {
	sessionTTL   string
	inviteTTL    string
	flowTTL      string
	cookieSecure string
	allowLoop    string
}

// jscpd:ignore-start - each service owns its CLI flag parsing via servicekit.Parse.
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

// jscpd:ignore-end

func registerFlags(fs *flag.FlagSet, env servicekit.Env, s *settings, raw *rawFlags) {
	fs.StringVar(&s.dataDir, "data-dir", env("DATA_DIR", defaultDataDir), "private SQLite state directory")
	fs.StringVar(&s.publicURL, "public-url", env("PUBLIC_URL", ""), "public base URL for OAuth callbacks and redirects")
	fs.StringVar(&raw.sessionTTL, "session-ttl", env("SESSION_TTL", users.DefaultSessionTTL.String()), "browser session lifetime")
	fs.StringVar(&raw.inviteTTL, "invite-ttl", env("INVITE_TTL", users.DefaultInviteTTL.String()), "default invite lifetime")
	fs.StringVar(&raw.flowTTL, "flow-ttl", env("FLOW_TTL", users.DefaultFlowTTL.String()), "OAuth/OIDC authorization flow lifetime")
	fs.StringVar(&s.cookieName, "cookie-name", env("COOKIE_NAME", authhttp.DefaultCookieName), "browser session cookie name")
	fs.StringVar(&raw.cookieSecure, "cookie-secure", env("COOKIE_SECURE", string(authhttp.CookieSecureAuto)),
		"session cookie Secure flag mode: auto, true, or false")
	fs.StringVar(&s.bootstrapCodeFile, "bootstrap-code-file", env("BOOTSTRAP_CODE_FILE", ""),
		"file containing optional pre-configured first-admin bootstrap code")
	fs.StringVar(&s.bootstrapCodeEnv, "bootstrap-code-env", env("BOOTSTRAP_CODE_ENV", ""),
		"environment variable name for optional first-admin bootstrap code (default "+defaultBootstrapCodeEnv+")")
	fs.StringVar(&raw.allowLoop, "allow-insecure-loopback-http", env("ALLOW_INSECURE_LOOPBACK_HTTP", "false"),
		"allow plain http:// loopback OAuth/OIDC provider URLs for local testing")

	registerOIDCFlags(fs, env, &s.oidc, &s.oidcProvidersFile)
	registerGitHubFlags(fs, env, &s.github)
}

func registerOIDCFlags(fs *flag.FlagSet, env servicekit.Env, o *oidcFlagSettings, providersFile *string) {
	fs.StringVar(&o.id, "oidc-id", env("OIDC_ID", ""), "OIDC provider ID (default "+defaultOIDCProviderID+" when configured)")
	fs.StringVar(&o.displayName, "oidc-display-name", env("OIDC_DISPLAY_NAME", ""), "OIDC provider display name")
	fs.StringVar(&o.issuer, "oidc-issuer", env("OIDC_ISSUER", ""), "OIDC issuer URL")
	fs.StringVar(&o.clientID, "oidc-client-id", env("OIDC_CLIENT_ID", ""), "OIDC client ID")
	fs.StringVar(&o.clientSecretFile, "oidc-client-secret-file", env("OIDC_CLIENT_SECRET_FILE", ""),
		"file containing the OIDC client secret")
	fs.StringVar(&o.clientSecretEnv, "oidc-client-secret-env", env("OIDC_CLIENT_SECRET_ENV", ""),
		"environment variable name for the OIDC client secret (default "+defaultOIDCClientSecretEnv+")")
	fs.StringVar(&o.scopes, "oidc-scopes", env("OIDC_SCOPES", ""), "comma or space separated OIDC scopes")
	fs.StringVar(&o.clientAuthMethod, "oidc-client-auth-method", env("OIDC_CLIENT_AUTH_METHOD", ""),
		"OIDC token auth method: client_secret_basic or client_secret_post")
	fs.StringVar(providersFile, "oidc-providers-file", env("OIDC_PROVIDERS_FILE", ""),
		"JSON file defining additional OIDC providers")
}

func registerGitHubFlags(fs *flag.FlagSet, env servicekit.Env, g *githubFlagSettings) {
	fs.StringVar(&g.id, "github-id", env("GITHUB_ID", ""), "GitHub provider ID (default github when configured)")
	fs.StringVar(&g.displayName, "github-display-name", env("GITHUB_DISPLAY_NAME", ""), "GitHub provider display name")
	fs.StringVar(&g.clientID, "github-client-id", env("GITHUB_CLIENT_ID", ""), "GitHub OAuth App client ID")
	fs.StringVar(&g.clientSecretFile, "github-client-secret-file", env("GITHUB_CLIENT_SECRET_FILE", ""),
		"file containing the GitHub OAuth App client secret")
	fs.StringVar(&g.clientSecretEnv, "github-client-secret-env", env("GITHUB_CLIENT_SECRET_ENV", ""),
		"environment variable name for the GitHub client secret (default "+defaultGitHubClientSecretEnv+")")
	fs.StringVar(&g.authorizeURL, "github-authorize-url", env("GITHUB_AUTHORIZE_URL", ""), "optional GitHub authorize URL override")
	fs.StringVar(&g.tokenURL, "github-token-url", env("GITHUB_TOKEN_URL", ""), "optional GitHub token URL override")
	fs.StringVar(&g.apiBaseURL, "github-api-base-url", env("GITHUB_API_BASE_URL", ""), "optional GitHub API base URL override")
}

func finishSettings(s *settings, raw rawFlags) error {
	if s.ConnectorURL != "" {
		return errors.New("forge-users does not use forge-connector")
	}
	if strings.TrimSpace(s.dataDir) == "" {
		return errors.New("data-dir is required")
	}
	if s.bootstrapCodeFile != "" && s.bootstrapCodeEnv != "" {
		return errors.New("choose one bootstrap code source")
	}

	var err error
	if s.sessionTTL, err = parsePositiveDuration(raw.sessionTTL, "session-ttl"); err != nil {
		return err
	}
	if s.inviteTTL, err = parsePositiveDuration(raw.inviteTTL, "invite-ttl"); err != nil {
		return err
	}
	if s.flowTTL, err = parsePositiveDuration(raw.flowTTL, "flow-ttl"); err != nil {
		return err
	}

	mode, err := parseCookieSecureMode(raw.cookieSecure)
	if err != nil {
		return err
	}
	s.cookieSecure = mode

	allowLoop, err := strconv.ParseBool(strings.TrimSpace(raw.allowLoop))
	if err != nil {
		return errors.New("invalid allow-insecure-loopback-http")
	}
	s.allowInsecureLoopbackHTTP = allowLoop

	if err := validateOIDCFlags(s.oidc); err != nil {
		return err
	}
	return validateGitHubFlags(s.github)
}

func (o oidcFlagSettings) anySet() bool {
	return o.id != "" || o.displayName != "" || o.issuer != "" || o.clientID != "" ||
		o.clientSecretFile != "" || o.clientSecretEnv != "" || o.scopes != "" || o.clientAuthMethod != ""
}

func validateOIDCFlags(o oidcFlagSettings) error {
	if !o.anySet() {
		return nil
	}
	if o.issuer == "" || o.clientID == "" {
		return errors.New("oidc provider requires both --oidc-issuer and --oidc-client-id")
	}
	if o.clientSecretFile != "" && o.clientSecretEnv != "" {
		return errors.New("choose one OIDC client secret source")
	}
	return nil
}

func (g githubFlagSettings) anySet() bool {
	return g.id != "" || g.displayName != "" || g.clientID != "" ||
		g.clientSecretFile != "" || g.clientSecretEnv != "" ||
		g.authorizeURL != "" || g.tokenURL != "" || g.apiBaseURL != ""
}

func validateGitHubFlags(g githubFlagSettings) error {
	if !g.anySet() {
		return nil
	}
	if g.clientID == "" {
		return errors.New("github provider requires --github-client-id")
	}
	if g.clientSecretFile != "" && g.clientSecretEnv != "" {
		return errors.New("choose one GitHub client secret source")
	}
	return nil
}

func parseCookieSecureMode(raw string) (authhttp.CookieSecureMode, error) {
	switch authhttp.CookieSecureMode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", authhttp.CookieSecureAuto:
		return authhttp.CookieSecureAuto, nil
	case authhttp.CookieSecureTrue:
		return authhttp.CookieSecureTrue, nil
	case authhttp.CookieSecureFalse:
		return authhttp.CookieSecureFalse, nil
	default:
		return "", errors.New("invalid cookie-secure mode; expected auto, true, or false")
	}
}

func parsePositiveDuration(raw, name string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s", name)
	}
	return d, nil
}
