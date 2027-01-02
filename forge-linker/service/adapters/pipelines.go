package adapters

import (
	"context"
	"fmt"

	"github.com/r59q/forge-tools/forge-actions/service/actionspb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

const (
	defaultRecentPipelines  = 25
	maxRecentPipelinesLimit = 50
)

// PipelinesConfig configures the bounded recent-run pipeline adapter.
type PipelinesConfig struct {
	Client           actionspb.ActionsServiceClient
	Token            forgeauth.Credentials
	Repos            RepoLister
	CatalogScopes    map[string]CatalogScope
	MaxRecentPerRepo int
}

// PipelinesAdapter caches only the most recent page of pipeline runs per scoped
// repository (never walking full CI history) to protect forge API rate limits.
type PipelinesAdapter struct {
	cfg PipelinesConfig
}

var _ syncer.Adapter = (*PipelinesAdapter)(nil)

// NewPipelines creates a PipelinesAdapter capped to a single recent page per repository.
func NewPipelines(cfg PipelinesConfig) *PipelinesAdapter {
	cfg.MaxRecentPerRepo = clampPositive(cfg.MaxRecentPerRepo, defaultRecentPipelines)
	if cfg.MaxRecentPerRepo > maxRecentPipelinesLimit {
		cfg.MaxRecentPerRepo = maxRecentPipelinesLimit
	}
	return &PipelinesAdapter{cfg: cfg}
}

// Name returns "pipelines".
func (a *PipelinesAdapter) Name() string { return sourcePipelines }

// Sync fetches at most page 1 of pipelines per repository in catalog scope.
// It deliberately never follows next_page so high-volume CI histories never
// exhaust forge rate limits or bloat catalog storage.
func (a *PipelinesAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Client == nil || a.cfg.Repos == nil {
		return syncer.SyncResult{}, nil
	}
	return syncPerRepo(
		ctx, a.cfg.Token, a.cfg.Repos, a.cfg.CatalogScopes, catalog, sourcePipelines,
		func(callCtx context.Context, repo RepoRef, scope CatalogScope) ([]linker.Target, error) {
			resp, err := a.cfg.Client.ListPipelines(callCtx, &actionspb.ListPipelinesRequest{
				Source:     repo.Connection,
				Repository: repo.Repository,
				Page:       1,
			})
			if err != nil {
				if isUnavailableRepoFeature(err) {
					return nil, nil
				}
				return nil, fmt.Errorf("list recent pipelines for %s: %w", repo.Repository, err)
			}
			items := resp.GetPipelines()
			limit := min(len(items), a.cfg.MaxRecentPerRepo)
			out := make([]linker.Target, 0, limit)
			for _, pipe := range items[:limit] {
				if target, ok := pipelineToTarget(pipe, repo.Forge, scope, sourcePipelines); ok {
					out = append(out, target)
				}
			}
			return out, nil
		},
	)
}

func pipelineToTarget(
	pipe *actionspb.Pipeline,
	forgeKind string,
	scope CatalogScope,
	source string,
) (linker.Target, bool) {
	ref := pipe.GetRef()
	if pipe == nil || ref == nil || ref.GetId() == "" || ref.GetRepository() == "" {
		return linker.Target{}, false
	}
	conn := ref.GetSource()
	repo := ref.GetRepository()
	if !scope.Matches(conn, repo) {
		return linker.Target{}, false
	}
	title := pipe.GetName()
	if title == "" {
		title = "pipeline #" + ref.GetId()
	}
	meta := map[string]string{}
	if st := pipe.GetStatus(); st != nil {
		if st.GetPhase() != "" {
			meta["phase"] = st.GetPhase()
		}
		if st.GetResult() != "" {
			meta["result"] = st.GetResult()
		}
	}
	if br := pipe.GetBranch(); br != "" {
		meta["branch"] = br
	}
	if commit := pipe.GetCommit(); commit != "" {
		meta["commit"] = commit
	}
	return linker.Target{
		ID: contextmap.NodeID{
			Kind:       contextmap.KindPipeline,
			Repository: RepoKey(conn, repo),
			Ref:        ref.GetId(),
		},
		Title:      title,
		Aliases:    []string{"pipeline #" + ref.GetId(), "run #" + ref.GetId()},
		WebURL:     pipe.GetWebUrl(),
		Connection: conn,
		Forge:      forgeKind,
		Repository: repo,
		Source:     source,
		Metadata:   meta,
	}, true
}
