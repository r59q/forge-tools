package syncer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

// Config configures a Coordinator.
type Config struct {
	// Engine updates catalogs and lists existing catalogs during periodic refresh. Required.
	Engine *linker.Engine
	// Adapters registers initial source adapters. Empty is valid for standalone operation.
	Adapters []Adapter
	// MaxConcurrent bounds simultaneous catalog sync runs across adapters. Zero uses DefaultMaxConcurrent.
	MaxConcurrent int
	// SyncTimeout bounds one catalog sync run. Zero uses DefaultSyncTimeout.
	SyncTimeout time.Duration
	// RefreshInterval enables periodic background refreshes when positive.
	RefreshInterval time.Duration
	// Now overrides time.Now for deterministic timestamps in tests.
	Now func() time.Time
}

type catalogState struct {
	running     bool
	state       string
	startedAt   time.Time
	completedAt time.Time
	lastError   string
	sources     map[string]*SourceStatus
}

// Coordinator manages pluggable source adapters, manual and periodic catalog syncs,
// cursor tracking, and bounded concurrency.
type Coordinator struct {
	engine          *linker.Engine
	maxConcurrent   int
	syncTimeout     time.Duration
	refreshInterval time.Duration
	now             func() time.Time
	slots           chan struct{}

	mu       sync.Mutex
	adapters map[string]Adapter
	catalogs map[string]*catalogState

	bgMu     sync.Mutex
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

// New validates cfg and returns a Coordinator.
func New(cfg Config) (*Coordinator, error) {
	if cfg.Engine == nil || cfg.MaxConcurrent < 0 || cfg.SyncTimeout < 0 || cfg.RefreshInterval < 0 {
		return nil, ErrInvalid
	}
	maxConc := cfg.MaxConcurrent
	if maxConc == 0 {
		maxConc = DefaultMaxConcurrent
	}
	timeout := cfg.SyncTimeout
	if timeout == 0 {
		timeout = DefaultSyncTimeout
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	coord := &Coordinator{
		engine:          cfg.Engine,
		maxConcurrent:   maxConc,
		syncTimeout:     timeout,
		refreshInterval: cfg.RefreshInterval,
		now:             now,
		slots:           make(chan struct{}, maxConc),
		adapters:        make(map[string]Adapter, len(cfg.Adapters)),
		catalogs:        make(map[string]*catalogState),
	}
	for _, adapter := range cfg.Adapters {
		if err := coord.Register(adapter); err != nil {
			return nil, err
		}
	}
	return coord, nil
}

// Register adds a source adapter by its unique Name.
func (c *Coordinator) Register(adapter Adapter) error {
	if adapter == nil || adapter.Name() == "" {
		return fmt.Errorf("adapter with empty name: %w", ErrInvalid)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.adapters[adapter.Name()]; exists {
		return fmt.Errorf("duplicate adapter %q: %w", adapter.Name(), ErrInvalid)
	}
	c.adapters[adapter.Name()] = adapter
	return nil
}

// Sources returns the sorted names of all registered adapters.
func (c *Coordinator) Sources() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(c.adapters))
	for name := range c.adapters {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Start launches the optional periodic refresh loop when RefreshInterval is positive.
// Calling Start multiple times while running is a no-op.
func (c *Coordinator) Start(ctx context.Context) {
	if c.refreshInterval <= 0 {
		return
	}
	c.bgMu.Lock()
	defer c.bgMu.Unlock()
	if c.bgCancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	c.bgCancel = cancel
	c.bgWG.Add(1)
	go c.refreshLoop(runCtx)
}

// Stop cancels any background refresh loop and waits for it to exit cleanly.
func (c *Coordinator) Stop() {
	c.bgMu.Lock()
	cancel := c.bgCancel
	c.bgCancel = nil
	c.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.bgWG.Wait()
}

func (c *Coordinator) refreshLoop(ctx context.Context) {
	defer c.bgWG.Done()
	ticker := time.NewTicker(c.refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.refreshAll(ctx)
		}
	}
}

func (c *Coordinator) refreshAll(ctx context.Context) {
	if len(c.Sources()) == 0 {
		return
	}
	catalogs, err := c.engine.ListCatalogs(ctx)
	if err != nil {
		return
	}
	for _, cat := range catalogs {
		if ctx.Err() != nil {
			return
		}
		// Ignore busy catalogs so overlapping periodic ticks skip gracefully.
		_, _ = c.SyncCatalog(ctx, cat.Name, nil)
	}
}

// DeleteCatalogState removes cached sync status for a deleted catalog.
func (c *Coordinator) DeleteCatalogState(catalog string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.catalogs, catalog)
}

// Status returns the current sync status snapshot for an existing catalog.
func (c *Coordinator) Status(ctx context.Context, catalog string) (CatalogStatus, error) {
	if _, err := c.engine.GetCatalog(ctx, catalog); err != nil {
		return CatalogStatus{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked(catalog), nil
}

// SyncCatalog runs the selected (or all registered) adapters for catalog within
// bounded concurrency, persisting targets via Engine.ReplaceSourceTargets.
func (c *Coordinator) SyncCatalog(ctx context.Context, catalog string, sources []string) (CatalogStatus, error) {
	if _, err := c.engine.GetCatalog(ctx, catalog); err != nil {
		return CatalogStatus{}, err
	}
	selected, err := c.selectAdapters(sources)
	if err != nil {
		return CatalogStatus{}, err
	}

	if err := c.acquireSlot(ctx); err != nil {
		return CatalogStatus{}, err
	}
	defer c.releaseSlot()

	started := c.now().UTC()
	if err := c.beginCatalogSync(catalog, started); err != nil {
		return CatalogStatus{}, err
	}

	syncCtx, cancel := context.WithTimeout(ctx, c.syncTimeout)
	defer cancel()

	hadFailure := false
	for _, adapter := range selected {
		if !c.runAdapter(syncCtx, catalog, adapter) {
			hadFailure = true
		}
	}

	return c.finishCatalogSync(catalog, hadFailure), nil
}

func (c *Coordinator) selectAdapters(requested []string) ([]Adapter, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(requested) == 0 {
		names := make([]string, 0, len(c.adapters))
		for name := range c.adapters {
			names = append(names, name)
		}
		slices.Sort(names)
		out := make([]Adapter, len(names))
		for i, name := range names {
			out[i] = c.adapters[name]
		}
		return out, nil
	}

	seen := make(map[string]bool, len(requested))
	out := make([]Adapter, 0, len(requested))
	for _, name := range requested {
		if seen[name] {
			continue
		}
		adapter, exists := c.adapters[name]
		if !exists {
			return nil, fmt.Errorf("source %q: %w", name, ErrUnknownSource)
		}
		seen[name] = true
		out = append(out, adapter)
	}
	return out, nil
}

func (c *Coordinator) acquireSlot(ctx context.Context) error {
	select {
	case c.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Coordinator) releaseSlot() {
	<-c.slots
}

func (c *Coordinator) beginCatalogSync(catalog string, started time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.ensureCatalogLocked(catalog)
	if st.running {
		return ErrBusy
	}
	st.running = true
	st.state = StateRunning
	st.startedAt = started
	st.lastError = ""
	return nil
}

func (c *Coordinator) runAdapter(ctx context.Context, catalog string, adapter Adapter) bool {
	name := adapter.Name()
	prevCursor := c.markSourceRunning(catalog, name)

	result, err := adapter.Sync(ctx, catalog, prevCursor)
	if err == nil {
		err = c.engine.ReplaceSourceTargets(ctx, catalog, name, result.Targets)
	}
	completed := c.now().UTC()
	c.recordSourceOutcome(catalog, name, result, completed, err)
	return err == nil
}

func (c *Coordinator) markSourceRunning(catalog, source string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.ensureCatalogLocked(catalog)
	src := st.sources[source]
	if src == nil {
		src = &SourceStatus{Source: source}
		st.sources[source] = src
	}
	src.State = StateRunning
	src.LastError = ""
	return src.Cursor
}

func (c *Coordinator) recordSourceOutcome(
	catalog string,
	source string,
	result SyncResult,
	completed time.Time,
	err error,
) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.ensureCatalogLocked(catalog)
	src := st.sources[source]
	if src == nil {
		src = &SourceStatus{Source: source}
		st.sources[source] = src
	}
	if err != nil {
		src.State = StateFailed
		src.LastError = sanitizeSyncError(err)
		return
	}
	src.State = StateSucceeded
	src.Targets = len(result.Targets)
	src.Cursor = result.Cursor
	src.LastSyncedAt = completed
	src.LastError = ""
}

func (c *Coordinator) finishCatalogSync(catalog string, hadFailure bool) CatalogStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.ensureCatalogLocked(catalog)
	st.running = false
	st.completedAt = c.now().UTC()
	if hadFailure {
		st.state = StateFailed
		st.lastError = "one or more sources failed to sync"
	} else {
		st.state = StateSucceeded
		st.lastError = ""
	}
	return c.snapshotLocked(catalog)
}

func (c *Coordinator) ensureCatalogLocked(catalog string) *catalogState {
	st := c.catalogs[catalog]
	if st == nil {
		st = &catalogState{
			state:   StateIdle,
			sources: make(map[string]*SourceStatus),
		}
		c.catalogs[catalog] = st
	}
	return st
}

func (c *Coordinator) snapshotLocked(catalog string) CatalogStatus {
	st := c.catalogs[catalog]
	if st == nil {
		return CatalogStatus{
			Catalog: catalog,
			State:   StateIdle,
			Sources: c.idleSourceStatusesLocked(),
		}
	}

	seen := make(map[string]bool, len(st.sources)+len(c.adapters))
	sources := make([]SourceStatus, 0, len(st.sources)+len(c.adapters))
	for name, src := range st.sources {
		seen[name] = true
		sources = append(sources, *src)
	}
	for name := range c.adapters {
		if !seen[name] {
			sources = append(sources, SourceStatus{Source: name, State: StateIdle})
		}
	}
	slices.SortFunc(sources, func(a, b SourceStatus) int { return cmp.Compare(a.Source, b.Source) })

	return CatalogStatus{
		Catalog:     catalog,
		State:       st.state,
		StartedAt:   st.startedAt,
		CompletedAt: st.completedAt,
		LastError:   st.lastError,
		Sources:     sources,
	}
}

func (c *Coordinator) idleSourceStatusesLocked() []SourceStatus {
	sources := make([]SourceStatus, 0, len(c.adapters))
	for name := range c.adapters {
		sources = append(sources, SourceStatus{Source: name, State: StateIdle})
	}
	slices.SortFunc(sources, func(a, b SourceStatus) int { return cmp.Compare(a.Source, b.Source) })
	return sources
}

func sanitizeSyncError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "sync canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "sync timed out"
	case errors.Is(err, linker.ErrCatalogFull):
		return "catalog target limit exceeded"
	case errors.Is(err, linker.ErrInvalid):
		return "invalid target data from source"
	default:
		return "source sync failed"
	}
}
