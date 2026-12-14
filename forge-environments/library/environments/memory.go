package environments

import (
	"context"
	"sync"
)

// MemoryStore holds resource metadata snapshots in memory. Its zero value is
// ready to use. Production callers should supply a durable Store for restart recovery.
type MemoryStore struct {
	mu       sync.Mutex
	snapshot Snapshot
}

// Read returns an isolated deep copy of the current snapshot.
func (s *MemoryStore) Read(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	return cloneSnapshot(s.snapshot), nil
}

// Update commits successful callbacks atomically without retaining callback maps.
func (s *MemoryStore) Update(ctx context.Context, fn func(*Snapshot) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	next := cloneSnapshot(s.snapshot)
	if next.Resources == nil {
		next.Resources = map[string]Record{}
	}
	if err := fn(&next); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.snapshot = cloneSnapshot(next)

	return nil
}
