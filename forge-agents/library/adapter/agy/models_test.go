package agy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

func writeFakeAgyModelsScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProviderModelsAccountAndKey(t *testing.T) {
	script := writeFakeAgyModelsScript(t, `
if [ "$1" != "models" ]; then
  exit 2
fi
if [ -n "$GEMINI_API_KEY" ]; then
  grep -q '"modelProvider":"gemini"' "$HOME/.gemini/antigravity-cli/settings.json" || exit 3
  printf 'status line without tab\n'
  printf 'gemini-4-neon-high\tGemini 4 Neon (High)\n'
  printf -- '-bad-flag\tIgnored\n'
  printf 'bad space\tIgnored\n'
  printf 'gemini-4-carbon-high\tGemini 4 Carbon (High)\n'
else
  printf 'gemini-neon-high\tGemini Neon (High)\n'
  printf 'gemini-helium-high\tGemini Helium (High)\n'
fi
`)

	p := NewAccountProvider(t.Context(), script, []string{"PATH=" + os.Getenv("PATH")})
	defer p.Close()

	keyHome := newPrivateHome(t)
	keyModels, err := p.Models(t.Context(), credential.Material{
		Source: credential.Saved,
		Key:    "synthetic-gemini-key",
		Home:   keyHome,
	})
	if err != nil {
		t.Fatalf("key Models error: %v", err)
	}
	if len(keyModels) != 2 || keyModels[0].ID != "gemini-4-neon-high" || keyModels[0].DisplayName != "Gemini 4 Neon (High)" ||
		keyModels[1].ID != "gemini-4-carbon-high" {
		t.Fatalf("unexpected key models: %+v", keyModels)
	}

	acctHome := newPrivateHome(t)
	acctModels, err := p.Models(t.Context(), credential.Material{
		Source: credential.Account,
		Key:    "must-not-be-passed",
		Home:   acctHome,
	})
	if err != nil {
		t.Fatalf("account Models error: %v", err)
	}
	if len(acctModels) != 2 || acctModels[0].ID != "gemini-neon-high" || acctModels[1].DisplayName != "Gemini Helium (High)" {
		t.Fatalf("unexpected account models: %+v", acctModels)
	}
}
