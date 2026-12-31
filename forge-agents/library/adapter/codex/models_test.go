package codex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

func writeFakeCodexScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProviderModelsParsesVisibilityPriorityAndEfforts(t *testing.T) {
	const payload = `{
  "models": [
    {
      "slug": "gpt-6.1-terra",
      "display_name": "GPT-6.1 Terra",
      "description": "Fast coding model.",
      "visibility": "list",
      "supported_in_api": true,
      "priority": 7,
      "default_reasoning_level": "medium",
      "supported_reasoning_levels": [{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"max"},{"effort":"ultra"},{"effort":"unknown"}]
    },
    {
      "slug": "gpt-daybreak-hidden",
      "display_name": "Hidden Internal",
      "visibility": "hide",
      "supported_in_api": true,
      "priority": 0
    },
    {
      "slug": "gpt-6-astra",
      "display_name": "GPT-6-Astra",
      "description": "Frontier ChatGPT model.",
      "visibility": "list",
      "supported_in_api": false,
      "priority": 2,
      "default_reasoning_level": "high",
      "supported_reasoning_levels": [{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"}]
    }
  ]
}`

	script := writeFakeCodexScript(t, `
has_bundled=0
for arg in "$@"; do
  if [ "$arg" = "--bundled" ]; then has_bundled=1; fi
done
if [ "$has_bundled" = "0" ] && [ -f "$CODEX_HOME/fail-live" ]; then
  echo "network error" >&2
  exit 1
fi
cat <<'EOF'
`+payload+`
EOF
`)

	p := NewProvider(t.Context(), script, []string{"PATH=" + os.Getenv("PATH")})
	defer p.Close()

	// API key source uses --bundled and filters to supported_in_api == true.
	apiHome := t.TempDir()
	apiModels, err := p.Models(t.Context(), credential.Material{Source: credential.Environment, Key: "synthetic-key", Home: apiHome})
	if err != nil {
		t.Fatalf("api Models: %v", err)
	}
	if len(apiModels) != 1 || apiModels[0].ID != "gpt-6.1-terra" || apiModels[0].DefaultEffort != "medium" ||
		!slices.Equal(apiModels[0].Efforts, []string{"low", "medium", "high", "max", "ultra"}) {
		t.Fatalf("unexpected api models: %+v", apiModels)
	}

	// Account source falls back to --bundled when live refresh fails and keeps ChatGPT models sorted by priority.
	acctHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(acctHome, "fail-live"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	acctModels, err := p.Models(t.Context(), credential.Material{Source: credential.Account, Home: acctHome})
	if err != nil {
		t.Fatalf("account Models: %v", err)
	}
	if len(acctModels) != 2 || acctModels[0].ID != "gpt-6-astra" || acctModels[1].ID != "gpt-6.1-terra" {
		t.Fatalf("unexpected account models: %+v", acctModels)
	}
}
