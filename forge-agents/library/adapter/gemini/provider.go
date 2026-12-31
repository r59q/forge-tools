package gemini

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const apiURL = "https://generativelanguage.googleapis.com"

// DefaultSettingsPath is the image's root-owned system settings template.
const DefaultSettingsPath = "/etc/forge-agents/gemini.json"

// Provider verifies Gemini Developer API keys for headless turns.
type Provider struct {
	http        *http.Client
	settings    string
	path        string
	resolvePath func() string
	env         []string
}

// WithPathResolver overrides the binary path dynamically when the CLI is updated at runtime.
func (p *Provider) WithPathResolver(fn func() string) *Provider {
	if p != nil {
		p.resolvePath = fn
	}
	return p
}

func (p *Provider) binary() string {
	if p == nil {
		return ""
	}
	if p.resolvePath != nil {
		if resolved := p.resolvePath(); resolved != "" {
			return resolved
		}
	}
	return p.path
}

// NewProvider creates a key-only provider using the installed system settings.
func NewProvider(settings string) *Provider {
	return &Provider{settings: settings, http: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// WithCLI binds the resolved Gemini CLI binary and neutral environment for
// dynamic model discovery.
func (p *Provider) WithCLI(path string, env []string) *Provider {
	if p == nil {
		return nil
	}
	p.path = path
	p.env = slices.Clone(env)
	return p
}

// Check verifies the selected key without generating content.
func (p *Provider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
	if m.Source != credential.Saved && m.Source != credential.Environment {
		return credential.Attention, credential.ErrUnsupported
	}
	if strings.TrimSpace(m.Key) == "" {
		return credential.Missing, nil
	}
	if strings.ContainsAny(m.Key, "\r\n\x00") || !secureSettings(p.settings) {
		return credential.Attention, credential.ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/v1beta/models?pageSize=1", nil)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	req.Header.Set("x-goog-api-key", m.Key)
	resp, err := p.http.Do(req)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return credential.Attention, credential.ErrUnavailable
	}
	return credential.Ready, nil
}

// SignIn reports that the deployment has no private Google sign-in channel.
func (*Provider) SignIn(context.Context, string, credential.Action) (credential.Progress, error) {
	return credential.Progress{}, credential.ErrUnsupported
}

// Launch verifies the key again and supplies settings that take precedence
// over Gemini's project dotenv loading. The runtime injects the selected key.
func (p *Provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	state, err := p.Check(ctx, m)
	if err != nil {
		return credential.Launch{}, err
	}
	if state != credential.Ready {
		return credential.Launch{}, credential.ErrUnavailable
	}
	return credential.Launch{Env: []string{
		SettingsEnv + "=" + p.settings,
		"GEMINI_CLI_HOME=" + m.Home,
		"GOOGLE_GEMINI_BASE_URL=" + apiURL,
		"GEMINI_API_KEY_AUTH_MECHANISM=x-goog-api-key",
		"GEMINI_CLI_CUSTOM_HEADERS=",
		"NODE_TLS_REJECT_UNAUTHORIZED=1",
		"NO_BROWSER=true",
		"HTTPS_PROXY=", "https_proxy=", "HTTP_PROXY=", "http_proxy=",
	}}, nil
}

// Gemini ignores system settings on writable or non-root-owned paths.
func secureSettings(path string) bool {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) {
		return false
	}
	for first := true; ; first = false {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm()&0o022 != 0 {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 || first && !info.Mode().IsRegular() || !first && !info.IsDir() {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}
