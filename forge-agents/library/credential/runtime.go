package credential

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Runtime owns the configured clients and their private setup directories.
type Runtime struct {
	keyMu   sync.Mutex // serializes configuration changes after provider verification
	root    string
	clients map[string]Client
	getenv  func(string) string
	models  modelCache
}

// Open creates or reopens private storage. Its parent must already exist and
// be controlled by the service user. getenv reads only registered deployment keys.
func Open(root string, clients map[string]Client, getenv func(string) string) (*Runtime, error) {
	if root == "" {
		return nil, ErrStorage
	}
	root, err := filepath.Abs(root)
	if err != nil || privateDir(root) != nil {
		return nil, ErrStorage
	}
	r := &Runtime{root: root, clients: maps.Clone(clients), getenv: getenv}
	for name, c := range r.clients {
		if name == "" || c.KeyEnv == "" || strings.ContainsAny(c.KeyEnv, "=\x00") || getenv == nil {
			return nil, ErrUnsupported
		}
		c.AdapterEnv = slices.Clone(c.AdapterEnv)
		r.clients[name] = c
		if err := privateDir(r.dir(name)); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Runtime) dir(client string) string {
	return filepath.Join(r.root, component(client))
}

func (r *Runtime) profile(client, subscriber string) string {
	return filepath.Join(r.dir(client), "account-"+component(subscriber))
}

// Bind fixes a source at agent creation. An omitted source selects the shared
// key configuration. Only an explicit account choice binds a subscriber.
func (r *Runtime) Bind(ctx context.Context, client string, source Source) (Binding, error) {
	c, ok := r.clients[client]
	if !ok {
		return Binding{}, ErrUnsupported
	}
	b := Binding{Source: source}
	switch source {
	case "":
		config, err := readConfig(r.dir(client))
		if err != nil {
			return Binding{}, err
		}
		b.Source = config.Source
	case Account:
		if !c.Account || c.Provider == nil {
			return Binding{}, ErrUnsupported
		}
		b.Subscriber = caller(ctx).Subscriber
	case Saved:
		if c.Provider == nil {
			return Binding{}, ErrUnsupported
		}
	case Environment:
	default:
		return Binding{}, ErrUnsupported
	}
	return b, b.Authorize(ctx)
}

// SaveKey verifies a candidate in a fresh private home before atomically
// replacing the shared key. Failed verification leaves the previous key active.
func (r *Runtime) SaveKey(ctx context.Context, client, key string) error {
	if err := r.VerifyKey(ctx, client, key); err != nil {
		return err
	}
	r.keyMu.Lock()
	defer r.keyMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeConfig(r.dir(client), keyConfig{Source: Saved, Key: key}); err != nil {
		return err
	}
	r.models.invalidate(client, Saved)
	return nil
}

// VerifyKey checks a candidate without activating or retaining it.
func (r *Runtime) VerifyKey(ctx context.Context, client, key string) error {
	if !caller(ctx).Operator {
		return ErrDenied
	}
	c := r.clients[client]
	if c.Provider == nil {
		return ErrUnsupported
	}
	if strings.TrimSpace(key) == "" {
		return ErrMissingKey
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return ErrUnavailable
	}
	state := r.checkKey(ctx, client, Material{Source: Saved, Key: key})
	if err := ctx.Err(); err != nil {
		return err
	}
	if state != Ready {
		return ErrUnavailable
	}
	return nil
}

// RemoveKey removes only the saved key. A previously selected saved source
// stays selected until the caller explicitly chooses another source.
func (r *Runtime) RemoveKey(ctx context.Context, client string) error {
	return r.updateKey(ctx, client, func(config *keyConfig) error {
		config.Key = ""
		return nil
	})
}

// SelectKeySource explicitly changes the default for future key-backed agents.
// Existing agents remain bound to the source they were created with.
func (r *Runtime) SelectKeySource(ctx context.Context, client string, source Source) error {
	return r.updateKey(ctx, client, func(config *keyConfig) error {
		savedSupported := source == Saved && r.clients[client].Provider != nil
		if source != Environment && !savedSupported {
			return ErrUnsupported
		}
		config.Source = source
		return nil
	})
}

func (r *Runtime) updateKey(ctx context.Context, client string, change func(*keyConfig) error) error {
	if !caller(ctx).Operator {
		return ErrDenied
	}
	if _, ok := r.clients[client]; !ok {
		return ErrUnsupported
	}
	r.keyMu.Lock()
	defer r.keyMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	config, err := readConfig(r.dir(client))
	if err != nil {
		return err
	}
	if err := change(&config); err != nil {
		return err
	}
	if err := writeConfig(r.dir(client), config); err != nil {
		return err
	}
	r.models.invalidate(client, "")
	return nil
}

// SignIn starts, polls, cancels or signs out of the caller's native profile.
func (r *Runtime) SignIn(ctx context.Context, client string, action Action) (Progress, error) {
	if !caller(ctx).Operator {
		return Progress{}, ErrDenied
	}
	b, err := r.Bind(ctx, client, Account)
	if err != nil {
		return Progress{}, err
	}
	switch action {
	case Start, Poll, Cancel, SignOut:
	default:
		return Progress{}, ErrUnsupported
	}
	home := r.profile(client, b.Subscriber)
	if err := privateDir(home); err != nil {
		return Progress{}, err
	}
	progress, err := r.clients[client].Provider.SignIn(ctx, home, action)
	if err != nil {
		return Progress{}, safeError(err)
	}
	if action == SignOut || progress.Phase == Completed {
		r.models.invalidate(client, Account)
	}
	return progress, nil
}

const maxSignInInputBytes = 4096

// CompleteSignIn delivers a user-supplied completion value, such as an OAuth
// authorization code or callback URL, to a pending native sign-in flow.
func (r *Runtime) CompleteSignIn(ctx context.Context, client, input string) (Progress, error) {
	if !caller(ctx).Operator {
		return Progress{}, ErrDenied
	}
	b, err := r.Bind(ctx, client, Account)
	if err != nil {
		return Progress{}, err
	}
	ip, ok := r.clients[client].Provider.(InputProvider)
	if !ok {
		return Progress{}, ErrUnsupported
	}
	trimmed := strings.TrimSpace(input)
	if trimmed == "" || len(trimmed) > maxSignInInputBytes || strings.ContainsAny(trimmed, "\r\n\x00") {
		return Progress{}, ErrUnavailable
	}
	home := r.profile(client, b.Subscriber)
	if err := privateDir(home); err != nil {
		return Progress{}, err
	}
	progress, err := ip.CompleteSignIn(ctx, home, trimmed)
	if err != nil {
		return Progress{}, safeError(err)
	}
	if progress.Phase == Completed {
		r.models.invalidate(client, Account)
	}
	return progress, nil
}

// ListScope checks the effective shared key of every client, or the verified
// subscriber's account on each client that supports native sign-in.
func (r *Runtime) ListScope(ctx context.Context, source Source) ([]Status, error) {
	switch source {
	case "":
		return r.List(ctx, nil), nil
	case Account:
		if caller(ctx).Subscriber == "" {
			return nil, ErrDenied
		}
	default:
		return nil, ErrUnsupported
	}
	sources := make(map[string]Source, len(r.clients))
	for name := range r.clients {
		sources[name] = Account
	}
	return r.List(ctx, sources), nil
}

// List checks enabled clients concurrently and returns results in name order. Omit a source
// to inspect its effective shared key. Account checks require a subscriber.
func (r *Runtime) List(ctx context.Context, sources map[string]Source) []Status {
	// Bound CLI status checks as well as HTTPS probes inside the service request deadline.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	statuses := make([]Status, len(r.clients))
	var checks sync.WaitGroup
	for i, name := range slices.Sorted(maps.Keys(r.clients)) {
		checks.Go(func() {
			statuses[i] = r.status(ctx, name, sources[name])
		})
	}
	checks.Wait()
	return statuses
}

func (r *Runtime) status(ctx context.Context, name string, source Source) Status {
	c := r.clients[name]
	s := Status{Client: name, DeploymentKey: r.getenv(c.KeyEnv) != "", CanSaveKey: c.Provider != nil,
		CanSignIn: c.Account && c.Provider != nil, State: Attention}
	b, err := r.Bind(ctx, name, source)
	if err == nil {
		s.Source = b.Source
		s.State = r.state(ctx, name, b)
		if s.State == Ready {
			s.Models = r.listModels(ctx, name, b)
		}
	}
	return s
}

func (r *Runtime) state(ctx context.Context, client string, b Binding) State {
	m, err := r.material(client, b)
	if err != nil {
		return Attention
	}
	if m.Source != Account {
		if m.Key == "" {
			return Missing
		}
		return r.checkKey(ctx, client, m)
	}
	if err := privateDir(m.Home); err != nil {
		return Attention
	}
	return check(ctx, r.clients[client].Provider, m)
}

func (r *Runtime) checkKey(ctx context.Context, client string, m Material) State {
	p := r.clients[client].Provider
	if p == nil {
		if m.Source == Environment {
			return Ready
		}
		return Attention
	}
	home, err := os.MkdirTemp(r.dir(client), ".verify-*")
	if err != nil {
		return Attention
	}
	defer func() { _ = os.RemoveAll(home) }()
	m.Home = home
	return check(ctx, p, m)
}

func check(ctx context.Context, p Provider, m Material) State {
	s, err := p.Check(ctx, m)
	if err == nil && (s == Ready || s == Missing) {
		return s
	}
	return Attention
}
