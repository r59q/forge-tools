package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
	"github.com/r59q/forge-tools/forge-reactor/service/reactorpb"
)

const (
	defaultMaxSeenEvents = 4096
	defaultPollInterval  = 5 * time.Second
	defaultEventPageSize = 50
	maxEventPayloadBytes = 64 << 10
)

// SourcesForEvent maps a forge-reactor event type to the minimal source adapter
// names that should refresh when that event occurs.
func SourcesForEvent(eventType string) []string {
	t := strings.ToLower(strings.TrimSpace(eventType))
	if t == "" {
		return nil
	}
	switch {
	case strings.Contains(t, "issue"):
		return []string{sourceIssues}
	case strings.Contains(t, "pull_request"), strings.Contains(t, "merge_request"), strings.Contains(t, "change"):
		return []string{sourceChanges}
	case strings.Contains(t, "pipeline"), strings.Contains(t, "workflow"), strings.Contains(t, "action"):
		return []string{sourcePipelines}
	case strings.Contains(t, "checkout"), strings.Contains(t, "worktree"):
		return []string{sourceCheckouts, sourceSymbols, sourceConcepts, sourceEvidence}
	case strings.Contains(t, "branch"),
		strings.Contains(t, "tag"),
		strings.Contains(t, "push"),
		strings.Contains(t, "repository"):
		return []string{sourceRepositories, sourceCheckouts, sourceSymbols, sourceConcepts, sourceEvidence}
	default:
		return nil
	}
}

// ReactorConfig configures event-driven incremental sync via ReactorHandler.
type ReactorConfig struct {
	Coordinator   *syncer.Coordinator
	Engine        *linker.Engine
	CatalogScopes map[string]CatalogScope
	MaxSeenEvents int
}

// ReactorHandler translates forge-reactor events into targeted catalog sync runs
// while enforcing event deduplication and multi-catalog scope isolation.
type ReactorHandler struct {
	cfg ReactorConfig

	mu        sync.Mutex
	seen      map[string]struct{}
	seenOrder []string
}

// NewReactorHandler constructs a ReactorHandler.
func NewReactorHandler(cfg ReactorConfig) *ReactorHandler {
	cfg.MaxSeenEvents = clampPositive(cfg.MaxSeenEvents, defaultMaxSeenEvents)
	return &ReactorHandler{
		cfg:  cfg,
		seen: make(map[string]struct{}),
	}
}

// HandleJSON decodes one forge-reactor JSON event envelope and processes it.
func (h *ReactorHandler) HandleJSON(ctx context.Context, payload []byte) (int, error) {
	if len(payload) == 0 || len(payload) > maxEventPayloadBytes {
		return 0, errors.New("invalid reactor event payload size")
	}
	var ev reactor.Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		return 0, fmt.Errorf("decode reactor event: %w", err)
	}
	return h.HandleEvent(ctx, ev)
}

// HandleEvent refreshes every existing catalog whose scope matches ev using only
// the registered source adapters relevant to ev.Type. Returns the number of catalogs synced.
func (h *ReactorHandler) HandleEvent(ctx context.Context, ev reactor.Event) (int, error) {
	if h == nil || h.cfg.Coordinator == nil || h.cfg.Engine == nil {
		return 0, nil
	}
	if ev.ID != "" && h.alreadySeen(ev.ID) {
		return 0, nil
	}

	sources := h.filterRegistered(SourcesForEvent(ev.Type))
	if len(sources) == 0 {
		h.markSeen(ev.ID)
		return 0, nil
	}

	catalogs, err := h.cfg.Engine.ListCatalogs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list catalogs for reactor event: %w", err)
	}

	synced := 0
	var firstErr error
	for _, cat := range catalogs {
		if ctx.Err() != nil {
			return synced, ctx.Err()
		}
		scope := scopeForCatalog(h.cfg.CatalogScopes, cat.Name)
		if !eventMatchesScope(ev, scope) {
			continue
		}
		_, syncErr := h.cfg.Coordinator.SyncCatalog(ctx, cat.Name, sources)
		if errors.Is(syncErr, syncer.ErrBusy) {
			continue
		}
		if syncErr != nil {
			if firstErr == nil {
				firstErr = syncErr
			}
			continue
		}
		synced++
	}

	if firstErr == nil {
		h.markSeen(ev.ID)
	}
	return synced, firstErr
}

func (h *ReactorHandler) filterRegistered(candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	registered := h.cfg.Coordinator.Sources()
	var out []string
	for _, name := range candidates {
		if slices.Contains(registered, name) {
			out = append(out, name)
		}
	}
	return out
}

func (h *ReactorHandler) alreadySeen(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.seen[id]
	return ok
}

func (h *ReactorHandler) markSeen(id string) {
	if id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.seen[id]; exists {
		return
	}
	if len(h.seenOrder) >= h.cfg.MaxSeenEvents {
		evict := h.seenOrder[0]
		h.seenOrder = h.seenOrder[1:]
		delete(h.seen, evict)
	}
	h.seen[id] = struct{}{}
	h.seenOrder = append(h.seenOrder, id)
}

func eventMatchesScope(ev reactor.Event, scope CatalogScope) bool {
	if ev.Connection != "" && len(scope.Connections) > 0 && !slices.Contains(scope.Connections, ev.Connection) {
		return false
	}
	if ev.Repository != "" && len(scope.Repositories) > 0 && !matchesAnyRepo(ev.Repository, scope.Repositories) {
		return false
	}
	return true
}

// ReactorPollerConfig configures optional polling of forge-reactor's ListEvents RPC.
type ReactorPollerConfig struct {
	Client       reactorpb.ReactorServiceClient
	Token        forgeauth.Credentials
	Handler      *ReactorHandler
	PollInterval time.Duration
	PageSize     int32
}

// ReactorPoller periodically lists recent events from forge-reactor and hands
// unseen events to ReactorHandler.
type ReactorPoller struct {
	cfg ReactorPollerConfig

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewReactorPoller constructs a ReactorPoller.
func NewReactorPoller(cfg ReactorPollerConfig) *ReactorPoller {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.PageSize <= 0 {
		cfg.PageSize = defaultEventPageSize
	}
	return &ReactorPoller{cfg: cfg}
}

// PollOnce reads one page of recent events from forge-reactor and handles unseen
// events oldest-first. Returns the total number of catalog syncs triggered.
func (p *ReactorPoller) PollOnce(ctx context.Context) (int, error) {
	if p == nil || p.cfg.Client == nil || p.cfg.Handler == nil {
		return 0, nil
	}
	callCtx, err := AuthCtx(ctx, p.cfg.Token)
	if err != nil {
		return 0, err
	}
	resp, err := p.cfg.Client.ListEvents(callCtx, &reactorpb.ListEventsRequest{
		PageSize: p.cfg.PageSize,
	})
	if err != nil {
		return 0, fmt.Errorf("list reactor events: %w", err)
	}

	events := resp.GetEvents()
	totalSynced := 0
	var firstErr error
	for i := len(events) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return totalSynced, ctx.Err()
		}
		ev := pbEventToReactor(events[i])
		n, handleErr := p.cfg.Handler.HandleEvent(ctx, ev)
		totalSynced += n
		if handleErr != nil && firstErr == nil {
			firstErr = handleErr
		}
	}
	return totalSynced, firstErr
}

// Start begins polling forge-reactor in the background. Calling Start while
// running is a no-op.
func (p *ReactorPoller) Start(ctx context.Context) {
	if p == nil || p.cfg.Client == nil || p.cfg.Handler == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.wg.Add(1)
	go p.loop(runCtx)
}

// Stop cancels background polling and waits for the goroutine to exit.
func (p *ReactorPoller) Stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.wg.Wait()
}

func (p *ReactorPoller) loop(ctx context.Context) {
	defer p.wg.Done()
	ticker := time.NewTicker(p.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = p.PollOnce(ctx)
		}
	}
}

func pbEventToReactor(raw *reactorpb.Event) reactor.Event {
	if raw == nil {
		return reactor.Event{}
	}
	ev := reactor.Event{
		ID:         raw.GetId(),
		Type:       raw.GetType(),
		Origin:     reactor.Origin(raw.GetOrigin()),
		Source:     raw.GetSource(),
		Forge:      forgeauth.Kind(raw.GetForge()),
		Connection: raw.GetConnection(),
		Repository: raw.GetRepository(),
		Subject:    raw.GetSubject(),
	}
	if ts := raw.GetOccurredAt(); ts != nil {
		ev.OccurredAt = ts.AsTime()
	}
	if ts := raw.GetAcceptedAt(); ts != nil {
		ev.AcceptedAt = ts.AsTime()
	}
	return ev
}
