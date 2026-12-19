package trigger

import (
	"context"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-actions/library/actions"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/glob"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
	"github.com/r59q/forge-tools/forge-repositories/library/repositories"
)

// Discover scans recent pipeline runs for target through forge-actions,
// verifies each candidate against forge-repositories and cfg, and collects
// jobs overview and bounded log evidence only for matching runs.
//
// Each matched run receives a deterministic EventID and DeliveryKey so
// repeated discovery passes preserve identity for redelivery deduplication.
func (e *Evaluator) Discover(
	ctx context.Context,
	cfg blueprint.TriggerConfig,
	target DiscoveryTarget,
) ([]Result, error) {
	if err := validateTriggerConfig(cfg); err != nil {
		return nil, err
	}
	repoPath, maxPages, limit, err := validateDiscoveryTarget(target)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !matchExact(cfg.Filter.Origins, string(reactor.OriginPoll)) {
		return nil, nil
	}
	if !glob.MatchAny(cfg.Filter.Repositories, repoPath, true) {
		return nil, nil
	}

	src, found, err := e.findSource(ctx, target.Connection)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: connection %q", actions.ErrUnknownSource, target.Connection)
	}

	repoClient, actClient, supportsDefs, err := newClients(src)
	if err != nil {
		return nil, err
	}

	repo, err := repoClient.Get(ctx, repositories.Ref{Source: src.ID, Path: repoPath})
	if err != nil {
		return nil, fmt.Errorf("trigger: lookup repository %q: %w", repoPath, err)
	}
	if !glob.MatchAny(cfg.Filter.Repositories, repo.Path, true) {
		return nil, nil
	}
	if cfg.Filter.DefaultBranchOnly && repo.DefaultBranch == "" {
		return nil, nil
	}

	return e.discoverPages(ctx, cfg, actClient, repo, src.ID, supportsDefs, maxPages, limit)
}

func (e *Evaluator) discoverPages(
	ctx context.Context,
	cfg blueprint.TriggerConfig,
	actClient *actions.Client,
	repo repositories.Repository,
	connID string,
	supportsDefs bool,
	maxPages int,
	limit int,
) ([]Result, error) {
	repoRef := actions.RepositoryRef{Source: connID, Repository: repo.Path}
	listOpts := buildDiscoveryListOptions(cfg, repoRef, repo.DefaultBranch)

	var matches []Result
	pageNum := 1
	for pageNum <= maxPages && len(matches) < limit {
		listOpts.Page = pageNum
		page, err := actClient.ListPipelines(ctx, listOpts)
		if err != nil {
			return nil, fmt.Errorf("trigger: list pipelines for %q page %d: %w", repo.Path, pageNum, err)
		}

		for _, p := range page.Pipelines {
			if len(matches) >= limit {
				break
			}

			cand := eventCandidate{
				eventID:    discoveryEventID(connID, repo.Path, p.ID, p.Attempt),
				eventType:  cfg.Event,
				origin:     string(reactor.OriginPoll),
				connection: connID,
				repository: repo.Path,
			}

			res, err := e.verifyAndCollect(ctx, cfg, actClient, repoRef, repo, p, cand, supportsDefs)
			if err != nil {
				return nil, err
			}
			if res.Matched {
				matches = append(matches, res)
			}
		}

		if page.NextPage == 0 {
			break
		}
		pageNum = page.NextPage
	}

	return matches, nil
}

func buildDiscoveryListOptions(
	cfg blueprint.TriggerConfig,
	repoRef actions.RepositoryRef,
	defaultBranch string,
) actions.ListOptions {
	opts := actions.ListOptions{
		RepositoryRef: repoRef,
		Phase:         phaseFinished,
	}
	if cfg.Filter.DefaultBranchOnly {
		opts.Branch = defaultBranch
	} else if len(cfg.Filter.Branches) == 1 && !strings.ContainsAny(cfg.Filter.Branches[0], "*?[") {
		opts.Branch = cfg.Filter.Branches[0]
	}
	if len(cfg.Filter.Results) == 1 {
		opts.Result = cfg.Filter.Results[0]
	}

	return opts
}

func validateDiscoveryTarget(target DiscoveryTarget) (string, int, int, error) {
	if !isTrimmedPrintable(target.Connection) {
		return "", 0, 0, fmt.Errorf("%w: discovery connection is required", ErrInvalid)
	}
	repoPath, ok := forgerest.CleanPath(target.Repository)
	if !ok {
		return "", 0, 0, fmt.Errorf("%w: invalid discovery repository %q", ErrInvalid, target.Repository)
	}
	if target.MaxPages < 0 || target.MaxPages > MaxDiscoveryPages {
		return "", 0, 0, fmt.Errorf("%w: discovery max_pages must be between 0 and %d", ErrInvalid, MaxDiscoveryPages)
	}
	if target.Limit < 0 {
		return "", 0, 0, fmt.Errorf("%w: discovery limit must not be negative", ErrInvalid)
	}

	maxPages := defaultInt(target.MaxPages, DefaultDiscoveryMaxPages)
	limit := defaultInt(target.Limit, DefaultDiscoveryLimit)

	return repoPath, maxPages, limit, nil
}
