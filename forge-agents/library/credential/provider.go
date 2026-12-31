// Package credential binds a client invocation to one authorized source of credentials.
package credential

import (
	"context"
	"errors"
	"fmt"
)

// Source determines where a turn obtains its credentials.
type Source string

// Credential sources. Environment and Saved both use API-key billing.
const (
	Environment Source = "environment"
	Saved       Source = "saved"
	Account     Source = "account"
)

// State describes whether a selected source can launch a client.
type State string

// Setup states returned to callers.
const (
	Missing   State = "needs_setup"
	Ready     State = "ready"
	Attention State = "needs_attention"
)

// Errors returned across the setup boundary never contain provider diagnostics.
var (
	ErrDenied      = errors.New("credential selection is not authorized")
	ErrUnavailable = errors.New("selected credential is unavailable")
	ErrMissingKey  = fmt.Errorf("%w: API key required", ErrUnavailable)
	ErrUnsupported = errors.New("unsupported credential operation")
	ErrStorage     = errors.New("private credential storage failed")
)

// Caller is verified by the transport. Subscriber is a stable non-secret subject.
// An operator without a subscriber identity has no authority over account profiles.
type Caller struct {
	Operator   bool
	Subscriber string
}

type callerKey struct{}

// WithCaller attaches authority verified by the API to a request.
func WithCaller(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

// IsOperator reports whether ctx carries verified operator authority.
func IsOperator(ctx context.Context) bool {
	return caller(ctx).Operator
}

func caller(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey{}).(Caller)
	return c
}

// Binding is the durable, non-secret selection on an agent. The zero binding
// on older records always denotes the deployment key.
type Binding struct {
	Source     Source `json:"source,omitzero"`
	Subscriber string `json:"subscriber,omitzero"`
}

// Authorize checks the caller before resuming or delegating a turn.
func (b Binding) Authorize(ctx context.Context) error {
	switch b.Source {
	case "", Environment, Saved:
		if b.Subscriber == "" {
			return nil
		}
	case Account:
		if b.Subscriber != "" && caller(ctx).Subscriber == b.Subscriber {
			return nil
		}
	}
	return ErrDenied
}

// Material supplies exactly one credential and the private CLI home. Providers
// must use an explicit process environment for setup as well as launches.
type Material struct {
	Source Source
	Key    string `json:"-"`
	Home   string `json:"-"`
}

// Launch carries private, per-invocation settings. Args precede adapter args
// and must be free of credentials. Secrets includes sensitive native values
// that may appear in output. Never log or persist Launch or Material.
type Launch struct {
	Env     []string `json:"-"`
	Args    []string `json:"-"`
	Secrets []string `json:"-"`
}

// Action drives a native sign-in in the authenticated subscriber's home.
type Action string

// Native sign-in actions.
const (
	Start   Action = "start"
	Poll    Action = "poll"
	Cancel  Action = "cancel"
	SignOut Action = "sign_out"
)

// Phase is a provider-native sign-in outcome.
type Phase string

// Sign-in phases exposed to the initiating subscriber.
const (
	Pending   Phase = "pending"
	Completed Phase = "completed"
	Cancelled Phase = "cancelled"
	Expired   Phase = "expired"
	Denied    Phase = "denied"
)

// Progress contains only provider-approved user instructions, such as a
// verification URL and user code. It is never included in status listings.
type Progress struct {
	Phase        Phase
	Instruction  string
	AcceptsInput bool
}

// Provider implements one CLI's authentication. Check verifies a key or
// inspects a login. SignIn operates exclusively in the supplied private home.
// Launch must force the supplied source and reject unusable credentials,
// including a lost login. It must never fall back to another billing method.
type Provider interface {
	Check(context.Context, Material) (State, error)
	SignIn(ctx context.Context, home string, action Action) (Progress, error)
	Launch(context.Context, Material) (Launch, error)
}

// InputProvider extends Provider for native sign-in flows that accept a
// user-supplied completion value, such as an OAuth authorization code or
// callback URL.
type InputProvider interface {
	CompleteSignIn(ctx context.Context, home, input string) (Progress, error)
}

// Model describes one model a configured client can run.
type Model struct {
	ID            string
	DisplayName   string
	Description   string
	Efforts       []string
	DefaultEffort string
}

// ModelProvider extends Provider to discover models dynamically from the
// installed CLI or authenticated provider for the selected credential source.
type ModelProvider interface {
	Models(context.Context, Material) ([]Model, error)
}

// Client registers one enabled CLI. A nil Provider supports deployment keys
// only, for compatibility while native integrations are installed.
type Client struct {
	KeyEnv   string
	Provider Provider
	Account  bool
	// AdapterEnv names non-credential settings the adapter may add to a turn.
	AdapterEnv []string
}

// Status reports public metadata about one configured client.
type Status struct {
	Client        string
	Source        Source
	State         State
	DeploymentKey bool
	CanSaveKey    bool
	CanSignIn     bool
	Models        []Model
}
