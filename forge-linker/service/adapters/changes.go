package adapters

import (
	"context"
	"fmt"
	"strconv"

	"github.com/r59q/forge-tools/forge-changes/service/changespb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

// ChangesConfig configures the forge-changes PR/MR source adapter.
type ChangesConfig struct {
	Client            changespb.ChangesServiceClient
	Token             forgeauth.Credentials
	Repos             RepoLister
	CatalogScopes     map[string]CatalogScope
	MaxChangesPerRepo int
}

// ChangesAdapter syncs pull requests and merge requests from forge-changes.
type ChangesAdapter struct {
	cfg ChangesConfig
}

var _ syncer.Adapter = (*ChangesAdapter)(nil)

// NewChanges creates a ChangesAdapter.
func NewChanges(cfg ChangesConfig) *ChangesAdapter {
	cfg.MaxChangesPerRepo = clampPositive(cfg.MaxChangesPerRepo, DefaultMaxItemsPerRepo)
	return &ChangesAdapter{cfg: cfg}
}

// Name returns "changes".
func (a *ChangesAdapter) Name() string { return sourceChanges }

// Sync fetches pull/merge requests for every repository in catalog scope.
func (a *ChangesAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Client == nil || a.cfg.Repos == nil {
		return syncer.SyncResult{}, nil
	}
	return syncPerRepo(
		ctx, a.cfg.Token, a.cfg.Repos, a.cfg.CatalogScopes, catalog, a.Name(),
		func(callCtx context.Context, repo RepoRef, scope CatalogScope) ([]linker.Target, error) {
			resp, err := a.cfg.Client.ListChanges(callCtx, &changespb.ListChangesRequest{
				Source:     repo.Connection,
				Repository: repo.Repository,
				State:      "all",
			})
			if err != nil {
				return nil, fmt.Errorf("list changes for %s: %w", repo.Repository, err)
			}
			items := resp.GetChanges()
			limit := min(len(items), a.cfg.MaxChangesPerRepo)
			out := make([]linker.Target, 0, limit)
			for _, item := range items[:limit] {
				if target, ok := changeToTarget(item, scope); ok {
					out = append(out, target)
				}
			}
			return out, nil
		},
	)
}

func changeToTarget(item *changespb.ChangeRequest, scope CatalogScope) (linker.Target, bool) {
	ref := item.GetRef()
	if item == nil || ref == nil || ref.GetNumber() <= 0 || ref.GetRepository() == "" {
		return linker.Target{}, false
	}
	conn := ref.GetSource()
	repo := ref.GetRepository()
	if !scope.Matches(conn, repo) {
		return linker.Target{}, false
	}
	meta := map[string]string{}
	if st := item.GetState(); st != "" {
		meta["state"] = st
	}
	if item.GetDraft() {
		meta["draft"] = "true"
	}
	return linker.Target{
		ID: contextmap.NodeID{
			Kind:       contextmap.KindChange,
			Repository: RepoKey(conn, repo),
			Ref:        strconv.FormatInt(ref.GetNumber(), 10),
		},
		Title:      item.GetTitle(),
		WebURL:     item.GetWebUrl(),
		Connection: conn,
		Forge:      item.GetKind(),
		Repository: repo,
		Source:     sourceChanges,
		Metadata:   meta,
	}, true
}
