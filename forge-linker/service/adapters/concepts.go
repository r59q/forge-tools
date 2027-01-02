package adapters

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

// ConceptsConfig configures the Markdown heading concept discovery adapter.
type ConceptsConfig struct {
	Checkouts     CheckoutLister
	ContextStore  contextstore.Store
	CatalogScopes map[string]CatalogScope
	MaxFiles      int
	MaxFileBytes  int
}

// ConceptsAdapter discovers shared Markdown # heading concepts across checkouts via
// forge-context's DiscoverConcepts and optionally persists support/grouping links.
type ConceptsAdapter struct {
	cfg ConceptsConfig
}

var _ syncer.Adapter = (*ConceptsAdapter)(nil)

// NewConcepts creates a ConceptsAdapter.
func NewConcepts(cfg ConceptsConfig) *ConceptsAdapter {
	cfg.MaxFiles = clampPositive(cfg.MaxFiles, DefaultMaxFiles)
	cfg.MaxFileBytes = clampPositive(cfg.MaxFileBytes, DefaultMaxFileBytes)
	return &ConceptsAdapter{cfg: cfg}
}

// Name returns "concepts".
func (a *ConceptsAdapter) Name() string { return sourceConcepts }

// Sync reads Markdown files from checkouts in catalog scope and emits discovered concepts.
func (a *ConceptsAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Checkouts == nil {
		return syncer.SyncResult{}, nil
	}
	scope := scopeForCatalog(a.cfg.CatalogScopes, catalog)
	checkouts, err := a.cfg.Checkouts.ListCheckouts(ctx, scope)
	if err != nil {
		return syncer.SyncResult{}, err
	}

	files, err := a.collectMarkdownFiles(ctx, checkouts)
	if err != nil {
		return syncer.SyncResult{}, err
	}
	if len(files) == 0 {
		return syncer.SyncResult{Cursor: "concepts:0"}, nil
	}

	graph, err := contextmap.DiscoverConcepts(files)
	if err != nil {
		return syncer.SyncResult{}, err
	}

	if a.cfg.ContextStore != nil {
		if err := persistConceptGraph(ctx, a.cfg.ContextStore, graph); err != nil {
			return syncer.SyncResult{}, err
		}
	}

	var targets []linker.Target
	for _, node := range graph.Nodes() {
		if node.ID.Kind != contextmap.KindConcept {
			continue
		}
		targets = append(targets, linker.Target{
			ID:     node.ID,
			Title:  node.Label,
			Source: sourceConcepts,
		})
	}

	return syncer.SyncResult{
		Targets: targets,
		Cursor:  "concepts:" + strconv.Itoa(len(targets)),
	}, nil
}

func (a *ConceptsAdapter) collectMarkdownFiles(
	ctx context.Context,
	checkouts []CheckoutInfo,
) (map[contextmap.NodeID]string, error) {
	files := make(map[contextmap.NodeID]string)
	for _, chk := range checkouts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		repoKey := RepoKey(chk.Connection, chk.Repository)
		err := walkSafeCheckoutFiles(ctx, chk.LocalDir, a.cfg.MaxFiles, func(relPath string, isDir bool) error {
			if isDir || !strings.EqualFold(filepath.Ext(relPath), ".md") {
				return nil
			}
			if len(files) >= a.cfg.MaxFiles {
				return filepath.SkipAll
			}
			fullPath := filepath.Join(chk.LocalDir, filepath.FromSlash(relPath))
			info, statErr := os.Stat(fullPath)
			if statErr != nil || info.IsDir() || info.Size() > int64(a.cfg.MaxFileBytes) {
				return nil
			}
			//nolint:gosec // fullPath is constrained inside chk.LocalDir by walkSafeCheckoutFiles.
			data, readErr := os.ReadFile(fullPath)
			if readErr != nil {
				return nil
			}
			id := contextmap.NodeID{Kind: contextmap.KindFile, Repository: repoKey, Path: relPath}
			if id.Validate() == nil {
				files[id] = string(data)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func persistConceptGraph(ctx context.Context, store contextstore.Store, graph *contextmap.Graph) error {
	linksBySource := make(map[contextmap.NodeID][]contextmap.Link)
	for _, link := range graph.Links() {
		linksBySource[link.From] = append(linksBySource[link.From], link)
	}
	for _, node := range graph.Nodes() {
		if node.ID.Kind != contextmap.KindConcept {
			continue
		}
		var supportLinks, groupLinks []contextmap.Link
		var supportTargets, groupTargets []contextmap.Node
		for _, link := range linksBySource[node.ID] {
			dst, _ := graph.Node(link.To)
			switch link.Kind {
			case contextmap.LinkSupportedBy:
				supportLinks = append(supportLinks, link)
				supportTargets = append(supportTargets, dst)
			case contextmap.LinkGroups:
				groupLinks = append(groupLinks, link)
				groupTargets = append(groupTargets, dst)
			}
		}
		if err := store.ReplaceOutgoingLinks(ctx, node, contextmap.LinkSupportedBy, supportTargets, supportLinks); err != nil {
			return err
		}
		if err := store.ReplaceOutgoingLinks(ctx, node, contextmap.LinkGroups, groupTargets, groupLinks); err != nil {
			return err
		}
	}
	return nil
}
