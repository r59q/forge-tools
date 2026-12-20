package flows

import (
	"context"
	"io"
	"slices"
	"sync"

	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

// EventSource yields incoming forge-reactor events for Runner.Consume.
// Implementations return io.EOF when the stream ends normally.
type EventSource interface {
	Next(ctx context.Context) (reactor.Event, error)
}

// EventSourceFunc adapts a function to EventSource.
type EventSourceFunc func(ctx context.Context) (reactor.Event, error)

// Next invokes f(ctx).
func (f EventSourceFunc) Next(ctx context.Context) (reactor.Event, error) {
	return f(ctx)
}

// SliceSource yields a fixed slice of reactor.Event values and then io.EOF.
// It is safe for concurrent use and useful for offline examples and tests.
type SliceSource struct {
	mu     sync.Mutex
	events []reactor.Event
	index  int
}

var _ EventSource = (*SliceSource)(nil)

// NewSliceSource constructs a SliceSource over a cloned copy of events.
func NewSliceSource(events ...reactor.Event) *SliceSource {
	return &SliceSource{events: slices.Clone(events)}
}

// Next returns the next buffered event, ctx.Err() if cancelled, or io.EOF once
// all events have been yielded.
func (s *SliceSource) Next(ctx context.Context) (reactor.Event, error) {
	if err := ctx.Err(); err != nil {
		return reactor.Event{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.index >= len(s.events) {
		return reactor.Event{}, io.EOF
	}

	ev := s.events[s.index]
	s.index++
	return ev, nil
}

// ChannelSource yields reactor.Event values read from a Go channel until the
// channel closes (returning io.EOF) or ctx is cancelled.
type ChannelSource struct {
	ch <-chan reactor.Event
}

var _ EventSource = (*ChannelSource)(nil)

// NewChannelSource constructs a ChannelSource reading from ch.
func NewChannelSource(ch <-chan reactor.Event) *ChannelSource {
	return &ChannelSource{ch: ch}
}

// Next waits for the next event from the channel, returning io.EOF when closed
// (or nil) or ctx.Err() when ctx is cancelled.
func (c *ChannelSource) Next(ctx context.Context) (reactor.Event, error) {
	if c.ch == nil {
		return reactor.Event{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		return reactor.Event{}, err
	}

	select {
	case <-ctx.Done():
		return reactor.Event{}, ctx.Err()
	case ev, ok := <-c.ch:
		if !ok {
			return reactor.Event{}, io.EOF
		}
		return ev, nil
	}
}
