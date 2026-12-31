package claude

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const (
	configEnv    = "CLAUDE_CONFIG_DIR="
	apiURL       = "https://api.anthropic.com"
	anthropicVer = "2023-06-01"
)

// Provider verifies Anthropic keys and observes subscriber-owned native logins.
type Provider struct {
	path        string
	resolvePath func() string
	env         []string
	http        *http.Client
	locks       sync.Map // per-profile mutexes serialize setup transitions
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

// NewProvider uses the resolved Claude executable and neutral process settings.
func NewProvider(path string, env []string) *Provider {
	return &Provider{path: path, env: slices.Clone(env), http: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Check reports the selected key's validity or the subscriber's native readiness.
func (p *Provider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
	switch m.Source {
	case credential.Account:
		f, err := readFlow(m.Home)
		if err != nil {
			return credential.Attention, err
		}
		if f.Phase != credential.Completed {
			return credential.Missing, nil
		}
		return p.status(ctx, m.Home, f.config(m.Home))
	case credential.Saved, credential.Environment:
		return p.checkKey(ctx, m.Key)
	default:
		return credential.Attention, credential.ErrUnsupported
	}
}

func (p *Provider) checkKey(ctx context.Context, key string) (credential.State, error) {
	if key == "" {
		return credential.Missing, nil
	}
	// A native token pasted into key setup must never be sent as an API key.
	if strings.HasPrefix(strings.TrimSpace(key), "sk-ant-oat") || strings.HasPrefix(strings.TrimSpace(key), "sk-ant-ort") {
		return credential.Attention, credential.ErrUnavailable
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return credential.Attention, credential.ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/v1/models?limit=1", nil)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", anthropicVer)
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

func accountArgs() []string {
	return []string{"--setting-sources", "", "--settings", `{"forceLoginMethod":"claudeai"}`}
}

// Launch verifies the selected source and pins the CLI to its private configuration.
func (p *Provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	if m.Source == credential.Account {
		f, err := readFlow(m.Home)
		if err != nil || f.Phase != credential.Completed {
			return credential.Launch{}, credential.ErrUnavailable
		}
		dir := f.config(m.Home)
		if state, err := p.status(ctx, m.Home, dir); err != nil || state != credential.Ready {
			return credential.Launch{}, credential.ErrUnavailable
		}
		return credential.Launch{Args: accountArgs(), Env: []string{configEnv + dir}}, nil
	}
	if state, err := p.Check(ctx, m); err != nil || state != credential.Ready {
		return credential.Launch{}, credential.ErrUnavailable
	}
	return credential.Launch{Args: []string{"--setting-sources", "", "--bare"}}, nil
}
