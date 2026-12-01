package main

import (
	"os"
	"path/filepath"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/claude"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/gemini"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type registration struct {
	adapter adapter.Adapter
	setup   credential.Client
}

// registrations lists the deployment key and scoped MCP settings of each CLI.
//
//nolint:gochecknoglobals // a fixed table of supported clients.
var registrations = map[string]registration{
	claude.Name: {claude.Adapter{}, credential.Client{KeyEnv: "ANTHROPIC_API_KEY", AdapterEnv: []string{"MCP_TOOL_TIMEOUT"}}},
	codex.Name:  {codex.Adapter{}, credential.Client{KeyEnv: "OPENAI_API_KEY", AdapterEnv: []string{codex.TokenEnv}}},
	gemini.Name: {gemini.Adapter{}, credential.Client{KeyEnv: "GEMINI_API_KEY", AdapterEnv: []string{gemini.SettingsEnv}}},
}

func (s settings) clientVariable(name string) string {
	if name == s.TokenEnv || name == s.checkouts.tokenEnv {
		return ""
	}
	return os.Getenv(name)
}

func (s settings) credentials(dir string) (*credential.Runtime, error) {
	clients := make(map[string]credential.Client, len(s.clients))
	for name := range s.clients {
		clients[name] = registrations[name].setup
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
