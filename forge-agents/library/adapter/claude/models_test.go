package claude

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestProviderModelsAPIAndCLIHelp(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-claude")
	help := `#!/bin/sh
cat <<'EOF'
Usage: claude [options]

Options:
  --model <model>                       Model for the current session. Use an
                                        alias for the latest model (e.g.
                                        'fable', 'opus', or 'sonnet') or a
                                        model's full name.
  -n, --name <name>                     Set a display name
EOF
`
	if err := os.WriteFile(script, []byte(help), 0o700); err != nil {
		t.Fatal(err)
	}

	p := NewProvider(script, []string{"PATH=" + os.Getenv("PATH")})
	p.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != apiURL+"/v1/models?limit=100" ||
			r.Header.Get("x-api-key") != "sk-ant-valid" ||
			r.Header.Get("anthropic-version") != anthropicVer {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(
				`{"data":[{"id":"claude-sonnet-4-6","display_name":"Claude Sonnet 4.6"},{"id":"claude-opus-4-6","display_name":"Claude Opus 4.6"}]}`,
			)),
		}, nil
	})

	// API key queries Anthropic /v1/models dynamically.
	apiModels, err := p.Models(t.Context(), credential.Material{
		Source: credential.Saved,
		Key:    "sk-ant-valid",
		Home:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("api Models: %v", err)
	}
	if len(apiModels) != 2 || apiModels[0].ID != "claude-sonnet-4-6" || apiModels[0].DisplayName != "Claude Sonnet 4.6" ||
		!slices.Contains(apiModels[0].Efforts, "high") {
		t.Fatalf("unexpected api models: %+v", apiModels)
	}

	// Account mode parses aliases dynamically from claude --help.
	acctModels, err := p.Models(t.Context(), credential.Material{
		Source: credential.Account,
		Home:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("account Models: %v", err)
	}
	if len(acctModels) != 3 || acctModels[0].ID != "fable" || acctModels[0].DisplayName != "Claude Fable" ||
		acctModels[1].ID != "opus" || acctModels[2].ID != "sonnet" {
		t.Fatalf("unexpected account help models: %+v", acctModels)
	}
}
