package prompt_test

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
)

// fakeAgentManager simulates forge-agents sessions in memory without launching
// subprocesses, for deterministic state-machine and duplicate-notification tests.
type fakeAgentManager struct {
	mu          sync.Mutex
	nextID      int
	agents      map[string]agent.Agent
	events      map[string][]transcript.Event
	sentPrompts map[string][]string
	specs       map[string]agent.Spec
	stoppedIDs  []string
	notify      map[string]chan struct{}
}

func newFakeAgentManager() *fakeAgentManager {
	return &fakeAgentManager{
		agents:      map[string]agent.Agent{},
		events:      map[string][]transcript.Event{},
		sentPrompts: map[string][]string{},
		specs:       map[string]agent.Spec{},
		notify:      map[string]chan struct{}{},
	}
}

var _ prompt.AgentManager = (*fakeAgentManager)(nil)

func (f *fakeAgentManager) Create(_ context.Context, spec agent.Spec) (agent.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("agent-%d", f.nextID)
	root := id
	depth := 0
	if spec.Parent != "" {
		if parent, ok := f.agents[spec.Parent]; ok {
			root = parent.Root
			depth = parent.Depth + 1
		}
	}
	a := agent.Agent{
		ID:      id,
		Client:  spec.Client,
		Model:   spec.Model,
		Effort:  spec.Effort,
		Policy:  spec.Policy,
		Parent:  spec.Parent,
		Root:    root,
		Depth:   depth,
		State:   agent.StateCreated,
		Session: "fake-session-" + id,
	}
	f.agents[id] = a
	f.specs[id] = spec
	return a, nil
}

func (f *fakeAgentManager) Send(_ context.Context, id, text string) (agent.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.agents[id]
	if !ok {
		return agent.Agent{}, agent.ErrNotFound
	}
	a.Turns++
	a.State = agent.StateRunning
	f.agents[id] = a
	f.sentPrompts[id] = append(f.sentPrompts[id], text)
	f.signalLocked(id)
	return a, nil
}

func (f *fakeAgentManager) Get(_ context.Context, id string) (agent.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.agents[id]
	if !ok {
		return agent.Agent{}, agent.ErrNotFound
	}
	return a, nil
}

func (f *fakeAgentManager) List(_ context.Context, filter agent.Filter) ([]agent.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agent.Agent
	for _, a := range f.agents {
		if filter.Match(a) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeAgentManager) Transcript(_ context.Context, id string, after int64, limit int) ([]transcript.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.agents[id]; !ok {
		return nil, agent.ErrNotFound
	}
	list := f.events[id]
	if after >= int64(len(list)) {
		return nil, nil
	}
	page := list[after:]
	if limit > 0 && len(page) > limit {
		page = page[:limit]
	}
	return slices.Clone(page), nil
}

func (f *fakeAgentManager) Watch(ctx context.Context, id string, after int64, send func(transcript.Event) error) error {
	for {
		f.mu.Lock()
		a, ok := f.agents[id]
		if !ok {
			f.mu.Unlock()
			return nil
		}
		list := f.events[id]
		var pending []transcript.Event
		if after < int64(len(list)) {
			pending = slices.Clone(list[after:])
		}
		ch := f.changedLocked(id)
		f.mu.Unlock()

		for _, ev := range pending {
			if err := send(ev); err != nil {
				return err
			}
			after = ev.Seq
		}
		if a.State.Terminal() {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (f *fakeAgentManager) Stop(_ context.Context, id string) (agent.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.agents[id]
	if !ok {
		return agent.Agent{}, agent.ErrNotFound
	}
	f.stoppedIDs = append(f.stoppedIDs, id)
	for otherID, other := range f.agents {
		if other.Root == a.Root && !other.State.Terminal() {
			other.State = agent.StateStopped
			other.ResultStatus = transcript.StatusStopped
			f.agents[otherID] = other
			f.signalLocked(otherID)
		}
	}
	return f.agents[id], nil
}

func (f *fakeAgentManager) setAgent(a agent.Agent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agents[a.ID] = a
	f.signalLocked(a.ID)
	if a.Parent != "" {
		f.signalLocked(a.Parent)
	}
}

func (f *fakeAgentManager) appendEvent(id string, ev transcript.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ev.Seq = int64(len(f.events[id])) + 1
	f.events[id] = append(f.events[id], ev)
	f.signalLocked(id)
}

func (f *fakeAgentManager) deleteAgent(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.agents, id)
	f.signalLocked(id)
}

func (f *fakeAgentManager) signalLocked(id string) {
	if ch, ok := f.notify[id]; ok {
		close(ch)
		delete(f.notify, id)
	}
}

func (f *fakeAgentManager) changedLocked(id string) <-chan struct{} {
	ch, ok := f.notify[id]
	if !ok {
		ch = make(chan struct{})
		f.notify[id] = ch
	}
	return ch
}
