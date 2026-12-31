package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

// capture runs only noninteractive help and status commands. Diagnostics stay private.
func (p *Provider) capture(ctx context.Context, home, config string, args ...string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	env := append(slices.Clone(p.env), "HOME="+home, configEnv+config)
	cmd := executor.Command{Path: p.binary(), Dir: home, Env: env, Args: args}
	const limit = 16 << 10
	var out []byte
	exit, err := (executor.Local{StderrLimit: 1}).Run(ctx, cmd, func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, limit+1))
	})
	if err != nil || len(out) > limit {
		return 0, nil, credential.ErrUnavailable
	}
	return exit.Code, out, nil
}

// SupportsLogin reports whether this executable offers native subscription sign-in.
func (p *Provider) SupportsLogin(ctx context.Context, dir string) bool {
	exit, out, err := p.capture(ctx, dir, dir, "auth", "login", "--help")
	return err == nil && exit == 0 && bytes.Contains(out, []byte("--claudeai"))
}

func (p *Provider) status(ctx context.Context, home, config string) (credential.State, error) {
	info, err := os.Lstat(config)
	if errors.Is(err, os.ErrNotExist) {
		return credential.Missing, nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return credential.Attention, credential.ErrStorage
	}
	args := append(accountArgs(), "auth", "status", "--json")
	exit, out, err := p.capture(ctx, home, config, args...)
	var s struct {
		LoggedIn                                               bool
		AuthMethod, APIProvider, APIKeySource, ConfigDirectory string
		LoginExpiresAt                                         *time.Time
	}
	if err != nil || json.Unmarshal(out, &s) != nil || s.ConfigDirectory != config || s.APIProvider != "firstParty" {
		return credential.Attention, credential.ErrUnavailable
	}
	if exit == 1 && !s.LoggedIn && s.AuthMethod == "none" {
		return credential.Missing, nil
	}
	if exit != 0 || !s.LoggedIn {
		return credential.Attention, credential.ErrUnavailable
	}
	if s.AuthMethod != "claude.ai" || s.APIKeySource != "" || s.LoginExpiresAt != nil && !time.Now().Before(*s.LoginExpiresAt) {
		return credential.Attention, nil
	}
	return credential.Ready, nil
}
