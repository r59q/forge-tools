package codex

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const (
	apiKeyEnv  = "CODEX_API_KEY" //nolint:gosec // G101: an environment variable name.
	apiURL     = "https://api.openai.com/v1"
	chatURL    = "https://chatgpt.com/backend-api"
	configFlag = "--config"
)

// Provider verifies keys and manages Codex's native account login.
type Provider struct {
	lifetime    context.Context //nolint:containedctx // device flows outlive requests and end with the service.
	stop        context.CancelFunc
	devices     sync.WaitGroup
	path        string
	resolvePath func() string
	env         []string
	keyCheck    *http.Client

	mu    sync.Mutex
	flows map[string]*deviceFlow
}

// NewProvider uses the resolved CLI binary and neutral service environment.
// Device flows are cancelled when lifetime ends.
func NewProvider(lifetime context.Context, path string, env []string) *Provider {
	lifetime, stop := context.WithCancel(lifetime)
	return &Provider{
		lifetime: lifetime, stop: stop, path: path, env: slices.Clone(env), flows: make(map[string]*deviceFlow),
		keyCheck: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Close cancels pending sign-ins and waits for their private staging files to be removed.
func (p *Provider) Close() {
	p.mu.Lock()
	p.stop()
	p.mu.Unlock()
	p.devices.Wait()
}

// SupportsDeviceAuth checks the configured CLI's local login help.
func (p *Provider) SupportsDeviceAuth(ctx context.Context, dir string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	exit, out, err := p.capture(ctx, dir, "login", "--help")
	return err == nil && exit.Code == 0 && bytes.Contains(out, []byte("--device-auth"))
}

// Check verifies a key against OpenAI or checks for a usable local ChatGPT login.
func (p *Provider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
	switch m.Source {
	case credential.Account:
		return p.checkAccount(ctx, m.Home)
	case credential.Environment, credential.Saved:
		return p.checkKey(ctx, m.Key)
	default:
		return credential.Attention, credential.ErrUnsupported
	}
}

func (p *Provider) checkKey(ctx context.Context, key string) (credential.State, error) {
	if strings.TrimSpace(key) == "" {
		return credential.Missing, nil
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return credential.Attention, credential.ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/models", nil)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := p.keyCheck.Do(req)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return credential.Attention, credential.ErrUnavailable
	}
	return credential.Ready, nil
}

// Launch constrains Codex to one billing method and supplies its redaction values.
func (p *Provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	launch := credential.Launch{
		Env: []string{"CODEX_HOME=" + m.Home, "RUST_LOG=off"},
		Args: []string{configFlag, `model_provider="openai"`,
			configFlag, "chatgpt_base_url=" + quote(chatURL),
			configFlag, `shell_environment_policy.exclude=["OPENAI_API_KEY","CODEX_API_KEY","FORGE_AGENTS_MCP_TOKEN"]`},
	}
	switch m.Source {
	case credential.Account:
		secrets, err := accountSecrets(m.Home)
		if err != nil {
			return credential.Launch{}, credential.ErrUnavailable
		}
		launch.Args = append(launch.Args, configFlag, `openai_base_url=""`)
		launch.Args = append(launch.Args, accountArgs()...)
		launch.Secrets = secrets
	case credential.Environment, credential.Saved:
		if state, err := p.checkKey(ctx, m.Key); err != nil || state != credential.Ready {
			return credential.Launch{}, credential.ErrUnavailable
		}
		launch.Args = append(launch.Args, configFlag, `forced_login_method="api"`,
			configFlag, `cli_auth_credentials_store="ephemeral"`, configFlag, "openai_base_url="+quote(apiURL))
		launch.Env = append(launch.Env, apiKeyEnv+"="+m.Key)
	default:
		return credential.Launch{}, credential.ErrUnsupported
	}
	return launch, nil
}

func accountArgs() []string {
	return []string{configFlag, `forced_login_method="chatgpt"`, configFlag, `cli_auth_credentials_store="file"`}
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

func (p *Provider) command(home string, args []string) executor.Command {
	env := append(slices.Clone(p.env), "HOME="+home, "CODEX_HOME="+home, "LANG=C", "LC_ALL=C", "RUST_LOG=off")
	return executor.Command{Path: p.binary(), Dir: home, Env: env, Args: args}
}

func (p *Provider) capture(ctx context.Context, home string, args ...string) (executor.Exit, []byte, error) {
	var out []byte
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, p.command(home, args), func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, 16<<10))
	})
	return exit, out, err
}
