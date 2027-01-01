package linker

import (
	"context"
	"fmt"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
)

// EngineOptions configures an Engine instance.
type EngineOptions struct {
	// Store backs named catalogs in catalog mode. Optional when only LinkInline is used.
	Store CatalogStore
	// ContextStore persists outgoing LinkReferences when a request supplies Source. Optional.
	ContextStore contextstore.Store
	// Matchers appends custom matchers (such as semantic or LLM matchers) after built-in matchers.
	Matchers []Matcher
	// Limits sets default resource bounds for linking and catalog writes.
	Limits Limits
}

// Engine links text against inline targets or named catalogs and optionally writes
// discovered LinkReferences to a forge-context store.
type Engine struct {
	store        CatalogStore
	contextStore contextstore.Store
	matchers     []Matcher
	limits       Limits
}

// NewEngine creates an Engine with the given options.
func NewEngine(opts EngineOptions) *Engine {
	limits, err := opts.Limits.resolve(DefaultLimits())
	if err != nil {
		limits = DefaultLimits()
	}
	builtIn := []Matcher{ExplicitMatcher{}, PhraseMatcher{}}
	matchers := make([]Matcher, 0, len(builtIn)+len(opts.Matchers))
	matchers = append(matchers, builtIn...)
	matchers = append(matchers, opts.Matchers...)
	return &Engine{
		store:        opts.Store,
		contextStore: opts.ContextStore,
		matchers:     matchers,
		limits:       limits,
	}
}

// LinkInline links req.Text against caller-supplied targets without persisting them.
func (e *Engine) LinkInline(ctx context.Context, req Request, targets []Target) (Result, error) {
	req, limits, err := normalizeRequest(req, e.limits)
	if err != nil {
		return Result{}, err
	}
	if len(targets) > limits.MaxInlineTargets {
		return Result{}, fmt.Errorf("inline target count %d exceeds limit %d: %w", len(targets), limits.MaxInlineTargets, ErrTooLarge)
	}
	for i, target := range targets {
		if err := validateTarget(target); err != nil {
			return Result{}, fmt.Errorf("inline target %d: %w", i, err)
		}
	}
	scoped := filterTargetsByScope(targets, req.Scope)
	return e.linkTargets(ctx, req, sortTargetsCanonical(scoped), limits)
}

// Link links req.Text against the named catalog(s) in req.Scope.Catalogs.
func (e *Engine) Link(ctx context.Context, req Request) (Result, error) {
	if e.store == nil {
		return Result{}, fmt.Errorf("catalog mode requires a CatalogStore: %w", ErrInvalid)
	}
	req, limits, err := normalizeRequest(req, e.limits)
	if err != nil {
		return Result{}, err
	}
	if len(req.Scope.Catalogs) == 0 {
		return Result{}, fmt.Errorf("catalog mode requires at least one catalog name in Scope.Catalogs: %w", ErrInvalid)
	}
	for _, name := range req.Scope.Catalogs {
		if err := validateCatalogName(name); err != nil {
			return Result{}, err
		}
	}

	targets, err := e.store.ListTargets(ctx, req.Scope.Catalogs, TargetFilter{
		Connections:  req.Scope.Connections,
		Repositories: req.Scope.Repositories,
		Kinds:        req.Scope.Kinds,
	})
	if err != nil {
		return Result{}, err
	}
	return e.linkTargets(ctx, req, sortTargetsCanonical(targets), limits)
}

func (e *Engine) linkTargets(ctx context.Context, req Request, targets []Target, limits Limits) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	wb, err := e.resolveWriteBack(req)
	if err != nil {
		return Result{}, err
	}

	lineIdx := buildLineIndex(req.Text)
	segments := scanSegments(req.Text, req.InputMode, req.wrapInlineCode())
	matchInput := MatchInput{
		Text:      req.Text,
		InputMode: req.InputMode,
		Segments:  segments,
		Targets:   targets,
		Scope:     req.Scope,
	}

	matchers := make([]Matcher, 0, len(e.matchers)+len(req.Matchers))
	matchers = append(matchers, e.matchers...)
	matchers = append(matchers, req.Matchers...)

	var proposals []MatchProposal
	for _, matcher := range matchers {
		if matcher == nil {
			continue
		}
		found, matchErr := matcher.Match(ctx, matchInput)
		if matchErr != nil {
			return Result{}, matchErr
		}
		proposals = append(proposals, found...)
	}

	annotations, unresolved, truncated, err := resolveProposals(req, proposals, lineIdx, limits)
	if err != nil {
		return Result{}, err
	}
	rendered, err := renderText(req.Text, annotations, req)
	if err != nil {
		return Result{}, err
	}
	if wb.enabled {
		if err := writeBackReferences(ctx, wb.store, *req.Source, annotations); err != nil {
			return Result{}, err
		}
	}
	return Result{
		Rendered:       rendered,
		Annotations:    annotations,
		UnresolvedRefs: unresolved,
		Truncated:      truncated,
	}, nil
}

type writeBackConfig struct {
	store   contextstore.Store
	enabled bool
}

func (e *Engine) resolveWriteBack(req Request) (writeBackConfig, error) {
	store := req.ContextStore
	if store == nil {
		store = e.contextStore
	}
	if req.WriteBack {
		if req.Source == nil {
			return writeBackConfig{}, fmt.Errorf("write-back requires Request.Source: %w", ErrInvalid)
		}
		if store == nil {
			return writeBackConfig{}, fmt.Errorf("write-back requires a ContextStore: %w", ErrInvalid)
		}
		return writeBackConfig{store: store, enabled: true}, nil
	}
	if req.Source != nil && store != nil {
		return writeBackConfig{store: store, enabled: true}, nil
	}
	return writeBackConfig{}, nil
}

func writeBackReferences(
	ctx context.Context,
	store contextstore.Store,
	source contextmap.Node,
	annotations []Annotation,
) error {
	targetByID := make(map[contextmap.NodeID]contextmap.Node)
	var targetNodes []contextmap.Node
	var links []contextmap.Link

	for _, ann := range annotations {
		if ann.Status != StatusResolved || ann.Target == nil {
			continue
		}
		if _, exists := targetByID[ann.Target.ID]; !exists {
			node := contextmap.Node{ID: ann.Target.ID, Label: ann.Target.Title}
			targetByID[ann.Target.ID] = node
			targetNodes = append(targetNodes, node)
		}
		links = append(links, contextmap.Link{
			Kind: contextmap.LinkReferences,
			From: source.ID,
			To:   ann.Target.ID,
			Occurrence: contextmap.Occurrence{
				ByteStart:   ann.Span.ByteStart,
				ByteEnd:     ann.Span.ByteEnd,
				StartLine:   ann.Span.StartLine,
				StartColumn: ann.Span.StartColumn,
				EndLine:     ann.Span.EndLine,
				EndColumn:   ann.Span.EndColumn,
				Excerpt:     ann.Excerpt,
			},
		})
	}
	return store.ReplaceOutgoingLinks(ctx, source, contextmap.LinkReferences, targetNodes, links)
}

// CreateCatalog creates a new named catalog in the backing CatalogStore.
func (e *Engine) CreateCatalog(ctx context.Context, name string) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(name); err != nil {
		return err
	}
	return e.store.CreateCatalog(ctx, name)
}

// DeleteCatalog deletes a named catalog from the backing CatalogStore.
func (e *Engine) DeleteCatalog(ctx context.Context, name string) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(name); err != nil {
		return err
	}
	return e.store.DeleteCatalog(ctx, name)
}

// ListCatalogs returns metadata for every catalog in the backing CatalogStore.
func (e *Engine) ListCatalogs(ctx context.Context) ([]CatalogInfo, error) {
	if err := e.requireStore(); err != nil {
		return nil, err
	}
	return e.store.ListCatalogs(ctx)
}

// GetCatalog returns metadata for one catalog.
func (e *Engine) GetCatalog(ctx context.Context, name string) (CatalogInfo, error) {
	if err := e.requireStore(); err != nil {
		return CatalogInfo{}, err
	}
	if err := validateCatalogName(name); err != nil {
		return CatalogInfo{}, err
	}
	return e.store.GetCatalog(ctx, name)
}

// SetCatalogMarker updates the sync marker of a catalog.
func (e *Engine) SetCatalogMarker(ctx context.Context, name, marker string) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(name); err != nil {
		return err
	}
	if !validOptionalUTF8(marker) {
		return fmt.Errorf("catalog marker contains invalid UTF-8 or NUL bytes: %w", ErrInvalid)
	}
	return e.store.SetCatalogMarker(ctx, name, marker)
}

// UpsertTargets validates and upserts targets into catalog within the configured catalog capacity.
func (e *Engine) UpsertTargets(ctx context.Context, catalog string, targets []Target) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(catalog); err != nil {
		return err
	}
	for i, target := range targets {
		if err := validateTarget(target); err != nil {
			return fmt.Errorf("target %d: %w", i, err)
		}
	}
	return e.store.UpsertTargets(ctx, catalog, targets, e.limits.MaxCatalogTargets)
}

// DeleteTargets validates IDs and deletes matching targets from catalog.
func (e *Engine) DeleteTargets(ctx context.Context, catalog string, ids []contextmap.NodeID) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(catalog); err != nil {
		return err
	}
	for i, id := range ids {
		if err := id.Validate(); err != nil {
			return fmt.Errorf("target ID %d: %w: %w", i, err, ErrInvalid)
		}
	}
	return e.store.DeleteTargets(ctx, catalog, ids)
}

// ReplaceSourceTargets atomically replaces all targets in catalog with the given source name.
func (e *Engine) ReplaceSourceTargets(ctx context.Context, catalog, source string, targets []Target) error {
	if err := e.requireStore(); err != nil {
		return err
	}
	if err := validateCatalogName(catalog); err != nil {
		return err
	}
	if source == "" || !validOptionalUTF8(source) {
		return fmt.Errorf("source name must be non-empty valid UTF-8: %w", ErrInvalid)
	}
	prepared := make([]Target, len(targets))
	for i, target := range targets {
		if err := validateTarget(target); err != nil {
			return fmt.Errorf("target %d: %w", i, err)
		}
		target.Source = source
		prepared[i] = target
	}
	return e.store.ReplaceSourceTargets(ctx, catalog, source, prepared, e.limits.MaxCatalogTargets)
}

func (e *Engine) requireStore() error {
	if e.store == nil {
		return fmt.Errorf("no CatalogStore configured: %w", ErrInvalid)
	}
	return nil
}
