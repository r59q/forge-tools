package adapters

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-actions/service/actionspb"
	"github.com/r59q/forge-tools/forge-changes/service/changespb"
	"github.com/r59q/forge-tools/forge-code/service/codepb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

const (
	forgeKindGitLab        = "gitlab"
	defaultOnDemandConc    = 4
	defaultLookupTimeout   = 3 * time.Second
	defaultMaxLookupsReq   = 16
	defaultPositiveTTL     = 5 * time.Minute
	defaultNegativeTTL     = time.Minute
	defaultMaxCacheEntries = 4096
	defaultMaxLookupRepos  = 4
)

// OnDemandConfig configures bounded on-demand exact-ref lookup and caching.
type OnDemandConfig struct {
	Engine               *linker.Engine
	Code                 codepb.CodeServiceClient
	CodeToken            forgeauth.Credentials
	Actions              actionspb.ActionsServiceClient
	ActionsToken         forgeauth.Credentials
	Issues               issuespb.IssuesServiceClient
	IssuesToken          forgeauth.Credentials
	Changes              changespb.ChangesServiceClient
	ChangesToken         forgeauth.Credentials
	Checkouts            CheckoutLister
	Repos                RepoLister
	CatalogScopes        map[string]CatalogScope
	MaxConcurrent        int
	LookupTimeout        time.Duration
	MaxLookupsPerRequest int
	MaxReposPerLookup    int
	PositiveTTL          time.Duration
	NegativeTTL          time.Duration
	MaxCacheEntries      int
	Now                  func() time.Time
}

type cacheEntry struct {
	targets   []linker.Target
	found     bool
	expiresAt time.Time
}

// OnDemandResolver resolves explicit references absent from the catalog (commits,
// pipelines, issues, and PRs/MRs) with concurrency caps, timeouts, and positive/negative TTL caching.
type OnDemandResolver struct {
	cfg   OnDemandConfig
	slots chan struct{}
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
}

// NewOnDemandResolver builds an OnDemandResolver with safe defaults.
func NewOnDemandResolver(cfg OnDemandConfig) *OnDemandResolver {
	cfg.MaxConcurrent = clampPositive(cfg.MaxConcurrent, defaultOnDemandConc)
	cfg.MaxLookupsPerRequest = clampPositive(cfg.MaxLookupsPerRequest, defaultMaxLookupsReq)
	cfg.MaxReposPerLookup = clampPositive(cfg.MaxReposPerLookup, defaultMaxLookupRepos)
	cfg.MaxCacheEntries = clampPositive(cfg.MaxCacheEntries, defaultMaxCacheEntries)
	if cfg.LookupTimeout <= 0 {
		cfg.LookupTimeout = defaultLookupTimeout
	}
	if cfg.PositiveTTL <= 0 {
		cfg.PositiveTTL = defaultPositiveTTL
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = defaultNegativeTTL
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &OnDemandResolver{
		cfg:   cfg,
		slots: make(chan struct{}, cfg.MaxConcurrent),
		now:   now,
		cache: make(map[string]cacheEntry),
	}
}

// ResolveUnresolved resolves up to MaxLookupsPerRequest unique explicit refs,
// returning any resolved targets and optionally caching them into the primary catalog.
func (r *OnDemandResolver) ResolveUnresolved(
	ctx context.Context,
	scope linker.Scope,
	unresolved []linker.UnresolvedRef,
) ([]linker.Target, error) {
	if r == nil || len(unresolved) == 0 || !r.hasAnyUpstream() {
		return nil, nil
	}
	refs := selectOnDemandRefs(unresolved, scope.Kinds, r.cfg.MaxLookupsPerRequest)
	if len(refs) == 0 {
		return nil, nil
	}

	effScope := r.effectiveScope(scope)
	repos, checkouts := r.collectLookupContext(ctx, scope, effScope)
	scopeKey := buildCacheScopeKey(scope, effScope)

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		resolved []linker.Target
		seenIDs  = make(map[contextmap.NodeID]bool)
	)

	addTargets := func(items []linker.Target) {
		if len(items) == 0 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, item := range items {
			if !seenIDs[item.ID] {
				seenIDs[item.ID] = true
				resolved = append(resolved, item)
			}
		}
	}

	for _, ref := range refs {
		key := ref.RefKind + "|" + scopeKey + "|" + ref.RawRef
		if cached, found, ok := r.cacheGet(key); ok {
			if found {
				addTargets(cached)
			}
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if !r.acquireSlot(ctx) {
			break
		}
		wg.Add(1)
		go func(item linker.UnresolvedRef, cacheKey string) {
			defer func() {
				r.releaseSlot()
				wg.Done()
			}()
			foundTargets, cacheable := r.lookupOne(ctx, effScope, repos, checkouts, item)
			if len(foundTargets) > 0 {
				r.cachePut(cacheKey, foundTargets, true)
				addTargets(foundTargets)
			} else if cacheable {
				r.cachePut(cacheKey, nil, false)
			}
		}(ref, key)
	}
	wg.Wait()

	if len(resolved) > 0 && r.cfg.Engine != nil && len(scope.Catalogs) > 0 {
		_ = r.cfg.Engine.UpsertTargets(ctx, scope.Catalogs[0], resolved)
	}
	return resolved, nil
}

func (r *OnDemandResolver) hasAnyUpstream() bool {
	return r.cfg.Code != nil || r.cfg.Actions != nil || r.cfg.Issues != nil ||
		r.cfg.Changes != nil || r.cfg.Checkouts != nil
}

func (r *OnDemandResolver) acquireSlot(ctx context.Context) bool {
	select {
	case r.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *OnDemandResolver) releaseSlot() {
	<-r.slots
}

func (r *OnDemandResolver) cacheGet(key string) ([]linker.Target, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cache[key]
	if !ok {
		return nil, false, false
	}
	if !r.now().Before(entry.expiresAt) {
		delete(r.cache, key)
		return nil, false, false
	}
	return slices.Clone(entry.targets), entry.found, true
}

func (r *OnDemandResolver) cachePut(key string, targets []linker.Target, found bool) {
	now := r.now()
	ttl := r.cfg.NegativeTTL
	if found {
		ttl = r.cfg.PositiveTTL
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) >= r.cfg.MaxCacheEntries {
		r.evictExpiredLocked(now)
	}
	if len(r.cache) >= r.cfg.MaxCacheEntries {
		for k := range r.cache {
			delete(r.cache, k)
			break
		}
	}
	r.cache[key] = cacheEntry{
		targets:   slices.Clone(targets),
		found:     found,
		expiresAt: now.Add(ttl),
	}
}

func (r *OnDemandResolver) evictExpiredLocked(now time.Time) {
	for k, entry := range r.cache {
		if !now.Before(entry.expiresAt) {
			delete(r.cache, k)
		}
	}
}

func (r *OnDemandResolver) effectiveScope(scope linker.Scope) CatalogScope {
	eff := CatalogScope{
		Connections:  slices.Clone(scope.Connections),
		Repositories: slices.Clone(scope.Repositories),
	}
	if len(scope.Catalogs) == 0 {
		return eff
	}
	catScope := scopeForCatalog(r.cfg.CatalogScopes, scope.Catalogs[0])
	if len(eff.Connections) == 0 {
		eff.Connections = slices.Clone(catScope.Connections)
	}
	if len(eff.Repositories) == 0 {
		eff.Repositories = slices.Clone(catScope.Repositories)
	}
	return eff
}

func selectOnDemandRefs(
	unresolved []linker.UnresolvedRef,
	allowedKinds []contextmap.NodeKind,
	limit int,
) []linker.UnresolvedRef {
	seen := make(map[string]bool, len(unresolved))
	out := make([]linker.UnresolvedRef, 0, min(len(unresolved), limit))
	for _, ref := range unresolved {
		if !refAllowedByKinds(ref.RefKind, allowedKinds) {
			continue
		}
		key := ref.RefKind + "\x00" + ref.RawRef
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ref)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func refAllowedByKinds(refKind string, allowed []contextmap.NodeKind) bool {
	switch refKind {
	case "commit":
		return len(allowed) == 0 || slices.Contains(allowed, contextmap.KindCommit)
	case "pipeline":
		return len(allowed) == 0 || slices.Contains(allowed, contextmap.KindPipeline)
	case "change":
		return len(allowed) == 0 || slices.Contains(allowed, contextmap.KindChange)
	case "issue_or_change":
		return len(allowed) == 0 ||
			slices.Contains(allowed, contextmap.KindIssue) ||
			slices.Contains(allowed, contextmap.KindChange)
	default:
		return false
	}
}

func buildCacheScopeKey(scope linker.Scope, eff CatalogScope) string {
	conns := slices.Clone(eff.Connections)
	slices.Sort(conns)
	repos := slices.Clone(eff.Repositories)
	slices.Sort(repos)
	return strings.Join(conns, ",") + "|" + strings.Join(repos, ",") + "|" +
		scope.PrimaryRepository + "|" + scope.PrimaryCheckout
}
