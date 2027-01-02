package adapters

import (
	"context"
	"fmt"
	"strconv"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"github.com/r59q/forge-tools/forge-repositories/service/repositoriespb"
)

// RepositoriesConfig configures the forge-repositories source adapter.
type RepositoriesConfig struct {
	Client         repositoriespb.RepositoriesServiceClient
	Token          forgeauth.Credentials
	CatalogScopes  map[string]CatalogScope
	MaxRepos       int
	MaxRefsPerRepo int
}

// RepositoriesAdapter syncs repositories, branches, and tags from forge-repositories.
type RepositoriesAdapter struct {
	cfg RepositoriesConfig
}

var (
	_ syncer.Adapter = (*RepositoriesAdapter)(nil)
	_ RepoLister     = (*RepositoriesAdapter)(nil)
)

// NewRepositories creates a RepositoriesAdapter.
func NewRepositories(cfg RepositoriesConfig) *RepositoriesAdapter {
	cfg.MaxRepos = clampPositive(cfg.MaxRepos, DefaultMaxRepos)
	cfg.MaxRefsPerRepo = clampPositive(cfg.MaxRefsPerRepo, DefaultMaxRefsPerRepo)
	return &RepositoriesAdapter{cfg: cfg}
}

// Name returns "repositories".
func (a *RepositoriesAdapter) Name() string { return sourceRepositories }

// ListRepoRefs enumerates repositories matching scope for downstream adapters.
func (a *RepositoriesAdapter) ListRepoRefs(ctx context.Context, scope CatalogScope) ([]RepoRef, error) {
	if a == nil || a.cfg.Client == nil {
		return nil, nil
	}
	callCtx, err := AuthCtx(ctx, a.cfg.Token)
	if err != nil {
		return nil, err
	}
	resp, err := a.cfg.Client.ListRepositories(callCtx, &repositoriespb.ListRepositoriesRequest{})
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	out := make([]RepoRef, 0, min(len(resp.GetRepositories()), a.cfg.MaxRepos))
	for _, repo := range resp.GetRepositories() {
		conn := repo.GetSource().GetId()
		path := repo.GetPath()
		if path == "" || !scope.Matches(conn, path) {
			continue
		}
		out = append(out, RepoRef{
			Connection: conn,
			Forge:      repo.GetSource().GetKind(),
			Repository: path,
		})
		if len(out) >= a.cfg.MaxRepos {
			break
		}
	}
	return out, nil
}

// Sync fetches repositories, branches, and tags scoped to catalog.
func (a *RepositoriesAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Client == nil {
		return syncer.SyncResult{}, nil
	}
	callCtx, err := AuthCtx(ctx, a.cfg.Token)
	if err != nil {
		return syncer.SyncResult{}, err
	}
	resp, err := a.cfg.Client.ListRepositories(callCtx, &repositoriespb.ListRepositoriesRequest{})
	if err != nil {
		return syncer.SyncResult{}, fmt.Errorf("list repositories: %w", err)
	}

	scope := scopeForCatalog(a.cfg.CatalogScopes, catalog)
	var targets []linker.Target
	repoCount := 0

	for _, repo := range resp.GetRepositories() {
		if ctx.Err() != nil {
			return syncer.SyncResult{}, ctx.Err()
		}
		conn := repo.GetSource().GetId()
		forgeKind := repo.GetSource().GetKind()
		repoPath := repo.GetPath()
		if repoPath == "" || !scope.Matches(conn, repoPath) {
			continue
		}
		repoCount++
		if repoCount > a.cfg.MaxRepos {
			break
		}
		repoKey := RepoKey(conn, repoPath)
		targets = append(targets, repoToTarget(repo, repoKey, conn, forgeKind))

		branchTargets, err := a.syncBranches(callCtx, repoKey, conn, forgeKind, repoPath)
		if err != nil {
			return syncer.SyncResult{}, err
		}
		targets = append(targets, branchTargets...)

		tagTargets, err := a.syncTags(callCtx, repoKey, conn, forgeKind, repoPath)
		if err != nil {
			return syncer.SyncResult{}, err
		}
		targets = append(targets, tagTargets...)
	}

	return syncer.SyncResult{
		Targets: targets,
		Cursor:  "repos:" + strconv.Itoa(repoCount),
	}, nil
}

func repoToTarget(repo *repositoriespb.Repository, repoKey, conn, forgeKind string) linker.Target {
	var aliases []string
	if name := repo.GetName(); name != "" && name != repo.GetPath() {
		aliases = append(aliases, name)
	}
	meta := map[string]string{}
	if vis := repo.GetVisibility(); vis != "" {
		meta["visibility"] = vis
	}
	if def := repo.GetDefaultBranch(); def != "" {
		meta["defaultBranch"] = def
	}
	return linker.Target{
		ID:         contextmap.NodeID{Kind: contextmap.KindRepository, Repository: repoKey},
		Title:      repo.GetPath(),
		Aliases:    aliases,
		WebURL:     repo.GetWebUrl(),
		Connection: conn,
		Forge:      forgeKind,
		Repository: repo.GetPath(),
		Source:     sourceRepositories,
		Metadata:   meta,
	}
}

func (a *RepositoriesAdapter) syncBranches(
	ctx context.Context,
	repoKey, conn, forgeKind, repoPath string,
) ([]linker.Target, error) {
	resp, err := a.cfg.Client.ListBranches(ctx, &repositoriespb.ListBranchesRequest{
		Path:   repoPath,
		Source: conn,
	})
	if err != nil {
		if isUnavailableRepoFeature(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list branches for %s: %w", repoPath, err)
	}
	branches := resp.GetBranches()
	limit := min(len(branches), a.cfg.MaxRefsPerRepo)
	out := make([]linker.Target, 0, limit)
	for _, br := range branches[:limit] {
		if br.GetName() == "" {
			continue
		}
		meta := map[string]string{}
		if br.GetSha() != "" {
			meta["sha"] = br.GetSha()
		}
		if br.GetDefault() {
			meta["default"] = "true"
		}
		out = append(out, linker.Target{
			ID:         contextmap.NodeID{Kind: contextmap.KindBranch, Repository: repoKey, Ref: br.GetName()},
			Title:      br.GetName(),
			Connection: conn,
			Forge:      forgeKind,
			Repository: repoPath,
			Source:     sourceRepositories,
			Metadata:   meta,
		})
	}
	return out, nil
}

func (a *RepositoriesAdapter) syncTags(
	ctx context.Context,
	repoKey, conn, forgeKind, repoPath string,
) ([]linker.Target, error) {
	resp, err := a.cfg.Client.ListTags(ctx, &repositoriespb.ListTagsRequest{
		Path:   repoPath,
		Source: conn,
	})
	if err != nil {
		if isUnavailableRepoFeature(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list tags for %s: %w", repoPath, err)
	}
	tags := resp.GetTags()
	limit := min(len(tags), a.cfg.MaxRefsPerRepo)
	out := make([]linker.Target, 0, limit)
	for _, tag := range tags[:limit] {
		if tag.GetName() == "" {
			continue
		}
		meta := map[string]string{}
		if tag.GetSha() != "" {
			meta["sha"] = tag.GetSha()
		}
		out = append(out, linker.Target{
			ID:         contextmap.NodeID{Kind: contextmap.KindTag, Repository: repoKey, Ref: tag.GetName()},
			Title:      tag.GetName(),
			Connection: conn,
			Forge:      forgeKind,
			Repository: repoPath,
			Source:     sourceRepositories,
			Metadata:   meta,
		})
	}
	return out, nil
}
