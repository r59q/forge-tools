package credential

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// safeError retains actionable categories while dropping raw CLI output.
func safeError(err error) error {
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, ErrUnsupported, ErrDenied} {
		if errors.Is(err, known) {
			return known
		}
	}
	return ErrUnavailable
}

func (r *Runtime) material(client string, b Binding) (Material, error) {
	c, ok := r.clients[client]
	if !ok {
		return Material{}, ErrUnsupported
	}
	m := Material{Source: b.Source}
	switch b.Source {
	case "", Environment:
		m.Source, m.Key = Environment, r.getenv(c.KeyEnv)
	case Saved:
		config, err := readConfig(r.dir(client))
		if err != nil {
			return Material{}, err
		}
		m.Key = config.Key
	case Account:
		if !c.Account || c.Provider == nil {
			return Material{}, ErrUnsupported
		}
		m.Home = r.profile(client, b.Subscriber)
	default:
		return Material{}, ErrUnsupported
	}
	return m, nil
}

// Prepare resolves current credentials for one turn. Key-backed sessions get
// a durable per-agent CLI home. Account sessions get only their owner's home.
func (r *Runtime) Prepare(ctx context.Context, client, agent string, b Binding) (Launch, error) {
	if err := b.Authorize(ctx); err != nil {
		return Launch{}, err
	}
	m, err := r.material(client, b)
	if err != nil {
		return Launch{}, err
	}
	c := r.clients[client]
	if m.Source != Account {
		if m.Key == "" || m.Source == Saved && c.Provider == nil {
			return Launch{}, ErrUnavailable
		}
		m.Home = filepath.Join(r.dir(client), "session-"+component(agent))
	}
	if err := privateDir(m.Home); err != nil {
		return Launch{}, err
	}
	var launch Launch
	if c.Provider != nil {
		launch, err = c.Provider.Launch(ctx, m)
		if err != nil {
			return Launch{}, safeError(err)
		}
	}
	launch.Args = slices.Clone(launch.Args)
	launch.Env = append(slices.Clone(launch.Env), "HOME="+m.Home)
	launch.Secrets = append(slices.Clone(launch.Secrets), m.Home)
	if m.Source != Account {
		launch.Env = append(launch.Env, c.KeyEnv+"="+m.Key)
		launch.Secrets = append(launch.Secrets, m.Key)
	}
	return launch, nil
}

// Environment assembles a fresh process environment. Only these neutral base
// settings and the registered adapter settings can accompany the launch.
func (r *Runtime) Environment(client string, base, adapterEnv []string, launch Launch) []string {
	env := make([]string, 0, len(base)+len(adapterEnv)+len(launch.Env))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "PATH", "LANG", "LC_ALL", "TZ":
			env = append(env, kv)
		}
	}
	for _, kv := range adapterEnv {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(r.clients[client].AdapterEnv, name) {
			env = append(env, kv)
		}
	}
	return append(env, launch.Env...)
}
