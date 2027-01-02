package adapters

import (
	"bytes"
	"context"
	"os/exec"
	"strings"

	"github.com/r59q/forge-tools/forge-code/service/codepb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

const maxCommitTitleBytes = 200

func (r *OnDemandResolver) lookupCommit(
	ctx context.Context,
	repos []RepoRef,
	checkouts []CheckoutInfo,
	sha string,
) ([]linker.Target, bool) {
	if !isLowerHexSHA(sha) {
		return nil, true
	}
	if targets := lookupCommitInCheckouts(ctx, checkouts, sha, r.cfg.MaxReposPerLookup); len(targets) > 0 {
		return targets, true
	}
	if r.cfg.Code == nil || (len(sha) != 40 && len(sha) != 64) || len(repos) == 0 {
		return nil, len(checkouts) > 0 && ctx.Err() == nil
	}
	callCtx, err := AuthCtx(ctx, r.cfg.CodeToken)
	if err != nil {
		return nil, false
	}

	limit := min(len(repos), r.cfg.MaxReposPerLookup)
	transient := false
	for _, repo := range repos[:limit] {
		resp, getErr := r.cfg.Code.GetCommit(callCtx, &codepb.GetCommitRequest{
			Source:     repo.Connection,
			Repository: repo.Repository,
			Revision:   sha,
		})
		if getErr != nil {
			if !isDefinitiveNotFound(getErr) {
				transient = true
			}
			continue
		}
		if target, ok := commitToTarget(resp.GetCommit(), repo); ok {
			return []linker.Target{target}, true
		}
	}
	return nil, !transient
}

func lookupCommitInCheckouts(
	ctx context.Context,
	checkouts []CheckoutInfo,
	sha string,
	maxRepos int,
) []linker.Target {
	limit := min(len(checkouts), maxRepos)
	for _, chk := range checkouts[:limit] {
		fullSHA, ok := gitRevParseCommit(ctx, chk.LocalDir, sha)
		if !ok {
			continue
		}
		title := gitCommitSubject(ctx, chk.LocalDir, fullSHA)
		if title == "" {
			title = shortSHA(fullSHA)
		}
		return []linker.Target{{
			ID: contextmap.NodeID{
				Kind:       contextmap.KindCommit,
				Repository: RepoKey(chk.Connection, chk.Repository),
				Ref:        fullSHA,
			},
			Title:      title,
			Aliases:    commitAliases(fullSHA),
			Connection: chk.Connection,
			Repository: chk.Repository,
			Checkout:   chk.ID,
			Source:     sourceOnDemand,
		}}
	}
	return nil
}

func gitRevParseCommit(ctx context.Context, dir, sha string) (string, bool) {
	//nolint:gosec // sha is strictly validated lowercase hex by isLowerHexSHA.
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory="+dir, "-C", dir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	resolved := strings.TrimSpace(string(out))
	if len(resolved) != 40 && len(resolved) != 64 {
		return "", false
	}
	if !isLowerHexSHA(resolved) {
		return "", false
	}
	return resolved, true
}

func gitCommitSubject(ctx context.Context, dir, fullSHA string) string {
	//nolint:gosec // fullSHA is strictly validated 40/64-char lowercase hex.
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory="+dir, "-C", dir, "show", "-s", "--format=%s", fullSHA)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return trimCommitTitle(string(bytes.TrimSpace(out)))
}

func commitToTarget(commit *codepb.Commit, repo RepoRef) (linker.Target, bool) {
	if commit == nil || !isLowerHexSHA(commit.GetId()) {
		return linker.Target{}, false
	}
	fullSHA := commit.GetId()
	title := trimCommitTitle(firstLine(commit.GetMessage()))
	if title == "" {
		title = shortSHA(fullSHA)
	}
	return linker.Target{
		ID: contextmap.NodeID{
			Kind:       contextmap.KindCommit,
			Repository: RepoKey(repo.Connection, repo.Repository),
			Ref:        fullSHA,
		},
		Title:      title,
		Aliases:    commitAliases(fullSHA),
		Connection: repo.Connection,
		Forge:      repo.Forge,
		Repository: repo.Repository,
		Source:     sourceOnDemand,
	}, true
}

func isLowerHexSHA(value string) bool {
	if len(value) < 7 || len(value) > 64 {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

func shortSHA(full string) string {
	return full[:min(12, len(full))]
}

func commitAliases(full string) []string {
	aliases := []string{full[:min(7, len(full))]}
	if len(full) >= 12 {
		aliases = append(aliases, full[:12])
	}
	return aliases
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func trimCommitTitle(s string) string {
	if len(s) <= maxCommitTitleBytes {
		return s
	}
	return s[:maxCommitTitleBytes]
}
