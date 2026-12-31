package agy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

// KeyEnv names the Gemini Developer API key variable read by Antigravity CLI
// when modelProvider is set to "gemini".
const KeyEnv = "GEMINI_API_KEY" //nolint:gosec // G101: an environment variable name.

const (
	apiURL             = "https://generativelanguage.googleapis.com"
	geminiDir          = ".gemini"
	cliDataDir         = ".gemini/antigravity-cli"
	cliSettingsPath    = cliDataDir + "/settings.json"
	geminiKeySettings  = "{\"modelProvider\":\"gemini\"}\n"
	keyCheckTimeout    = 10 * time.Second
	helpCheckTimeout   = 5 * time.Second
	privateDirMode     = 0o700
	privateFileMode    = 0o600
	privateMask        = 0o077
	tempNameRandomSize = 8
)

// Provider verifies Gemini Developer API keys and optionally manages
// Antigravity CLI's native Google account sign-in flow.
type Provider struct {
	http        *http.Client
	lifetime    context.Context //nolint:containedctx // sign-in flows outlive requests and end with the service.
	stop        context.CancelFunc
	flowsWG     sync.WaitGroup
	path        string
	resolvePath func() string
	env         []string

	mu    sync.Mutex
	flows map[string]*loginFlow
}

// NewProvider creates a key-only provider for Antigravity CLI.
func NewProvider() *Provider {
	return &Provider{http: newKeyCheckClient()}
}

// NewAccountProvider creates a provider for Antigravity CLI that supports both
// Gemini Developer API keys and native Google account sign-in via the resolved
// CLI binary. Pending sign-ins are cancelled when lifetime ends.
func NewAccountProvider(lifetime context.Context, path string, env []string) *Provider {
	lifetime, stop := context.WithCancel(lifetime)
	return &Provider{
		http:     newKeyCheckClient(),
		lifetime: lifetime,
		stop:     stop,
		path:     path,
		env:      slices.Clone(env),
		flows:    make(map[string]*loginFlow),
	}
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

// Close cancels pending sign-ins and waits for private staging files to be removed.
func (p *Provider) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.stop != nil {
		p.stop()
	}
	p.mu.Unlock()
	p.flowsWG.Wait()
}

// SupportsAccountLogin reports whether the configured agy binary supports
// headless --no-browser login and --status checks.
func (p *Provider) SupportsAccountLogin(ctx context.Context, dir string) bool {
	if p == nil || p.path == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, helpCheckTimeout)
	defer cancel()
	exit, out, err := p.capture(ctx, dir, "login", "--help")
	combined := append(slices.Clone(out), exit.Stderr...)
	return err == nil && exit.Code == 0 &&
		bytes.Contains(combined, []byte("--no-browser")) &&
		bytes.Contains(combined, []byte("--status"))
}

func newKeyCheckClient() *http.Client {
	return &http.Client{
		Timeout: keyCheckTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (p *Provider) client() *http.Client {
	if p != nil && p.http != nil {
		return p.http
	}
	return newKeyCheckClient()
}

// Check verifies the selected Gemini API key or the subscriber's native
// Antigravity account login.
// jscpd:ignore-start - each adapter owns its own API-key verification rules.
func (p *Provider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
	if m.Source == credential.Account {
		if p == nil || p.path == "" {
			return credential.Attention, credential.ErrUnsupported
		}
		return p.checkAccount(ctx, m.Home)
	}
	if m.Source != credential.Saved && m.Source != credential.Environment {
		return credential.Attention, credential.ErrUnsupported
	}
	if strings.TrimSpace(m.Key) == "" {
		return credential.Missing, nil
	}
	if strings.ContainsAny(m.Key, "\r\n\x00") {
		return credential.Attention, credential.ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/v1beta/models?pageSize=1", nil)
	if err != nil {
		return credential.Attention, credential.ErrUnavailable
	}
	req.Header.Set("x-goog-api-key", m.Key)
	resp, err := p.client().Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return credential.Attention, ctxErr
		}
		return credential.Attention, credential.ErrUnavailable
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return credential.Attention, credential.ErrUnavailable
	}
	return credential.Ready, nil
}

// jscpd:ignore-end

// Launch prepares an isolated per-turn environment and private home for either
// direct Gemini API key billing or the subscriber's native Google account.
func (p *Provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
	if m.Source == credential.Account {
		return p.launchAccount(ctx, m)
	}
	state, err := p.Check(ctx, m)
	if err != nil {
		return credential.Launch{}, err
	}
	if state != credential.Ready {
		return credential.Launch{}, credential.ErrUnavailable
	}
	if err := prepareKeyHome(m.Home); err != nil {
		return credential.Launch{}, err
	}
	return credential.Launch{Env: keyLaunchEnv()}, nil
}

func (p *Provider) launchAccount(ctx context.Context, m credential.Material) (credential.Launch, error) {
	if p == nil || p.path == "" {
		return credential.Launch{}, credential.ErrUnsupported
	}
	state, err := p.checkAccount(ctx, m.Home)
	if err != nil {
		return credential.Launch{}, err
	}
	if state != credential.Ready {
		return credential.Launch{}, credential.ErrUnavailable
	}
	secrets, err := prepareAccountHome(m.Home)
	if err != nil {
		return credential.Launch{}, err
	}
	return credential.Launch{Env: accountLaunchEnv(), Secrets: secrets}, nil
}

func commonClearedEnv() []string {
	return []string{
		"AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"GOOGLE_API_KEY=",
		"AGY_ADC_AUTH=",
		"AGY_LLM_GATEWAY_URL=",
		"AGY_LLM_GATEWAY_API_KEY=",
		"GOOGLE_APPLICATION_CREDENTIALS=",
		"CLOUD_CODE_URL=",
		"HTTPS_PROXY=",
		"https_proxy=",
		"HTTP_PROXY=",
		"http_proxy=",
		"ALL_PROXY=",
		"all_proxy=",
	}
}

func keyLaunchEnv() []string {
	return append([]string{"GOOGLE_GEMINI_BASE_URL=" + apiURL}, commonClearedEnv()...)
}

func accountLaunchEnv() []string {
	return append([]string{"GOOGLE_GEMINI_BASE_URL=", KeyEnv + "="}, commonClearedEnv()...)
}

func (p *Provider) command(home string, args []string, stdin io.Reader) executor.Command {
	env := slices.Clone(p.env)
	env = append(env, "HOME="+home, "LANG=C", "LC_ALL=C")
	env = append(env, accountLaunchEnv()...)
	return executor.Command{Path: p.binary(), Dir: home, Env: env, Args: args, StdinReader: stdin}
}

func (p *Provider) capture(ctx context.Context, home string, args ...string) (executor.Exit, []byte, error) {
	var out []byte
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, p.command(home, args, nil), func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, 16<<10))
	})
	return exit, out, err
}

func openPrivateHome(home string) (*os.Root, error) {
	if home == "" || !filepath.IsAbs(home) || home != filepath.Clean(home) {
		return nil, credential.ErrStorage
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&privateMask != 0 {
		return nil, credential.ErrStorage
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, credential.ErrStorage
	}
	return root, nil
}

func prepareKeyHome(home string) error {
	root, err := openPrivateHome(home)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := ensurePrivateSubdir(root, geminiDir); err != nil {
		return err
	}
	if err := ensurePrivateSubdir(root, cliDataDir); err != nil {
		return err
	}
	if err := clearCachedOAuth(root); err != nil {
		return err
	}
	return writeKeySettings(root)
}

func ensurePrivateSubdir(root *os.Root, rel string) error {
	if err := root.Mkdir(rel, privateDirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return credential.ErrStorage
	}
	info, err := root.Lstat(rel)
	if err != nil || !info.IsDir() || info.Mode().Perm()&privateMask != 0 {
		return credential.ErrStorage
	}
	return nil
}

func oauthTokenFileNames() []string {
	return []string{
		"antigravity-oauth-token",
		"antigravity-oauth-token-unified",
		"antigravity-oauth-token-unified-session",
	}
}

func clearCachedOAuth(root *os.Root) error {
	for _, name := range oauthTokenFileNames() {
		err := root.Remove(cliDataDir + "/" + name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return credential.ErrStorage
		}
	}
	return nil
}

func writePrivateFile(root *os.Root, rel string, content []byte) error {
	info, err := root.Lstat(rel)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&privateMask != 0 {
			return credential.ErrStorage
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return credential.ErrStorage
	}
	tmp, err := tempPrivateName()
	if err != nil {
		return credential.ErrStorage
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return credential.ErrStorage
	}
	defer func() { _ = root.Remove(tmp) }()
	_, writeErr := f.Write(content)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		return credential.ErrStorage
	}
	if err := root.Rename(tmp, rel); err != nil {
		return credential.ErrStorage
	}
	return nil
}

func writeKeySettings(root *os.Root) error {
	return writePrivateFile(root, cliSettingsPath, []byte(geminiKeySettings))
}

func tempPrivateName() (string, error) {
	var raw [tempNameRandomSize]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return cliDataDir + "/.tmp-" + hex.EncodeToString(raw[:]), nil
}
