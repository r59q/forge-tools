package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const maxModelsOutput = 4 << 20

type debugModelsPayload struct {
	Models []debugModel `json:"models"`
}

type debugModel struct {
	Slug                     string              `json:"slug"`
	DisplayName              string              `json:"display_name"`
	Description              string              `json:"description"`
	Visibility               string              `json:"visibility"`
	SupportedInAPI           bool                `json:"supported_in_api"`
	Priority                 int                 `json:"priority"`
	DefaultReasoningLevel    string              `json:"default_reasoning_level"`
	SupportedReasoningLevels []debugEffortOption `json:"supported_reasoning_levels"`
}

type debugEffortOption struct {
	Effort string `json:"effort"`
}

// Models discovers available models from the installed Codex CLI.
// Account mode prefers the live ChatGPT catalog and falls back to the CLI's
// bundled catalog; API-key mode reads the CLI's bundled API-supported models.
func (p *Provider) Models(ctx context.Context, m credential.Material) ([]credential.Model, error) {
	if p == nil || p.path == "" {
		return nil, nil
	}
	switch m.Source {
	case credential.Account:
		args := []string{
			configFlag, `model_provider="openai"`,
			configFlag, "chatgpt_base_url=" + quote(chatURL),
			configFlag, `openai_base_url=""`,
		}
		args = append(args, accountArgs()...)
		args = append(args, "debug", "models")
		if models, ok := p.runDebugModels(ctx, m.Home, false, args...); ok {
			return models, nil
		}
		if models, ok := p.runDebugModels(ctx, m.Home, false, "debug", "models", "--bundled"); ok {
			return models, nil
		}
		return nil, nil
	case credential.Environment, credential.Saved:
		args := []string{
			configFlag, `forced_login_method="api"`,
			configFlag, `cli_auth_credentials_store="ephemeral"`,
			"debug", "models", "--bundled",
		}
		models, _ := p.runDebugModels(ctx, m.Home, true, args...)
		return models, nil
	default:
		return nil, credential.ErrUnsupported
	}
}

func (p *Provider) runDebugModels(ctx context.Context, home string, apiOnly bool, args ...string) ([]credential.Model, bool) {
	var out []byte
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, p.command(home, args), func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, maxModelsOutput+1))
	})
	if err != nil || exit.Code != 0 || len(out) == 0 || len(out) > maxModelsOutput {
		return nil, false
	}
	models, err := parseDebugModels(out, apiOnly)
	if err != nil || len(models) == 0 {
		return nil, false
	}
	return models, true
}

func parseDebugModels(raw []byte, apiOnly bool) ([]credential.Model, error) {
	var payload debugModelsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	visible := make([]debugModel, 0, len(payload.Models))
	for _, m := range payload.Models {
		if m.Visibility != "list" || (apiOnly && !m.SupportedInAPI) {
			continue
		}
		if m.Slug == "" || adapter.CheckModel(m.Slug) != nil {
			continue
		}
		visible = append(visible, m)
	}
	slices.SortStableFunc(visible, func(a, b debugModel) int {
		return cmp.Compare(a.Priority, b.Priority)
	})
	out := make([]credential.Model, 0, len(visible))
	policy := adapter.Policy{Mode: adapter.ModeReadOnly}
	for _, m := range visible {
		efforts := supportedCodexEfforts(m.SupportedReasoningLevels, policy)
		defaultEffort := strings.TrimSpace(m.DefaultReasoningLevel)
		if !slices.Contains(efforts, defaultEffort) {
			defaultEffort = ""
		}
		display := strings.TrimSpace(m.DisplayName)
		if display == "" {
			display = m.Slug
		}
		out = append(out, credential.Model{
			ID:            m.Slug,
			DisplayName:   display,
			Description:   strings.TrimSpace(m.Description),
			Efforts:       efforts,
			DefaultEffort: defaultEffort,
		})
	}
	return out, nil
}

func supportedCodexEfforts(levels []debugEffortOption, policy adapter.Policy) []string {
	var out []string
	for _, level := range levels {
		effort := strings.TrimSpace(level.Effort)
		if effort == "" || slices.Contains(out, effort) {
			continue
		}
		if (Adapter{}).Check("", effort, policy) == nil {
			out = append(out, effort)
		}
	}
	return out
}
