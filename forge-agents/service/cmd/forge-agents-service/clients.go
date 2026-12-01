package main

import (
	"os"
	"path/filepath"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/gemini"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type registration struct {
	adapter  adapter.Adapter
	setup    credential.Client
	provider func(path string) credential.Provider
}

// registrations lists the deployment key and scoped MCP settings of each CLI.
//
//nolint:gochecknoglobals // a fixed table of supported clients.
var registrations = map[string]registration{
	claude.Name: {adapter: claude.Adapter{}, setup: credential.Client{KeyEnv: "ANTHROPIC_API_KEY", AdapterEnv: []string{"MCP_TOOL_TIMEOUT"}}},
	codex.Name:  {adapter: codex.Adapter{}, setup: credential.Client{KeyEnv: "OPENAI_API_KEY", AdapterEnv: []string{codex.TokenEnv}}},
	gemini.Name: {adapter: gemini.Adapter{}, setup: credential.Client{KeyEnv: "GEMINI_API_KEY", AdapterEnv: []string{gemini.SettingsEnv}}},
}

func (s settings) clientVariable(name string) string {
	if name == s.TokenEnv || name == s.checkouts.tokenEnv {
		return ""
	}
	return os.Getenv(name)
}

func (s settings) credentials(dir string, resolved map[string]agent.Client) (*credential.Runtime, error) {
	clients := make(map[string]credential.Client, len(resolved))
	for name, client := range resolved {
		reg := registrations[name]
		setup := reg.setup
		if reg.provider != nil {
			setup.Provider = reg.provider(client.Path)
		}
		clients[name] = setup
	}
	return credential.Open(filepath.Join(dir, "credentials"), clients, s.clientVariable)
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
