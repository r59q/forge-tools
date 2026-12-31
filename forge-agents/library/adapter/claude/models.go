package claude

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const (
	maxAPIModelsOutput  = 512 << 10
	maxHelpModelsOutput = 256 << 10
)

type apiModelsPayload struct {
	Data []struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"data"`
}

func supportedClaudeEfforts() []string {
	return []string{"low", "medium", "high", "xhigh", "max"}
}

// Models discovers available Claude models dynamically. API-key sources query
// Anthropic's models API and fall back to aliases advertised by the installed
// CLI's --help output; native account mode reads the CLI's advertised aliases.
func (p *Provider) Models(ctx context.Context, m credential.Material) ([]credential.Model, error) {
	if p == nil {
		return nil, nil
	}
	switch m.Source {
	case credential.Environment, credential.Saved:
		if models := p.apiModels(ctx, m.Key); len(models) > 0 {
			return models, nil
		}
		return p.helpModels(ctx, m.Home), nil
	case credential.Account:
		return p.helpModels(ctx, m.Home), nil
	default:
		return nil, credential.ErrUnsupported
	}
}

func (p *Provider) apiModels(ctx context.Context, key string) []credential.Model {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.HasPrefix(trimmed, "sk-ant-oat") || strings.HasPrefix(trimmed, "sk-ant-ort") ||
		strings.ContainsAny(key, "\r\n\x00") {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/v1/models?limit=100", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", anthropicVer)
	resp, err := p.http.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIModelsOutput+1))
	if err != nil || len(body) > maxAPIModelsOutput {
		return nil
	}
	var payload apiModelsPayload
	if json.Unmarshal(body, &payload) != nil {
		return nil
	}
	efforts := supportedClaudeEfforts()
	out := make([]credential.Model, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || adapter.CheckModel(id) != nil {
			continue
		}
		display := strings.TrimSpace(item.DisplayName)
		if display == "" {
			display = id
		}
		out = append(out, credential.Model{
			ID:          id,
			DisplayName: display,
			Efforts:     slices.Clone(efforts),
		})
	}
	return out
}

func (p *Provider) helpModels(ctx context.Context, home string) []credential.Model {
	bin := p.binary()
	if bin == "" || home == "" {
		return nil
	}
	env := append(slices.Clone(p.env), "HOME="+home, configEnv+home, "LANG=C", "LC_ALL=C")
	cmd := executor.Command{Path: bin, Dir: home, Env: env, Args: []string{"--help"}}
	var out []byte
	exit, err := (executor.Local{StderrLimit: 1}).Run(ctx, cmd, func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, maxHelpModelsOutput+1))
	})
	if err != nil || exit.Code != 0 || len(out) > maxHelpModelsOutput {
		return nil
	}
	return parseHelpModelAliases(string(out))
}

func parseHelpModelAliases(help string) []credential.Model {
	section := extractModelHelpSection(help)
	if section == "" {
		return nil
	}
	efforts := supportedClaudeEfforts()
	var out []credential.Model
	var seen []string
	for {
		_, after, ok := strings.Cut(section, "'")
		if !ok {
			break
		}
		alias, rest, ok := strings.Cut(after, "'")
		if !ok {
			break
		}
		section = rest
		if !isModelAlias(alias) || slices.Contains(seen, alias) {
			continue
		}
		seen = append(seen, alias)
		out = append(out, credential.Model{
			ID:          alias,
			DisplayName: formatClaudeAlias(alias),
			Efforts:     slices.Clone(efforts),
		})
	}
	return out
}

func extractModelHelpSection(help string) string {
	lines := strings.Split(strings.ReplaceAll(help, "\r\n", "\n"), "\n")
	var collected []string
	inSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inSection {
			if strings.HasPrefix(trimmed, "--model ") || strings.HasPrefix(trimmed, "--model\t") {
				inSection = true
				collected = append(collected, trimmed)
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "-") {
			break
		}
		collected = append(collected, trimmed)
	}
	return strings.Join(collected, " ")
}

func isModelAlias(s string) bool {
	if s == "" || adapter.CheckModel(s) != nil {
		return false
	}
	for _, r := range s {
		if !unicode.IsLower(r) && !unicode.IsDigit(r) && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

func formatClaudeAlias(alias string) string {
	if strings.HasPrefix(alias, "claude-") {
		return alias
	}
	runes := []rune(alias)
	if len(runes) == 0 {
		return alias
	}
	runes[0] = unicode.ToUpper(runes[0])
	return "Claude " + string(runes)
}
