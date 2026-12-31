package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const maxModelsOutput = 512 << 10

type cliModel struct {
	ModelID     string `json:"modelId"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
}

// Models discovers available models from the installed Gemini CLI binary.
func (p *Provider) Models(ctx context.Context, m credential.Material) ([]credential.Model, error) {
	bin := p.binary()
	if bin == "" {
		return nil, nil
	}
	if m.Source != credential.Environment && m.Source != credential.Saved {
		return nil, credential.ErrUnsupported
	}
	env := slices.Clone(p.env)
	env = append(env,
		"HOME="+m.Home,
		"GEMINI_CLI_HOME="+m.Home,
		"LANG=C",
		"LC_ALL=C",
		"NO_BROWSER=true",
		"HTTPS_PROXY=", "https_proxy=", "HTTP_PROXY=", "http_proxy=",
	)
	if p.settings != "" {
		env = append(env, SettingsEnv+"="+p.settings)
	}
	cmd := executor.Command{
		Path: bin,
		Dir:  m.Home,
		Env:  env,
		Args: []string{"models", "-o", "json"},
	}
	var out []byte
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, cmd, func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, maxModelsOutput+1))
	})
	if err != nil || exit.Code != 0 || len(out) == 0 || len(out) > maxModelsOutput {
		return nil, nil
	}
	return parseModelsJSON(out), nil
}

func parseModelsJSON(raw []byte) []credential.Model {
	trimmed := bytes.TrimSpace(raw)
	if idx := bytes.IndexByte(trimmed, '['); idx > 0 {
		trimmed = trimmed[idx:]
	}
	var items []cliModel
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil
	}
	out := make([]credential.Model, 0, len(items))
	for _, item := range items {
		id := firstNonEmpty(item.ModelID, item.ID, item.Name)
		if id == "" || adapter.CheckModel(id) != nil {
			continue
		}
		display := firstNonEmpty(item.DisplayName, item.Name, id)
		out = append(out, credential.Model{
			ID:          id,
			DisplayName: display,
			Description: strings.TrimSpace(item.Description),
		})
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
