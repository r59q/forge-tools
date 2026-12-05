package machines

import (
	"context"
	"crypto/sha256"
)

// Verify authenticates the token for this exact ID without marking the machine connected.
func (r *Registry) Verify(ctx context.Context, id, token string) error {
	digest := sha256.Sum256([]byte(token))
	var ok bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM machines
		WHERE id = ? AND digest = ? AND expires IS NULL)`, id, digest[:]).Scan(&ok)
	if err != nil {
		return ErrStorage
	}
	if !ok {
		return ErrCredential
	}
	return nil
}

// Connection represents one authenticated transport session.
type Connection struct {
	registry *Registry
	id       string
	done     chan struct{}
}

// Connect authenticates an established transport and replaces any previous session for its ID.
func (r *Registry) Connect(ctx context.Context, id, token string) (*Connection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.Verify(ctx, id, token); err != nil {
		return nil, err
	}
	if old := r.active[id]; old != nil {
		r.disconnect(old)
	}
	conn := &Connection{registry: r, id: id, done: make(chan struct{})}
	r.active[id] = conn
	return conn, nil
}

// Done closes when the transport must stop using this session.
func (c *Connection) Done() <-chan struct{} { return c.done }

// Close records transport disconnect. It is safe to call after replacement or revocation.
func (c *Connection) Close() {
	r := c.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[c.id] == c {
		r.disconnect(c)
	}
}

func (r *Registry) disconnect(c *Connection) {
	delete(r.active, c.id)
	close(c.done)
}
