package agent

import (
	"context"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/redact"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

func (m *Manager) bind(ctx context.Context, a, parent Agent, source credential.Source) (credential.Binding, error) {
	if parent.ID != "" {
		b := parent.Credential
		if err := b.Authorize(ctx); err != nil {
			return credential.Binding{}, err
		}
		if source != "" && source != b.Source || b.Source == credential.Account && a.Client != parent.Client {
			return credential.Binding{}, credential.ErrDenied
		}
		// Inherit even an old, empty binding. A newly configured shared key
		// must not change the billing source of a legacy tree.
		return b, nil
	}
	if m.cfg.Credentials != nil {
		return m.cfg.Credentials.Bind(ctx, a.Client, source)
	}
	if source != "" {
		return credential.Binding{}, credential.ErrUnsupported
	}
	return credential.Binding{}, nil
}

// continuation carries just the subscriber of an already authorized turn.
// Used only for its scoped MCP calls and its durable child continuation.
func (a Agent) continuation(ctx context.Context) context.Context {
	return credential.WithCaller(ctx, credential.Caller{Subscriber: a.Credential.Subscriber})
}

// admitMessage preserves synchronous transcript-limit errors. Managed turns
// record the prompt once their redaction values are available outside m.mu.
func (m *Manager) admitMessage(ctx context.Context, a Agent, text string) error {
	if m.cfg.Credentials == nil {
		return m.recordMessage(ctx, a, redact.FromEnv(m.cfg.Env).String(text))
	}
	events, err := m.cfg.Store.Events(ctx, a.ID, a.Limits.MaxEvents-closing-1, 1)
	if err == nil && len(events) > 0 {
		return ErrTranscriptFull
	}
	return err
}

func (m *Manager) recordMessage(ctx context.Context, a Agent, text string) error {
	return m.append(ctx, a, transcript.Event{Kind: transcript.KindMessage, Role: transcript.RoleUser, Text: text}, false)
}

func (m *Manager) prepareLaunch(ctx, store context.Context, a Agent, prompt string) (credential.Launch, error) {
	if m.cfg.Credentials == nil {
		return credential.Launch{Env: m.cfg.Env}, nil
	}
	if err := m.cfg.Credentials.CheckDirectory(a.Workspace.Path); err != nil {
		return credential.Launch{}, err
	}
	launch, err := m.cfg.Credentials.Prepare(ctx, a.Client, a.ID, a.Credential)
	if err != nil {
		return credential.Launch{}, err
	}
	mask := redact.FromEnv(launch.Env, launch.Secrets...)
	return launch, m.recordMessage(store, a, mask.String(prompt))
}

// Credentials returns the setup runtime used to resolve this manager's turns.
// It is nil for managers with caller-managed credentials.
func (m *Manager) Credentials() *credential.Runtime {
	return m.cfg.Credentials
}
