package adapters

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/r59q/forge-tools/forge-actions/service/actionspb"
	"github.com/r59q/forge-tools/forge-changes/service/changespb"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (r *OnDemandResolver) collectLookupContext(
	ctx context.Context,
	scope linker.Scope,
	eff CatalogScope,
) ([]RepoRef, []CheckoutInfo) {
	lookupCtx, cancel := context.WithTimeout(ctx, r.cfg.LookupTimeout)
	defer cancel()

	var repos []RepoRef
	if r.cfg.Repos != nil {
		if listed, err := r.cfg.Repos.ListRepoRefs(lookupCtx, eff); err == nil {
			repos = append(repos, listed...)
		}
	}
	var checkouts []CheckoutInfo
	if r.cfg.Checkouts != nil {
		if listed, err := r.cfg.Checkouts.ListCheckouts(lookupCtx, eff); err == nil {
			checkouts = append(checkouts, listed...)
		}
	}

	repos = mergeReposWithCheckoutsAndScope(repos, checkouts, scope, eff)
	prioritizeRepos(repos, scope.PrimaryRepository)
	prioritizeCheckouts(checkouts, scope.PrimaryCheckout, scope.PrimaryRepository)
	return repos, checkouts
}

func mergeReposWithCheckoutsAndScope(
	repos []RepoRef,
	checkouts []CheckoutInfo,
	scope linker.Scope,
	eff CatalogScope,
) []RepoRef {
	seenKey := make(map[string]bool, len(repos)+len(checkouts))
	seenRepo := make(map[string]bool, len(repos)+len(checkouts))
	for _, repo := range repos {
		seenKey[strings.ToLower(RepoKey(repo.Connection, repo.Repository))] = true
		seenRepo[strings.ToLower(repo.Repository)] = true
	}
	addRepo := func(conn, repoPath string, fallbackOnly bool) {
		if repoPath == "" {
			return
		}
		lowRepo := strings.ToLower(repoPath)
		if fallbackOnly && conn == "" && seenRepo[lowRepo] {
			return
		}
		key := strings.ToLower(RepoKey(conn, repoPath))
		if seenKey[key] {
			return
		}
		seenKey[key] = true
		seenRepo[lowRepo] = true
		repos = append(repos, RepoRef{Connection: conn, Repository: repoPath})
	}
	for _, chk := range checkouts {
		addRepo(chk.Connection, chk.Repository, false)
	}
	defaultConn := ""
	if len(eff.Connections) == 1 {
		defaultConn = eff.Connections[0]
	}
	if scope.PrimaryRepository != "" {
		addRepo(defaultConn, scope.PrimaryRepository, true)
	}
	for _, repoPath := range eff.Repositories {
		addRepo(defaultConn, repoPath, true)
	}
	return repos
}

func prioritizeRepos(repos []RepoRef, primary string) {
	if primary == "" || len(repos) < 2 {
		return
	}
	slices.SortStableFunc(repos, func(a, b RepoRef) int {
		aMatch := repoMatchesFilter(a, primary)
		bMatch := repoMatchesFilter(b, primary)
		if aMatch && !bMatch {
			return -1
		}
		if !aMatch && bMatch {
			return 1
		}
		return 0
	})
}

func prioritizeCheckouts(checkouts []CheckoutInfo, primaryCheckout, primaryRepo string) {
	if len(checkouts) < 2 || (primaryCheckout == "" && primaryRepo == "") {
		return
	}
	slices.SortStableFunc(checkouts, func(a, b CheckoutInfo) int {
		return checkoutScore(b, primaryCheckout, primaryRepo) - checkoutScore(a, primaryCheckout, primaryRepo)
	})
}

func checkoutScore(chk CheckoutInfo, primaryCheckout, primaryRepo string) int {
	score := 0
	if primaryCheckout != "" && chk.ID == primaryCheckout {
		score += 2
	}
	if primaryRepo != "" && (strings.EqualFold(chk.Repository, primaryRepo) ||
		strings.EqualFold(RepoKey(chk.Connection, chk.Repository), primaryRepo)) {
		score++
	}
	return score
}

func (r *OnDemandResolver) lookupOne(
	ctx context.Context,
	eff CatalogScope,
	repos []RepoRef,
	checkouts []CheckoutInfo,
	ref linker.UnresolvedRef,
) ([]linker.Target, bool) {
	lookupCtx, cancel := context.WithTimeout(ctx, r.cfg.LookupTimeout)
	defer cancel()

	switch ref.RefKind {
	case "commit":
		return r.lookupCommit(lookupCtx, repos, checkouts, ref.RawRef)
	case "pipeline":
		return r.lookupPipeline(lookupCtx, eff, repos, ref.RawRef)
	case "change", "issue_or_change":
		return r.lookupIssueOrChange(lookupCtx, eff, repos, ref.RawRef)
	default:
		return nil, false
	}
}

func (r *OnDemandResolver) lookupPipeline(
	ctx context.Context,
	eff CatalogScope,
	repos []RepoRef,
	pipeID string,
) ([]linker.Target, bool) {
	if r.cfg.Actions == nil || !isAllDigits(pipeID) || len(repos) == 0 {
		return nil, false
	}
	callCtx, err := AuthCtx(ctx, r.cfg.ActionsToken)
	if err != nil {
		return nil, false
	}

	limit := min(len(repos), r.cfg.MaxReposPerLookup)
	transient := false
	for _, repo := range repos[:limit] {
		resp, getErr := r.cfg.Actions.GetPipeline(callCtx, &actionspb.GetPipelineRequest{
			Source:     repo.Connection,
			Repository: repo.Repository,
			Id:         pipeID,
		})
		if getErr != nil {
			if !isDefinitiveNotFound(getErr) {
				transient = true
			}
			continue
		}
		if target, ok := pipelineToTarget(resp.GetPipeline(), repo.Forge, eff, sourceOnDemand); ok {
			return []linker.Target{target}, true
		}
	}
	return nil, !transient
}

func (r *OnDemandResolver) lookupIssueOrChange(
	ctx context.Context,
	eff CatalogScope,
	repos []RepoRef,
	rawRef string,
) ([]linker.Target, bool) {
	repoFilter, sigil, num, ok := parseRawIssueRef(rawRef)
	if !ok {
		return nil, true
	}
	candidates := filterRepos(repos, repoFilter, r.cfg.MaxReposPerLookup)
	if len(candidates) == 0 && repoFilter != "" {
		conn := ""
		if len(eff.Connections) == 1 {
			conn = eff.Connections[0]
		}
		candidates = []RepoRef{{Connection: conn, Repository: repoFilter}}
	}
	if len(candidates) == 0 {
		return nil, false
	}

	if sigil == '!' {
		return r.lookupChangesByNumber(ctx, eff, candidates, num, true)
	}
	return r.lookupHashByNumber(ctx, eff, candidates, num)
}

func (r *OnDemandResolver) lookupHashByNumber(
	ctx context.Context,
	eff CatalogScope,
	candidates []RepoRef,
	num int64,
) ([]linker.Target, bool) {
	if r.cfg.Issues == nil && r.cfg.Changes == nil {
		return nil, false
	}
	transient := false
	if r.cfg.Issues != nil {
		targets, cacheable := r.lookupIssuesByNumber(ctx, eff, candidates, num)
		if len(targets) > 0 {
			return targets, true
		}
		if !cacheable {
			transient = true
		}
	}
	if r.cfg.Changes != nil {
		targets, cacheable := r.lookupChangesByNumber(ctx, eff, candidates, num, false)
		if len(targets) > 0 {
			return targets, true
		}
		if !cacheable {
			transient = true
		}
	}
	return nil, !transient
}

func (r *OnDemandResolver) lookupIssuesByNumber(
	ctx context.Context,
	eff CatalogScope,
	candidates []RepoRef,
	num int64,
) ([]linker.Target, bool) {
	callCtx, err := AuthCtx(ctx, r.cfg.IssuesToken)
	if err != nil {
		return nil, false
	}
	transient := false
	for _, repo := range candidates {
		resp, getErr := r.cfg.Issues.GetIssue(callCtx, &issuespb.GetIssueRequest{
			Source:     repo.Connection,
			Repository: repo.Repository,
			Number:     num,
		})
		if getErr != nil {
			if !isDefinitiveNotFound(getErr) {
				transient = true
			}
			continue
		}
		if target, ok := issueToTarget(resp.GetIssue(), eff); ok {
			target.Source = sourceOnDemand
			return []linker.Target{target}, true
		}
	}
	return nil, !transient
}

func (r *OnDemandResolver) lookupChangesByNumber(
	ctx context.Context,
	eff CatalogScope,
	candidates []RepoRef,
	num int64,
	allowGitLab bool,
) ([]linker.Target, bool) {
	if r.cfg.Changes == nil {
		return nil, false
	}
	callCtx, err := AuthCtx(ctx, r.cfg.ChangesToken)
	if err != nil {
		return nil, false
	}
	transient := false
	for _, repo := range candidates {
		if !allowGitLab && strings.EqualFold(repo.Forge, forgeKindGitLab) {
			continue
		}
		resp, getErr := r.cfg.Changes.GetChange(callCtx, &changespb.GetChangeRequest{
			Source:     repo.Connection,
			Repository: repo.Repository,
			Number:     num,
		})
		if getErr != nil {
			if !isDefinitiveNotFound(getErr) {
				transient = true
			}
			continue
		}
		item := resp.GetChange()
		if !allowGitLab && strings.EqualFold(item.GetKind(), forgeKindGitLab) {
			continue
		}
		if target, ok := changeToTarget(item, eff); ok {
			target.Source = sourceOnDemand
			return []linker.Target{target}, true
		}
	}
	return nil, !transient
}

func filterRepos(repos []RepoRef, repoFilter string, maxCount int) []RepoRef {
	if repoFilter == "" {
		return repos[:min(len(repos), maxCount)]
	}
	var out []RepoRef
	for _, repo := range repos {
		if repoMatchesFilter(repo, repoFilter) {
			out = append(out, repo)
			if len(out) >= maxCount {
				break
			}
		}
	}
	return out
}

func repoMatchesFilter(repo RepoRef, filter string) bool {
	return strings.EqualFold(repo.Repository, filter) ||
		strings.EqualFold(RepoKey(repo.Connection, repo.Repository), filter)
}

func parseRawIssueRef(raw string) (string, byte, int64, bool) {
	idx := strings.IndexAny(raw, "#!")
	if idx < 0 || idx+1 >= len(raw) {
		return "", 0, 0, false
	}
	num, err := strconv.ParseInt(raw[idx+1:], 10, 64)
	if err != nil || num <= 0 {
		return "", 0, 0, false
	}
	return raw[:idx], raw[idx], num, true
}

func isDefinitiveNotFound(err error) bool {
	code := status.Code(err)
	return code == codes.NotFound || code == codes.InvalidArgument
}

func isAllDigits(value string) bool {
	if value == "" || value[0] == '0' {
		return false
	}
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}
