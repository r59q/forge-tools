package environments

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
)

const failSaveTimeout = 5 * time.Second

// Config configures a Broker instance.
type Config struct {
	// Store persists resource metadata snapshots. Required.
	Store Store
	// Providers maps vendor names to provider implementations.
	Providers map[string]Provider
	// Now returns the current time in UTC. Defaults to time.Now().UTC().
	Now func() time.Time
}

type resourceActivity struct {
	exclusive    bool
	shared       int
	closingDemos map[string]bool
}

type resolvedVendor struct {
	name     string
	provider Provider
	caps     Capabilities
}

// Broker owns rented resource identity, lifecycle transitions, concurrency
// coordination and expiration policy across registered vendor providers.
type Broker struct {
	store     Store
	providers map[string]Provider
	nowFn     func() time.Time

	mu           sync.Mutex
	closed       bool
	closedCh     chan struct{}
	deadlineSubs map[chan struct{}]struct{}
	inflight     map[string]*resourceActivity
	wg           sync.WaitGroup
}

// New validates cfg, recovers any interrupted transitions in Store as failed
// while preserving provider handles, and returns a ready Broker.
func New(ctx context.Context, cfg Config) (*Broker, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalid)
	}

	providers := make(map[string]Provider, len(cfg.Providers))
	for vendor, p := range cfg.Providers {
		if !validVendorName(vendor) || p == nil {
			return nil, fmt.Errorf("%w: invalid provider registration %q", ErrInvalid, vendor)
		}
		providers[vendor] = p
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	b := &Broker{
		store:        cfg.Store,
		providers:    providers,
		nowFn:        nowFn,
		closedCh:     make(chan struct{}),
		deadlineSubs: map[chan struct{}]struct{}{},
		inflight:     map[string]*resourceActivity{},
	}
	if err := b.recover(ctx); err != nil {
		return nil, err
	}

	return b, nil
}

// Close prevents new operations and waits for in-flight operations to finish.
// Calls after Close return ErrConflict.
func (b *Broker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}

	b.closed = true
	close(b.closedCh)
	b.mu.Unlock()
	b.wg.Wait()

	return nil
}

// Get returns the persisted metadata for one rented resource, including failed records.
func (b *Broker) Get(ctx context.Context, id string) (Resource, error) {
	if !validID(id) {
		return Resource{}, ErrInvalid
	}
	if err := b.beginRead(); err != nil {
		return Resource{}, err
	}
	defer b.wg.Done()

	r, err := b.loadRecord(ctx, id)
	if err != nil {
		return Resource{}, err
	}

	return cloneResource(r.Resource), nil
}

// List returns all tracked rented resources in creation order, including failed records.
func (b *Broker) List(ctx context.Context) ([]Resource, error) {
	if err := b.beginRead(); err != nil {
		return nil, err
	}
	defer b.wg.Done()

	snap, err := b.store.Read(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Resource, 0, len(snap.Resources))
	for _, r := range snap.Resources {
		out = append(out, cloneResource(r.Resource))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}

		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})

	return out, nil
}

// ListDemos returns active temporary demo endpoints tracked for one resource.
func (b *Broker) ListDemos(ctx context.Context, resourceID string) ([]DemoEndpoint, error) {
	if !validID(resourceID) {
		return nil, ErrInvalid
	}
	if err := b.beginRead(); err != nil {
		return nil, err
	}
	defer b.wg.Done()

	r, err := b.loadRecord(ctx, resourceID)
	if err != nil {
		return nil, err
	}

	return activeDemos(r), nil
}

func (b *Broker) now() time.Time {
	return b.nowFn().UTC()
}

func (b *Broker) beginRead() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrConflict
	}

	b.wg.Add(1)
	return nil
}

func (b *Broker) acquireExclusive(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrConflict
	}
	if _, busy := b.inflight[id]; busy {
		return ErrConflict
	}

	b.inflight[id] = &resourceActivity{exclusive: true}
	b.wg.Add(1)
	return nil
}

func (b *Broker) releaseExclusive(id string) {
	b.mu.Lock()
	delete(b.inflight, id)
	b.mu.Unlock()
	b.wg.Done()
}

func (b *Broker) acquireShared(id, demoID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrConflict
	}

	act := b.inflight[id]
	if act != nil && act.exclusive {
		return ErrConflict
	}
	if act == nil {
		act = &resourceActivity{}
		b.inflight[id] = act
	}
	if demoID != "" {
		if act.closingDemos == nil {
			act.closingDemos = map[string]bool{}
		}
		if act.closingDemos[demoID] {
			return ErrConflict
		}
		act.closingDemos[demoID] = true
	}

	act.shared++
	b.wg.Add(1)
	return nil
}

func (b *Broker) releaseShared(id, demoID string) {
	b.mu.Lock()
	if act := b.inflight[id]; act != nil {
		if demoID != "" {
			delete(act.closingDemos, demoID)
		}
		act.shared--
		if act.shared <= 0 && !act.exclusive {
			delete(b.inflight, id)
		}
	}
	b.mu.Unlock()
	b.wg.Done()
}

func (b *Broker) resolveVendor(vendor string) (resolvedVendor, error) {
	if !validVendorName(vendor) {
		return resolvedVendor{}, ErrInvalid
	}

	p, ok := b.providers[vendor]
	if !ok {
		return resolvedVendor{}, fmt.Errorf("%w: %s", ErrUnknownVendor, vendor)
	}

	return resolvedVendor{
		name:     vendor,
		provider: p,
		caps:     p.Capabilities(),
	}, nil
}

func (b *Broker) recover(ctx context.Context) error {
	return b.store.Update(ctx, func(s *Snapshot) error {
		if s.Resources == nil {
			s.Resources = map[string]Record{}
		}

		now := b.now()
		for id, r := range s.Resources {
			if id != r.Resource.ID || !validRecord(r) {
				return ErrConflict
			}
			if isTransient(r.Resource.State) {
				r.Resource.State = StateFailed
				r.Resource.UpdatedAt = now
				if r.Resource.LastError == "" {
					r.Resource.LastError = "interrupted operation recovered on startup"
				}
				s.Resources[id] = r
			}
		}

		return nil
	})
}

func (b *Broker) loadRecord(ctx context.Context, id string) (Record, error) {
	snap, err := b.store.Read(ctx)
	if err != nil {
		return Record{}, err
	}

	r, ok := snap.Resources[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	if !validRecord(r) {
		return Record{}, ErrConflict
	}

	return r, nil
}

func (b *Broker) saveRecord(ctx context.Context, r Record) error {
	return b.store.Update(ctx, func(s *Snapshot) error {
		s.Resources[r.Resource.ID] = cloneRecord(r)
		return nil
	})
}

// markFailed persists a failed state while retaining any provider and demo handles,
// even when ctx has already been canceled.
func (b *Broker) markFailed(ctx context.Context, r Record, cause error) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failSaveTimeout)
	defer cancel()

	r.Resource.State = StateFailed
	r.Resource.UpdatedAt = b.now()
	if cause != nil {
		r.Resource.LastError = cause.Error()
	}

	_ = b.saveRecord(saveCtx, r)
}

func activeDemos(r Record) []DemoEndpoint {
	if len(r.Demos) == 0 {
		return nil
	}

	out := make([]DemoEndpoint, 0, len(r.Demos))
	for _, d := range r.Demos {
		if d.Failed {
			continue
		}
		out = append(out, cloneDemoEndpoint(d.Endpoint))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}

		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})

	return out
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}

	return hex.EncodeToString(b[:])
}

func validID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && id == strings.ToLower(id)
}

func validVendorName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "\x00\r\n")
}

func validSegment(segment Segment) bool {
	return segment == SegmentStable || segment == SegmentOnDemand
}

func validState(state State) bool {
	switch state {
	case StateCreating, StateRunning, StateStopping, StateStopped, StateRestarting, StateDeleting, StateFailed:
		return true
	default:
		return false
	}
}

func isTransient(state State) bool {
	return state == StateCreating || state == StateStopping || state == StateRestarting || state == StateDeleting
}

func validRecord(r Record) bool {
	res := r.Resource
	if !validID(res.ID) || !validVendorName(res.Vendor) || !validSegment(res.Segment) || !validState(res.State) {
		return false
	}
	if res.Segment == SegmentStable && res.ExpiresAt != nil {
		return false
	}
	if res.ExpiresAt != nil && res.ExpiresAt.IsZero() {
		return false
	}

	for id, d := range r.Demos {
		if id != d.Endpoint.ID || !validID(id) || d.Endpoint.ResourceID != res.ID {
			return false
		}
	}

	return true
}

func validateSpec(spec Spec) error {
	for _, s := range []string{spec.Name, spec.Image, spec.Profile, spec.Region} {
		if strings.ContainsAny(s, "\x00\r\n") {
			return ErrInvalid
		}
	}

	for k, v := range spec.Labels {
		if k == "" || strings.ContainsAny(k, "\x00\r\n") || strings.ContainsAny(v, "\x00") {
			return ErrInvalid
		}
	}

	return nil
}

func cloneDetails(m map[string]string) map[string]string {
	return maps.Clone(m)
}
