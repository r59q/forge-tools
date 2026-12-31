package gemini

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

func TestProviderModelsParsesCLICatalog(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-gemini")
	body := `#!/bin/sh
if [ "$1" != "models" ] || [ "$2" != "-o" ] || [ "$3" != "json" ]; then
  exit 2
fi
printf 'Loaded CLI registry\n'
cat <<'EOF'
[
  {"modelId":"auto","displayName":"Auto","description":"Automatic routing"},
  {"modelId":"gemini-3.5-flash","displayName":"gemini-3.5-flash","description":""},
  {"modelId":"-invalid","displayName":"Ignored"}
]
EOF
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	p := NewProvider("").WithCLI(script, []string{"PATH=" + os.Getenv("PATH")})
	models, err := p.Models(t.Context(), credential.Material{
		Source: credential.Environment,
		Key:    "synthetic-key",
		Home:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Models error: %v", err)
	}
	if len(models) != 2 || models[0].ID != "auto" || models[0].DisplayName != "Auto" ||
		models[1].ID != "gemini-3.5-flash" {
		t.Fatalf("unexpected gemini models: %+v", models)
	}
}
