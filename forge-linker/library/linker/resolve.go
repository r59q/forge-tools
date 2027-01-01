package linker

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

func filterTargetsByScope(targets []Target, scope Scope) []Target {
	if len(scope.Connections) == 0 && len(scope.Repositories) == 0 && len(scope.Kinds) == 0 {
		return targets
	}
	filtered := make([]Target, 0, len(targets))
	for _, target := range targets {
		if !matchesTargetFilter(target, TargetFilter{
			Connections:  scope.Connections,
			Repositories: scope.Repositories,
			Kinds:        scope.Kinds,
		}) {
			continue
		}
		filtered = append(filtered, target)
	}
	return filtered
}

func matchesTargetFilter(target Target, filter TargetFilter) bool {
	if filter.Source != "" && target.Source != filter.Source {
		return false
	}
	if len(filter.Kinds) > 0 && !slices.Contains(filter.Kinds, target.ID.Kind) {
		return false
	}
	if len(filter.Connections) > 0 && !slices.Contains(filter.Connections, target.Connection) {
		return false
	}
	if len(filter.Repositories) > 0 && !matchesAnyRepository(target, filter.Repositories) {
		return false
	}
	return true
}

func matchesAnyRepository(target Target, repos []string) bool {
	for _, repo := range repos {
		if matchesRepoFilter(target, repo) {
			return true
		}
	}
	return false
}

func sortTargetsCanonical(targets []Target) []Target {
	cloned := make([]Target, len(targets))
	for i, target := range targets {
		cloned[i] = cloneTarget(target)
	}
	slices.SortFunc(cloned, func(a, b Target) int {
		uriA, _ := a.ID.URI()
		uriB, _ := b.ID.URI()
		return cmp.Compare(uriA, uriB)
	})
	return cloned
}

func cloneTarget(target Target) Target {
	cloned := target
	cloned.Aliases = slices.Clone(target.Aliases)
	cloned.Metadata = maps.Clone(target.Metadata)
	return cloned
}

type evaluatedProposal struct {
	proposal   MatchProposal
	status     AnnotationStatus
	resolved   *ResolvedTarget
	candidates []ResolvedTarget
}

func resolveProposals(
	req Request,
	proposals []MatchProposal,
	lineIdx lineIndex,
	limits Limits,
) ([]Annotation, []UnresolvedRef, bool, error) {
	selected := selectNonOverlapping(proposals)

	var annotations []Annotation
	var unresolved []UnresolvedRef
	seenTargets := make(map[contextmap.NodeID]bool)
	emittedResolved := 0
	truncated := false

	for _, prop := range selected {
		eval, err := evaluateProposal(prop, req, limits)
		if err != nil {
			return nil, nil, false, err
		}
		if eval.resolved == nil && len(eval.candidates) == 0 {
			if prop.Explicit {
				unresolved = append(unresolved, UnresolvedRef{
					Span:        lineIdx.span(prop.ByteStart, prop.ByteEnd),
					MatchedText: req.Text[prop.ByteStart:prop.ByteEnd],
					RefKind:     prop.RefKind,
					RawRef:      prop.RawRef,
				})
			}
			continue
		}

		if eval.status == StatusResolved {
			if !shouldEmitOccurrence(req.OccurrencePolicy, prop.Explicit, seenTargets[eval.resolved.ID]) {
				continue
			}
			if emittedResolved >= limits.MaxEmittedLinks {
				truncated = true
				continue
			}
			seenTargets[eval.resolved.ID] = true
			emittedResolved++
		}

		annotations = append(annotations, Annotation{
			Span:        lineIdx.span(prop.ByteStart, prop.ByteEnd),
			MatchedText: req.Text[prop.ByteStart:prop.ByteEnd],
			DisplayText: displayTextFor(req.Text, prop),
			Status:      eval.status,
			Explicit:    prop.Explicit,
			InlineCode:  prop.InlineCode,
			RefKind:     prop.RefKind,
			Target:      eval.resolved,
			Candidates:  eval.candidates,
			Excerpt:     lineIdx.excerpt(prop.ByteStart, prop.ByteEnd, limits.MaxExcerptBytes),
		})
	}
	return annotations, unresolved, truncated, nil
}

func selectNonOverlapping(proposals []MatchProposal) []MatchProposal {
	if len(proposals) <= 1 {
		return slices.Clone(proposals)
	}
	ordered := slices.Clone(proposals)
	slices.SortFunc(ordered, func(a, b MatchProposal) int {
		// Explicit beats implicit, longer span beats shorter, earlier start wins ties.
		if a.Explicit != b.Explicit {
			if a.Explicit {
				return -1
			}
			return 1
		}
		lenA, lenB := a.ByteEnd-a.ByteStart, b.ByteEnd-b.ByteStart
		if lenA != lenB {
			return cmp.Compare(lenB, lenA)
		}
		return cmp.Compare(a.ByteStart, b.ByteStart)
	})

	chosen := make([]MatchProposal, 0, len(ordered))
	for _, prop := range ordered {
		if prop.ByteStart < 0 || prop.ByteEnd <= prop.ByteStart {
			continue
		}
		if overlapsAny(chosen, prop) {
			continue
		}
		chosen = append(chosen, prop)
	}
	slices.SortFunc(chosen, func(a, b MatchProposal) int {
		return cmp.Compare(a.ByteStart, b.ByteStart)
	})
	return chosen
}

func overlapsAny(chosen []MatchProposal, prop MatchProposal) bool {
	for _, existing := range chosen {
		if prop.ByteStart < existing.ByteEnd && existing.ByteStart < prop.ByteEnd {
			return true
		}
	}
	return false
}

type rankedCandidate struct {
	target Target
	uri    string
	score  int
}

func evaluateProposal(prop MatchProposal, req Request, limits Limits) (evaluatedProposal, error) {
	ranked := rankCandidates(prop.Candidates, req.Scope)
	if len(ranked) == 0 {
		return evaluatedProposal{proposal: prop}, nil
	}

	if len(ranked) == 1 || ranked[0].score > ranked[1].score {
		resolved, err := buildResolvedTarget(ranked[0].target, ranked[0].uri, req)
		if err != nil {
			return evaluatedProposal{}, err
		}
		return evaluatedProposal{
			proposal: prop,
			status:   StatusResolved,
			resolved: &resolved,
		}, nil
	}

	capCount := min(len(ranked), limits.MaxCandidatesPerAnnotation)
	candidates := make([]ResolvedTarget, 0, capCount)
	for _, item := range ranked[:capCount] {
		resolved, err := buildResolvedTarget(item.target, item.uri, req)
		if err != nil {
			return evaluatedProposal{}, err
		}
		candidates = append(candidates, resolved)
	}
	return evaluatedProposal{
		proposal:   prop,
		status:     StatusAmbiguous,
		candidates: candidates,
	}, nil
}

func rankCandidates(raw []ScoredCandidate, scope Scope) []rankedCandidate {
	bestByURI := make(map[string]rankedCandidate, len(raw))
	for _, item := range raw {
		uri, err := item.Target.ID.URI()
		if err != nil {
			continue
		}
		total := item.Score + scopeTieBreakBonus(item.Target, scope)
		if prev, exists := bestByURI[uri]; !exists || total > prev.score {
			bestByURI[uri] = rankedCandidate{target: item.Target, uri: uri, score: total}
		}
	}
	ranked := make([]rankedCandidate, 0, len(bestByURI))
	for _, item := range bestByURI {
		ranked = append(ranked, item)
	}
	slices.SortFunc(ranked, func(a, b rankedCandidate) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.uri, b.uri)
	})
	return ranked
}

func scopeTieBreakBonus(target Target, scope Scope) int {
	bonus := 0
	if scope.PrimaryCheckout != "" && target.Checkout == scope.PrimaryCheckout {
		bonus += 20
	}
	if scope.PrimaryRepository != "" && matchesRepoFilter(target, scope.PrimaryRepository) {
		bonus += 10
	}
	return bonus
}

func shouldEmitOccurrence(policy OccurrencePolicy, explicit, alreadySeen bool) bool {
	if !alreadySeen {
		return true
	}
	switch policy {
	case OccurrenceAll:
		return true
	case OccurrenceFirst:
		return false
	default:
		return explicit
	}
}

func displayTextFor(text string, prop MatchProposal) string {
	if strings.TrimSpace(prop.DisplayText) != "" {
		return prop.DisplayText
	}
	return text[prop.ByteStart:prop.ByteEnd]
}
