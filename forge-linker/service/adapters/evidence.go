package adapters

import (
	"context"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-evidence/library/evidence"
	"github.com/r59q/forge-tools/forge-evidence/library/folder"
	"github.com/r59q/forge-tools/forge-evidence/library/storage"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

// EvidenceConfig configures the checkout-backed forge-evidence adapter.
type EvidenceConfig struct {
	Checkouts     CheckoutLister
	CatalogScopes map[string]CatalogScope
	Limits        evidence.Limits
}

// EvidenceAdapter reads .evidence/<commit>/<entry>/entry.json metadata from
// readable checkouts and emits KindEvidence targets.
type EvidenceAdapter struct {
	cfg EvidenceConfig
}

var _ syncer.Adapter = (*EvidenceAdapter)(nil)

// NewEvidence creates an EvidenceAdapter.
func NewEvidence(cfg EvidenceConfig) *EvidenceAdapter {
	return &EvidenceAdapter{cfg: cfg}
}

// Name returns "evidence".
func (a *EvidenceAdapter) Name() string { return sourceEvidence }

// Sync reads evidence metadata across checkouts in catalog scope.
func (a *EvidenceAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Checkouts == nil {
		return syncer.SyncResult{}, nil
	}
	return syncPerCheckout(ctx, a.cfg.Checkouts, a.cfg.CatalogScopes, catalog, a.Name(), a.scanCheckout)
}

func (a *EvidenceAdapter) scanCheckout(ctx context.Context, chk CheckoutInfo) ([]linker.Target, error) {
	store, openErr := folder.Open(chk.LocalDir, a.cfg.Limits)
	if openErr != nil {
		return nil, nil
	}
	defer func() { _ = store.Close() }()

	entries, listErr := store.List(ctx, storage.Filter{})
	if listErr != nil {
		return nil, nil
	}
	repoKey := RepoKey(chk.Connection, chk.Repository)
	out := make([]linker.Target, 0, len(entries))
	for _, entry := range entries {
		id := contextmap.NodeID{
			Kind:       contextmap.KindEvidence,
			Repository: repoKey,
			Ref:        entry.Subject.Commit + "/" + entry.Name,
		}
		if id.Validate() != nil {
			continue
		}
		meta := map[string]string{
			"evidenceKind": string(entry.Kind),
			"commit":       entry.Subject.Commit,
		}
		if entry.Subject.Path != "" {
			meta["path"] = entry.Subject.Path
		}
		out = append(out, linker.Target{
			ID:         id,
			Title:      entry.Title,
			Aliases:    []string{entry.Name},
			Connection: chk.Connection,
			Repository: chk.Repository,
			Checkout:   chk.ID,
			Source:     sourceEvidence,
			Metadata:   meta,
		})
	}
	return out, nil
}
