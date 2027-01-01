package linker

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

type memoryCatalog struct {
	name      string
	marker    string
	updatedAt time.Time
	targets   map[string]Target
}

// MemoryStore is a concurrency-safe in-memory CatalogStore.
type MemoryStore struct {
	mu       sync.RWMutex
	catalogs map[string]*memoryCatalog
}

var _ CatalogStore = (*MemoryStore)(nil)

// NewMemoryStore creates an empty in-memory CatalogStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{catalogs: make(map[string]*memoryCatalog)}
}

// CreateCatalog creates an empty catalog or returns ErrExists.
func (m *MemoryStore) CreateCatalog(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCatalogName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.catalogs[name]; exists {
		return ErrExists
	}
	m.catalogs[name] = &memoryCatalog{
		name:      name,
		updatedAt: time.Now().UTC(),
		targets:   make(map[string]Target),
	}
	return nil
}

// DeleteCatalog deletes an existing catalog or returns ErrNotFound.
func (m *MemoryStore) DeleteCatalog(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.catalogs[name]; !exists {
		return ErrNotFound
	}
	delete(m.catalogs, name)
	return nil
}

// ListCatalogs returns metadata for all catalogs ordered by name.
func (m *MemoryStore) ListCatalogs(ctx context.Context) ([]CatalogInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	infos := make([]CatalogInfo, 0, len(m.catalogs))
	for _, cat := range m.catalogs {
		infos = append(infos, CatalogInfo{
			Name:      cat.name,
			Targets:   len(cat.targets),
			Marker:    cat.marker,
			UpdatedAt: cat.updatedAt,
		})
	}
	slices.SortFunc(infos, func(a, b CatalogInfo) int { return cmp.Compare(a.Name, b.Name) })
	return infos, nil
}

// GetCatalog returns metadata for one catalog or ErrNotFound.
func (m *MemoryStore) GetCatalog(ctx context.Context, name string) (CatalogInfo, error) {
	if err := ctx.Err(); err != nil {
		return CatalogInfo{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cat, exists := m.catalogs[name]
	if !exists {
		return CatalogInfo{}, ErrNotFound
	}
	return CatalogInfo{
		Name:      cat.name,
		Targets:   len(cat.targets),
		Marker:    cat.marker,
		UpdatedAt: cat.updatedAt,
	}, nil
}

// SetCatalogMarker updates the sync marker on an existing catalog.
func (m *MemoryStore) SetCatalogMarker(ctx context.Context, name, marker string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cat, exists := m.catalogs[name]
	if !exists {
		return ErrNotFound
	}
	cat.marker = marker
	cat.updatedAt = time.Now().UTC()
	return nil
}

// UpsertTargets inserts or replaces targets in catalog within maxTargets capacity.
func (m *MemoryStore) UpsertTargets(ctx context.Context, catalog string, targets []Target, maxTargets int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	keyed, err := keyValidatedTargets(targets)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cat, exists := m.catalogs[catalog]
	if !exists {
		return ErrNotFound
	}

	additions := 0
	for uri := range keyed {
		if _, present := cat.targets[uri]; !present {
			additions++
		}
	}
	if maxTargets > 0 && len(cat.targets)+additions > maxTargets {
		return ErrCatalogFull
	}

	now := time.Now().UTC()
	for uri, target := range keyed {
		if target.UpdatedAt.IsZero() {
			target.UpdatedAt = now
		}
		cat.targets[uri] = target
	}
	cat.updatedAt = now
	return nil
}

// DeleteTargets removes matching targets from catalog.
func (m *MemoryStore) DeleteTargets(ctx context.Context, catalog string, ids []contextmap.NodeID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uris := make([]string, len(ids))
	for i, id := range ids {
		uri, err := id.URI()
		if err != nil {
			return fmt.Errorf("target ID %d: %w: %w", i, err, ErrInvalid)
		}
		uris[i] = uri
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cat, exists := m.catalogs[catalog]
	if !exists {
		return ErrNotFound
	}
	for _, uri := range uris {
		delete(cat.targets, uri)
	}
	cat.updatedAt = time.Now().UTC()
	return nil
}

// ReplaceSourceTargets atomically replaces all targets in catalog owned by source.
func (m *MemoryStore) ReplaceSourceTargets(ctx context.Context, catalog, source string, targets []Target, maxTargets int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	keyed, err := keyValidatedTargets(targets)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cat, exists := m.catalogs[catalog]
	if !exists {
		return ErrNotFound
	}

	retained := 0
	for uri, existing := range cat.targets {
		if existing.Source != source {
			if _, replaced := keyed[uri]; !replaced {
				retained++
			}
		}
	}
	if maxTargets > 0 && retained+len(keyed) > maxTargets {
		return ErrCatalogFull
	}

	for uri, existing := range cat.targets {
		if existing.Source == source {
			delete(cat.targets, uri)
		}
	}
	now := time.Now().UTC()
	for uri, target := range keyed {
		target.Source = source
		if target.UpdatedAt.IsZero() {
			target.UpdatedAt = now
		}
		cat.targets[uri] = target
	}
	cat.updatedAt = now
	return nil
}

// ListTargets returns filtered targets across catalogs ordered by canonical URI.
func (m *MemoryStore) ListTargets(ctx context.Context, catalogs []string, filter TargetFilter) ([]Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	seen := make(map[string]Target)
	for _, name := range catalogs {
		cat, exists := m.catalogs[name]
		if !exists {
			return nil, fmt.Errorf("catalog %q: %w", name, ErrNotFound)
		}
		for uri, target := range cat.targets {
			if !matchesTargetFilter(target, filter) {
				continue
			}
			if _, already := seen[uri]; !already {
				seen[uri] = cloneTarget(target)
			}
		}
	}
	out := make([]Target, 0, len(seen))
	for _, target := range seen {
		out = append(out, target)
	}
	return sortTargetsCanonical(out), nil
}

func keyValidatedTargets(targets []Target) (map[string]Target, error) {
	keyed := make(map[string]Target, len(targets))
	for i, target := range targets {
		if err := validateTarget(target); err != nil {
			return nil, fmt.Errorf("target %d: %w", i, err)
		}
		uri, err := target.ID.URI()
		if err != nil {
			return nil, fmt.Errorf("target %d: %w: %w", i, err, ErrInvalid)
		}
		keyed[uri] = cloneTarget(target)
	}
	return keyed, nil
}
