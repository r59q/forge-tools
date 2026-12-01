package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/mcp"
	"github.com/r59q/forge-tools/forge-agents/library/redact"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

// answer is the reply to an input request.
type answer struct {
	text  string
	allow bool
}

// errUnanswered is returned to the client when its turn ends first.
var errUnanswered = errors.New("the turn ended before the question was answered")

// binding connects a turn's tool calls to input requests.
func (m *Manager) binding(ctx context.Context, a Agent, l *live, mask redact.Redactor) mcp.Binding {
	b := mcp.Binding{
		Children: m.childTools(ctx, a, l, mask),
		Ask: func(call context.Context, question string) (string, error) {
			reply, err := m.request(ctx, call, a, l, transcript.Event{
				Kind: transcript.KindInputRequest, RequestKind: transcript.RequestQuestion, Text: mask.String(question),
			}, mask)
			return reply.text, err
		},
	}
	// Only clients that can pause for permission accept Policy.Ask.
	if a.Policy.Ask {
		b.Approve = func(call context.Context, tool string, input json.RawMessage) (mcp.Decision, error) {
			reply, err := m.request(ctx, call, a, l, transcript.Event{
				Kind: transcript.KindInputRequest, RequestKind: transcript.RequestPermission,
				ToolName: mask.String(tool), Input: mask.String(adapter.JSON(input)),
			}, mask)
			return mcp.Decision{Allow: reply.allow, Message: reply.text}, err
		}
	}
	return b
}

// request records an input request, puts the agent in waiting_input and
// waits for the answer, the end of the turn, or the client giving up.
func (m *Manager) request(turn, call context.Context, a Agent, l *live, e transcript.Event, mask redact.Redactor) (answer, error) {
	store := context.WithoutCancel(turn)
	e.RequestID = newID(8)
	ch := make(chan answer, 1)
	if err := m.registerInput(store, a, l, pendingInput{event: e, reply: ch, mask: mask}); err != nil {
		return answer{}, err
	}
	defer m.settle(store, a.ID, l, e.RequestID)
	select {
	case reply := <-ch:
		return reply, nil
	case <-turn.Done():
		return answer{}, errUnanswered
	case <-call.Done():
		_ = m.append(store, a, transcript.Event{Kind: transcript.KindError, RequestID: e.RequestID,
			Text: "the client stopped waiting for input request " + e.RequestID}, false)
		return answer{}, call.Err()
	}
}

type pendingInput struct {
	mask  redact.Redactor
	event transcript.Event
	reply chan answer
}

func (m *Manager) registerInput(ctx context.Context, a Agent, l *live, p pendingInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkCaller(ctx, a.ID, l); err != nil {
		return err
	}
	e := p.event
	if err := m.append(ctx, a, e, false); err != nil {
		if errors.Is(err, ErrTranscriptFull) {
			l.cancel(errFull)
		}
		return err
	}
	l.pending[e.RequestID] = p
	_, err := m.update(ctx, a.ID, func(s *Agent) error {
		s.State = StateWaitingInput
		return nil
	})
	if err != nil {
		delete(l.pending, e.RequestID)
	}
	return err
}

// settle forgets a request and returns the agent to running when nothing
// else waits for input.
func (m *Manager) settle(ctx context.Context, id string, l *live, requestID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(l.pending, requestID)
	m.resume(ctx, id, l)
}

// resume moves a waiting agent back to running; the caller holds m.mu.
func (m *Manager) resume(ctx context.Context, id string, l *live) {
	if len(l.pending) > 0 || m.turns[id] != l {
		return
	}
	_, _ = m.update(ctx, id, func(s *Agent) error {
		if s.State == StateWaitingInput {
			s.State = StateRunning
		}
		return nil
	})
}

// Answer replies to a pending input request. For a permission request,
// allow grants it and text, if any, explains a denial.
func (m *Manager) Answer(ctx context.Context, id, requestID, text string, allow bool) (Agent, error) {
	if len(text) > m.cfg.Bounds.MaxEventBytes {
		return Agent{}, fmt.Errorf("%w: an answer has at most %d bytes", ErrInvalid, m.cfg.Bounds.MaxEventBytes)
	}
	m.mu.Lock()
	a, err := m.cfg.Store.Get(ctx, id)
	if err != nil {
		m.mu.Unlock()
		return Agent{}, err
	}
	if err := a.Credential.Authorize(ctx); err != nil {
		m.mu.Unlock()
		return Agent{}, err
	}
	l := m.turns[id]
	var pending pendingInput
	if l != nil {
		pending = l.pending[requestID]
	}
	if pending.reply == nil {
		m.mu.Unlock()
		return Agent{}, fmt.Errorf("%w: no pending input request %q", ErrNotFound, requestID)
	}
	delete(l.pending, requestID)
	err = m.append(ctx, a, transcript.Event{Kind: transcript.KindInputAnswer, RequestID: requestID,
		Text: pending.mask.String(text), Allow: allow}, false)
	if err != nil {
		l.pending[requestID] = pending
		m.mu.Unlock()
		return Agent{}, err
	}
	pending.reply <- answer{text: text, allow: allow}
	m.resume(ctx, id, l)
	m.mu.Unlock()
	return m.cfg.Store.Get(ctx, id)
}
