package adapters

import (
	"context"
	"fmt"
	"strconv"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

// IssuesConfig configures the forge-issues source adapter.
type IssuesConfig struct {
	Client           issuespb.IssuesServiceClient
	Token            forgeauth.Credentials
	Repos            RepoLister
	CatalogScopes    map[string]CatalogScope
	MaxIssuesPerRepo int
}

// IssuesAdapter syncs issues from forge-issues into named catalogs.
type IssuesAdapter struct {
	cfg IssuesConfig
}

var _ syncer.Adapter = (*IssuesAdapter)(nil)

// NewIssues creates an IssuesAdapter.
func NewIssues(cfg IssuesConfig) *IssuesAdapter {
	cfg.MaxIssuesPerRepo = clampPositive(cfg.MaxIssuesPerRepo, DefaultMaxItemsPerRepo)
	return &IssuesAdapter{cfg: cfg}
}

// Name returns "issues".
func (a *IssuesAdapter) Name() string { return sourceIssues }

// Sync fetches issues for all repositories in catalog scope (or account-wide if no RepoLister is set).
func (a *IssuesAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Client == nil {
		return syncer.SyncResult{}, nil
	}
	callCtx, err := AuthCtx(ctx, a.cfg.Token)
	if err != nil {
		return syncer.SyncResult{}, err
	}

	scope := scopeForCatalog(a.cfg.CatalogScopes, catalog)
	var repos []RepoRef
	if a.cfg.Repos != nil {
		repos, err = a.cfg.Repos.ListRepoRefs(ctx, scope)
		if err != nil {
			return syncer.SyncResult{}, err
		}
	}

	var targets []linker.Target
	if len(repos) > 0 {
		for _, repo := range repos {
			if ctx.Err() != nil {
				return syncer.SyncResult{}, ctx.Err()
			}
			items, listErr := a.listRepoIssues(callCtx, repo.Connection, repo.Repository, scope)
			if listErr != nil {
				return syncer.SyncResult{}, listErr
			}
			targets = append(targets, items...)
		}
	} else {
		items, listErr := a.listRepoIssues(callCtx, "", "", scope)
		if listErr != nil {
			return syncer.SyncResult{}, listErr
		}
		targets = append(targets, items...)
	}

	return syncer.SyncResult{
		Targets: targets,
		Cursor:  "issues:" + strconv.Itoa(len(targets)),
	}, nil
}

func (a *IssuesAdapter) listRepoIssues(
	ctx context.Context,
	conn, repoPath string,
	scope CatalogScope,
) ([]linker.Target, error) {
	resp, err := a.cfg.Client.ListIssues(ctx, &issuespb.ListIssuesRequest{
		Source:     conn,
		Repository: repoPath,
		State:      "all",
	})
	if err != nil {
		if repoPath != "" && isUnavailableRepoFeature(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list issues: %w", err)
	}
	issues := resp.GetIssues()
	limit := min(len(issues), a.cfg.MaxIssuesPerRepo)
	out := make([]linker.Target, 0, limit)
	for _, item := range issues[:limit] {
		target, ok := issueToTarget(item, scope)
		if ok {
			out = append(out, target)
		}
	}
	return out, nil
}

func issueToTarget(item *issuespb.Issue, scope CatalogScope) (linker.Target, bool) {
	if item == nil || item.GetNumber() <= 0 || item.GetRepository() == "" {
		return linker.Target{}, false
	}
	conn := item.GetSource().GetId()
	repo := item.GetRepository()
	if !scope.Matches(conn, repo) {
		return linker.Target{}, false
	}
	meta := map[string]string{}
	if st := item.GetState(); st != "" {
		meta["state"] = st
	}
	return linker.Target{
		ID: contextmap.NodeID{
			Kind:       contextmap.KindIssue,
			Repository: RepoKey(conn, repo),
			Ref:        strconv.FormatInt(item.GetNumber(), 10),
		},
		Title:      item.GetTitle(),
		WebURL:     item.GetWebUrl(),
		Connection: conn,
		Forge:      item.GetSource().GetKind(),
		Repository: repo,
		Source:     sourceIssues,
		Metadata:   meta,
	}, true
}
