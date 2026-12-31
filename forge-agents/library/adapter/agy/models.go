package agy

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const maxModelsOutput = 256 << 10

// Models discovers available models from the installed Antigravity CLI for the
// selected credential source.
func (p *Provider) Models(ctx context.Context, m credential.Material) ([]credential.Model, error) {
	bin := p.binary()
	if bin == "" {
		return nil, nil
	}
	var cmd executor.Command
	switch m.Source {
	case credential.Account:
		cmd = p.command(m.Home, []string{"models"}, nil)
	case credential.Environment, credential.Saved:
		if strings.TrimSpace(m.Key) == "" {
			return nil, nil
		}
		if err := prepareKeyHome(m.Home); err != nil {
			return nil, err
		}
		env := slices.Clone(p.env)
		env = append(env, "HOME="+m.Home, "LANG=C", "LC_ALL=C")
		env = append(env, keyLaunchEnv()...)
		env = append(env, KeyEnv+"="+m.Key)
		cmd = executor.Command{Path: bin, Dir: m.Home, Env: env, Args: []string{"models"}}
	default:
		return nil, credential.ErrUnsupported
	}
	var out []byte
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, cmd, func(r io.Reader) {
		out, _ = io.ReadAll(io.LimitReader(r, maxModelsOutput+1))
	})
	if err != nil || exit.Code != 0 || len(out) > maxModelsOutput {
		return nil, nil
	}
	return parseModelsOutput(out), nil
}

func parseModelsOutput(raw []byte) []credential.Model {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var out []credential.Model
	for _, line := range lines {
		left, right, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		id := strings.TrimSpace(left)
		if id == "" || adapter.CheckModel(id) != nil {
			continue
		}
		display := strings.TrimSpace(right)
		if display == "" {
			display = id
		}
		out = append(out, credential.Model{
			ID:          id,
			DisplayName: display,
		})
	}
	return out
}
