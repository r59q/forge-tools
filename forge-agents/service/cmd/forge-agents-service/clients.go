package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/agy"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/gemini"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type registration struct {
	adapter adapter.Adapter
	setup   credential.Client
}

const defaultGeminiSettings = gemini.DefaultSettingsPath

// registrations lists the deployment key and scoped MCP settings of each CLI.
//
//nolint:gochecknoglobals // a fixed table of supported clients.
var registrations = map[string]registration{
	agy.Name:    {adapter: agy.Adapter{}, setup: credential.Client{KeyEnv: agy.KeyEnv}},
	claude.Name: {adapter: claude.Adapter{}, setup: credential.Client{KeyEnv: "ANTHROPIC_API_KEY", AdapterEnv: []string{"MCP_TOOL_TIMEOUT"}}},
	codex.Name:  {adapter: codex.Adapter{}, setup: credential.Client{KeyEnv: "OPENAI_API_KEY", AdapterEnv: []string{codex.TokenEnv}}},
	gemini.Name: {
		adapter: gemini.Adapter{ManagedSettings: true},
		setup:   credential.Client{KeyEnv: "GEMINI_API_KEY", AdapterEnv: []string{gemini.MCPURLEnv, gemini.MCPTokenEnv, gemini.MCPTimeoutEnv}},
	},
}

func (s settings) clientVariable(name string) string {
	if name == s.TokenEnv || name == s.checkouts.tokenEnv {
		return ""
	}
	return os.Getenv(name)
}

func (s settings) credentials(ctx context.Context, dir string, resolved map[string]agent.Client) (*credential.Runtime, func(), error) {
	clients := make(map[string]credential.Client, len(resolved))
	var closers []func()
	closeProviders := func() {
		for _, fn := range closers {
			fn()
		}
	}
	for name, client := range resolved {
		reg := registrations[name]
		setup := reg.setup
		switch name {
		case agy.Name:
			p := agy.NewAccountProvider(ctx, client.Path, s.clientEnv()).WithPathResolver(client.ResolvePath)
			setup.Provider = p
			setup.Account = s.agyAccountLogin && s.delegationFile != "" && p.SupportsAccountLogin(ctx, dir)
			closers = append(closers, p.Close)
		case claude.Name:
			p := claude.NewProvider(client.Path, s.clientEnv()).WithPathResolver(client.ResolvePath)
			setup.Provider = p
			setup.Account = s.claudeAssistedLogin && s.delegationFile != "" && p.SupportsLogin(ctx, dir)
		case codex.Name:
			p := codex.NewProvider(ctx, client.Path, s.clientEnv()).WithPathResolver(client.ResolvePath)
			setup.Provider = p
			setup.Account = s.codexDeviceAuth && s.delegationFile != "" && p.SupportsDeviceAuth(ctx, dir)
			closers = append(closers, p.Close)
		case gemini.Name:
			setup.Provider = gemini.NewProvider(s.geminiSettings).WithCLI(client.Path, s.clientEnv()).WithPathResolver(client.ResolvePath)
		}
		clients[name] = setup
	}
	r, err := credential.Open(filepath.Join(dir, "credentials"), clients, s.clientVariable)
	if err != nil {
		closeProviders()
	}
	return r, closeProviders, err
}

func (s settings) clientEnv() []string {
	var env []string
	for _, name := range []string{"PATH", "LANG", "LC_ALL", "TZ"} {
		if value := s.clientVariable(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}
