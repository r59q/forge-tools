package agy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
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
	privateDirMode     = 0o700
	privateFileMode    = 0o600
	privateMask        = 0o077
	tempNameRandomSize = 8
)

// Provider verifies Gemini Developer API keys for Antigravity CLI's direct
// Gemini provider mode. Headless Google subscription sign-in is unsupported.
type Provider struct {
	http *http.Client
}

// NewProvider creates a key-only provider for Antigravity CLI.
func NewProvider() *Provider {
	return &Provider{http: newKeyCheckClient()}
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

// Check verifies the selected Gemini API key without generating content.
// Account sign-in is unsupported in headless deployments.
// jscpd:ignore-start - each adapter owns its own API-key verification rules.
func (p *Provider) Check(ctx context.Context, m credential.Material) (credential.State, error) {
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

// SignIn reports that Antigravity CLI has no verified headless Google sign-in
// channel for remote subscribers.
func (*Provider) SignIn(context.Context, string, credential.Action) (credential.Progress, error) {
	return credential.Progress{}, credential.ErrUnsupported
}

// Launch re-verifies the selected Gemini API key, writes the private
// modelProvider setting inside m.Home, removes competing cached OAuth files,
// and pins the process environment to direct Gemini API key billing. The
// runtime injects HOME and GEMINI_API_KEY.
func (p *Provider) Launch(ctx context.Context, m credential.Material) (credential.Launch, error) {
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

func keyLaunchEnv() []string {
	return []string{
		"GOOGLE_GEMINI_BASE_URL=" + apiURL,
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

func prepareKeyHome(home string) error {
	if home == "" || !filepath.IsAbs(home) || home != filepath.Clean(home) {
		return credential.ErrStorage
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || info.Mode().Perm()&privateMask != 0 {
		return credential.ErrStorage
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return credential.ErrStorage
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

func clearCachedOAuth(root *os.Root) error {
	for _, name := range []string{
		"antigravity-oauth-token",
		"antigravity-oauth-token-unified",
		"antigravity-oauth-token-unified-session",
	} {
		err := root.Remove(cliDataDir + "/" + name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return credential.ErrStorage
		}
	}
	return nil
}

func writeKeySettings(root *os.Root) error {
	info, err := root.Lstat(cliSettingsPath)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&privateMask != 0 {
			return credential.ErrStorage
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return credential.ErrStorage
	}
	tmp, err := tempSettingsName()
	if err != nil {
		return credential.ErrStorage
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return credential.ErrStorage
	}
	defer func() { _ = root.Remove(tmp) }()
	_, writeErr := f.WriteString(geminiKeySettings)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		return credential.ErrStorage
	}
	if err := root.Rename(tmp, cliSettingsPath); err != nil {
		return credential.ErrStorage
	}
	return nil
}

func tempSettingsName() (string, error) {
	var raw [tempNameRandomSize]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return cliDataDir + "/.settings-" + hex.EncodeToString(raw[:]), nil
}
