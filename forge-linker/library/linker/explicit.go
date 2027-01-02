package linker

import (
	"context"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

// ExplicitMatcher parses explicit forge references: #42, !12, owner/repo#42,
// owner/repo!12, [[wikilinks]], file:line / file#L10-L20, and commit SHAs.
type ExplicitMatcher struct{}

// Match implements Matcher for deterministic explicit reference syntax.
func (ExplicitMatcher) Match(ctx context.Context, input MatchInput) ([]MatchProposal, error) {
	idx := buildExplicitIndex(input.Targets)
	var proposals []MatchProposal

	for _, seg := range input.Segments {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch seg.Kind {
		case SegmentWikilink:
			proposals = append(proposals, idx.matchWikilink(input.Text, seg))
		case SegmentInlineCode:
			if prop, ok := idx.matchInlineCodeExplicit(input.Text, seg); ok {
				proposals = append(proposals, prop)
			}
		case SegmentProse:
			proposals = append(proposals, idx.matchProseExplicit(input.Text, seg)...)
		}
	}
	return proposals, nil
}

type explicitIndex struct {
	targets    []Target
	byURI      map[string][]Target
	byNumber   map[string][]Target
	byPipeline map[string][]Target
	byFile     map[string][]Target
	byRange    map[string][]Target
	commits    []Target
	byConcept  map[string][]Target
	byNameLow  map[string][]Target
	byNameEx   map[string][]Target
}

func buildExplicitIndex(targets []Target) explicitIndex {
	idx := explicitIndex{
		targets:    targets,
		byURI:      make(map[string][]Target, len(targets)),
		byNumber:   make(map[string][]Target),
		byPipeline: make(map[string][]Target),
		byFile:     make(map[string][]Target),
		byRange:    make(map[string][]Target),
		byConcept:  make(map[string][]Target),
		byNameLow:  make(map[string][]Target),
		byNameEx:   make(map[string][]Target),
	}
	for _, target := range targets {
		if uri, err := target.ID.URI(); err == nil {
			idx.byURI[uri] = append(idx.byURI[uri], target)
		}
		indexTargetByKind(&idx, target)
		indexTargetNames(&idx, target)
	}
	return idx
}

func indexTargetByKind(idx *explicitIndex, target Target) {
	switch target.ID.Kind {
	case contextmap.KindIssue, contextmap.KindChange:
		idx.byNumber[target.ID.Ref] = append(idx.byNumber[target.ID.Ref], target)
	case contextmap.KindPipeline:
		idx.byPipeline[target.ID.Ref] = append(idx.byPipeline[target.ID.Ref], target)
	case contextmap.KindFile:
		idx.byFile[target.ID.Path] = append(idx.byFile[target.ID.Path], target)
	case contextmap.KindLineRange:
		key := fmt.Sprintf("%s:%d-%d", target.ID.Path, target.ID.Lines.Start, target.ID.Lines.End)
		idx.byRange[key] = append(idx.byRange[key], target)
	case contextmap.KindCommit:
		idx.commits = append(idx.commits, target)
	case contextmap.KindConcept:
		low := strings.ToLower(target.ID.Concept)
		idx.byConcept[low] = append(idx.byConcept[low], target)
	}
}

func indexTargetNames(idx *explicitIndex, target Target) {
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		idx.byNameEx[trimmed] = append(idx.byNameEx[trimmed], target)
		low := strings.ToLower(trimmed)
		idx.byNameLow[low] = append(idx.byNameLow[low], target)
	}
	add(target.Title)
	for _, alias := range target.Aliases {
		add(alias)
	}
	if target.ID.Path != "" {
		add(target.ID.Path)
	}
	if target.ID.Ref != "" {
		add(target.ID.Ref)
	}
	if target.ID.Concept != "" {
		add(target.ID.Concept)
	}
}

func (idx explicitIndex) matchWikilink(text string, seg TextSegment) MatchProposal {
	rawInner := text[seg.InnerStart:seg.InnerEnd]
	rawTarget, label, hasLabel := strings.Cut(rawInner, "|")
	rawTarget = strings.TrimSpace(rawTarget)
	display := rawTarget
	if hasLabel && strings.TrimSpace(label) != "" {
		display = strings.TrimSpace(label)
	}

	return MatchProposal{
		ByteStart:   seg.ByteStart,
		ByteEnd:     seg.ByteEnd,
		DisplayText: display,
		Explicit:    true,
		RefKind:     "wikilink",
		RawRef:      rawTarget,
		Candidates:  idx.resolveWikilinkTarget(rawTarget),
	}
}

func (idx explicitIndex) matchInlineCodeExplicit(text string, seg TextSegment) (MatchProposal, bool) {
	token := text[seg.InnerStart:seg.InnerEnd]
	if pipeID, ok := parseStandalonePipelineRef(token); ok {
		return MatchProposal{
			ByteStart:   seg.ByteStart,
			ByteEnd:     seg.ByteEnd,
			DisplayText: token,
			Explicit:    true,
			InlineCode:  true,
			RefKind:     "pipeline",
			RawRef:      pipeID,
			Candidates:  wrapScored(idx.byPipeline[pipeID], 100),
		}, true
	}
	if repoPath, sigil, num, ok := parseStandaloneIssueRef(token); ok {
		return MatchProposal{
			ByteStart:   seg.ByteStart,
			ByteEnd:     seg.ByteEnd,
			DisplayText: token,
			Explicit:    true,
			InlineCode:  true,
			RefKind:     issueRefKind(sigil),
			RawRef:      token,
			Candidates:  idx.resolveIssueOrChange(repoPath, sigil, num),
		}, true
	}
	if filePath, lines, ok := parsePathWithLines(token); ok {
		return MatchProposal{
			ByteStart:   seg.ByteStart,
			ByteEnd:     seg.ByteEnd,
			DisplayText: token,
			Explicit:    true,
			InlineCode:  true,
			RefKind:     "file_line",
			RawRef:      token,
			Candidates:  idx.resolveFileLines(filePath, lines),
		}, true
	}
	if isCommitToken(token) {
		candidates := idx.resolveCommit(token)
		if len(candidates) > 0 || isExplicitCommitSHA(token) {
			return MatchProposal{
				ByteStart:   seg.ByteStart,
				ByteEnd:     seg.ByteEnd,
				DisplayText: token,
				Explicit:    true,
				InlineCode:  true,
				RefKind:     "commit",
				RawRef:      token,
				Candidates:  candidates,
			}, true
		}
	}
	return MatchProposal{}, false
}

func (idx explicitIndex) matchProseExplicit(text string, seg TextSegment) []MatchProposal {
	var proposals []MatchProposal
	for i := seg.InnerStart; i < seg.InnerEnd; {
		if prop, next, ok := idx.scanProseRefAt(text, i, seg.InnerStart, seg.InnerEnd); ok {
			proposals = append(proposals, prop)
			i = next
			continue
		}
		i++
	}
	return proposals
}

func (idx explicitIndex) scanProseRefAt(text string, pos, segStart, segEnd int) (MatchProposal, int, bool) {
	ch := text[pos]
	if (ch == '#' || ch == '!') && validIssueSigilBoundary(text, pos, segStart) {
		if prop, end, ok := idx.scanLocalIssueRef(text, pos, segEnd); ok {
			return prop, end, true
		}
	}
	if !isTokenStartByte(ch) || !validWordStart(text, pos, segStart) {
		return MatchProposal{}, pos, false
	}
	if prop, end, ok := idx.scanPipelineRef(text, pos, segEnd); ok {
		return prop, end, true
	}
	if prop, end, ok := idx.scanCrossRepoRef(text, pos, segEnd); ok {
		return prop, end, true
	}
	if prop, end, ok := idx.scanFileLineRef(text, pos, segEnd); ok {
		return prop, end, true
	}
	if prop, end, ok := idx.scanCommitRef(text, pos, segStart, segEnd); ok {
		return prop, end, true
	}
	return MatchProposal{}, pos, false
}

func (idx explicitIndex) scanPipelineRef(text string, pos, segEnd int) (MatchProposal, int, bool) {
	pipeID, end, ok := matchPipelineRefAt(text, pos, segEnd)
	if !ok {
		return MatchProposal{}, pos, false
	}
	return MatchProposal{
		ByteStart:   pos,
		ByteEnd:     end,
		DisplayText: text[pos:end],
		Explicit:    true,
		RefKind:     "pipeline",
		RawRef:      pipeID,
		Candidates:  wrapScored(idx.byPipeline[pipeID], 100),
	}, end, true
}

func (idx explicitIndex) scanLocalIssueRef(text string, pos, segEnd int) (MatchProposal, int, bool) {
	sigil := text[pos]
	numStart := pos + 1
	numEnd := numStart
	for numEnd < segEnd && text[numEnd] >= '0' && text[numEnd] <= '9' {
		numEnd++
	}
	if numEnd == numStart || !validWordEnd(text, numEnd, segEnd) || text[numStart] == '0' {
		return MatchProposal{}, pos, false
	}
	raw := text[pos:numEnd]
	return MatchProposal{
		ByteStart:   pos,
		ByteEnd:     numEnd,
		DisplayText: raw,
		Explicit:    true,
		RefKind:     issueRefKind(sigil),
		RawRef:      raw,
		Candidates:  idx.resolveIssueOrChange("", sigil, text[numStart:numEnd]),
	}, numEnd, true
}

func (idx explicitIndex) scanCrossRepoRef(text string, pos, segEnd int) (MatchProposal, int, bool) {
	end := pos
	hasSlash := false
	for end < segEnd && isRepoPathByte(text[end]) {
		if text[end] == '/' {
			hasSlash = true
		}
		end++
	}
	if !hasSlash || end >= segEnd || (text[end] != '#' && text[end] != '!') {
		return MatchProposal{}, pos, false
	}
	repoPath := text[pos:end]
	if !validRepoPath(repoPath) {
		return MatchProposal{}, pos, false
	}
	sigil := text[end]
	numStart := end + 1
	numEnd := numStart
	for numEnd < segEnd && text[numEnd] >= '0' && text[numEnd] <= '9' {
		numEnd++
	}
	if numEnd == numStart || text[numStart] == '0' || !validWordEnd(text, numEnd, segEnd) {
		return MatchProposal{}, pos, false
	}
	raw := text[pos:numEnd]
	return MatchProposal{
		ByteStart:   pos,
		ByteEnd:     numEnd,
		DisplayText: raw,
		Explicit:    true,
		RefKind:     issueRefKind(sigil),
		RawRef:      raw,
		Candidates:  idx.resolveIssueOrChange(repoPath, sigil, text[numStart:numEnd]),
	}, numEnd, true
}

func (idx explicitIndex) scanFileLineRef(text string, pos, segEnd int) (MatchProposal, int, bool) {
	end := pos
	for end < segEnd && isFileRefTokenByte(text[end]) {
		end++
	}
	for end > pos && strings.ContainsRune(".,;:", rune(text[end-1])) {
		end--
	}
	token := text[pos:end]
	filePath, lines, ok := parsePathWithLines(token)
	if !ok || !validWordEnd(text, end, segEnd) {
		return MatchProposal{}, pos, false
	}
	return MatchProposal{
		ByteStart:   pos,
		ByteEnd:     end,
		DisplayText: token,
		Explicit:    true,
		RefKind:     "file_line",
		RawRef:      token,
		Candidates:  idx.resolveFileLines(filePath, lines),
	}, end, true
}

func (idx explicitIndex) scanCommitRef(text string, pos, segStart, segEnd int) (MatchProposal, int, bool) {
	if pos > segStart && (text[pos-1] == '-' || text[pos-1] == '#') {
		return MatchProposal{}, pos, false
	}
	end := pos
	for end < segEnd && isLowerHexByte(text[end]) {
		end++
	}
	if end < segEnd && (isIdentifierByte(text[end]) || text[end] == '-') {
		return MatchProposal{}, pos, false
	}
	token := text[pos:end]
	if !isCommitToken(token) {
		return MatchProposal{}, pos, false
	}
	candidates := idx.resolveCommit(token)
	if len(candidates) == 0 && !isExplicitCommitSHA(token) {
		return MatchProposal{}, pos, false
	}
	return MatchProposal{
		ByteStart:   pos,
		ByteEnd:     end,
		DisplayText: token,
		Explicit:    true,
		RefKind:     "commit",
		RawRef:      token,
		Candidates:  candidates,
	}, end, true
}
