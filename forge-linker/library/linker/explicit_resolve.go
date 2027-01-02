package linker

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

func (idx explicitIndex) resolveWikilinkTarget(raw string) []ScoredCandidate {
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, contextmap.URIScheme+"://") {
		return wrapScored(idx.byURI[raw], 100)
	}
	if filePath, lines, ok := parsePathWithLines(raw); ok {
		return idx.resolveFileLines(filePath, lines)
	}
	if pipeID, ok := parseStandalonePipelineRef(raw); ok {
		return wrapScored(idx.byPipeline[pipeID], 100)
	}
	if repoPath, sigil, num, ok := parseStandaloneIssueRef(raw); ok {
		return idx.resolveIssueOrChange(repoPath, sigil, num)
	}

	if exact := idx.byNameEx[raw]; len(exact) > 0 {
		return wrapScored(exact, 90)
	}
	low := strings.ToLower(raw)
	if concepts := idx.byConcept[low]; len(concepts) > 0 {
		return wrapScored(concepts, 85)
	}
	if fold := idx.byNameLow[low]; len(fold) > 0 {
		return wrapScored(fold, 80)
	}
	return nil
}

func (idx explicitIndex) resolveIssueOrChange(repoFilter string, sigil byte, number string) []ScoredCandidate {
	raw := idx.byNumber[number]
	if len(raw) == 0 {
		return nil
	}

	var filtered []Target
	for _, target := range raw {
		if repoFilter != "" && !matchesRepoFilter(target, repoFilter) {
			continue
		}
		if sigil == '!' && target.ID.Kind != contextmap.KindChange {
			continue
		}
		if sigil == '#' && target.ID.Kind == contextmap.KindChange && strings.EqualFold(target.Forge, "gitlab") {
			continue
		}
		filtered = append(filtered, target)
	}

	if sigil == '#' {
		filtered = dedupeGitHubForgejoIssuePR(filtered)
	}
	return wrapScored(filtered, 100)
}

// dedupeGitHubForgejoIssuePR drops duplicate KindIssue entries when the same repository
// also has a non-GitLab KindChange with the same number (GitHub/Forgejo PRs share issue numbers).
func dedupeGitHubForgejoIssuePR(candidates []Target) []Target {
	hasPR := make(map[string]bool)
	for _, target := range candidates {
		if target.ID.Kind == contextmap.KindChange && !strings.EqualFold(target.Forge, "gitlab") {
			hasPR[target.ID.Repository] = true
		}
	}
	if len(hasPR) == 0 {
		return candidates
	}
	deduped := make([]Target, 0, len(candidates))
	for _, target := range candidates {
		if target.ID.Kind == contextmap.KindIssue && hasPR[target.ID.Repository] {
			continue
		}
		deduped = append(deduped, target)
	}
	return deduped
}

func (idx explicitIndex) resolveFileLines(filePath string, lines contextmap.LineRange) []ScoredCandidate {
	key := fmt.Sprintf("%s:%d-%d", filePath, lines.Start, lines.End)
	if exact := idx.byRange[key]; len(exact) > 0 {
		return wrapScored(exact, 100)
	}

	files := idx.byFile[filePath]
	if len(files) == 0 {
		return nil
	}
	derived := make([]Target, 0, len(files))
	for _, fileTarget := range files {
		lineTarget := fileTarget
		lineTarget.ID = contextmap.NodeID{
			Kind:       contextmap.KindLineRange,
			Repository: fileTarget.ID.Repository,
			Path:       fileTarget.ID.Path,
			Lines:      lines,
		}
		if lineTarget.WebURL != "" && !strings.Contains(lineTarget.WebURL, "#") {
			if lines.Start == lines.End {
				lineTarget.WebURL = fmt.Sprintf("%s#L%d", lineTarget.WebURL, lines.Start)
			} else {
				lineTarget.WebURL = fmt.Sprintf("%s#L%d-L%d", lineTarget.WebURL, lines.Start, lines.End)
			}
		}
		derived = append(derived, lineTarget)
	}
	return wrapScored(derived, 95)
}

func (idx explicitIndex) resolveCommit(sha string) []ScoredCandidate {
	var exact []ScoredCandidate
	var prefix []ScoredCandidate
	for _, target := range idx.commits {
		if target.ID.Ref == sha {
			exact = append(exact, ScoredCandidate{Target: target, Score: 100})
		} else if strings.HasPrefix(target.ID.Ref, sha) {
			prefix = append(prefix, ScoredCandidate{Target: target, Score: 90})
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefix
}

func parseStandalonePipelineRef(raw string) (string, bool) {
	id, end, ok := matchPipelineRefAt(raw, 0, len(raw))
	return id, ok && end == len(raw)
}

func matchPipelineRefAt(text string, pos, segEnd int) (string, int, bool) {
	rest := text[pos:segEnd]
	prefixLen := 0
	switch {
	case len(rest) >= 8 && strings.EqualFold(rest[:8], "pipeline"):
		prefixLen = 8
	case len(rest) >= 3 && strings.EqualFold(rest[:3], "run"):
		prefixLen = 3
	default:
		return "", pos, false
	}
	cur := pos + prefixLen
	if cur >= segEnd {
		return "", pos, false
	}
	switch text[cur] {
	case ' ':
		cur++
		if cur >= segEnd || text[cur] != '#' {
			return "", pos, false
		}
		cur++
	case ':', '#':
		cur++
	default:
		return "", pos, false
	}
	numStart := cur
	for cur < segEnd && text[cur] >= '0' && text[cur] <= '9' {
		cur++
	}
	if cur == numStart || text[numStart] == '0' || !validWordEnd(text, cur, segEnd) {
		return "", pos, false
	}
	return text[numStart:cur], cur, true
}

func parseStandaloneIssueRef(raw string) (string, byte, string, bool) {
	sigilIdx := strings.IndexAny(raw, "#!")
	if sigilIdx < 0 || sigilIdx+1 >= len(raw) {
		return "", 0, "", false
	}
	repoPath := raw[:sigilIdx]
	if repoPath != "" && !validRepoPath(repoPath) {
		return "", 0, "", false
	}
	num := raw[sigilIdx+1:]
	if len(num) == 0 || num[0] == '0' {
		return "", 0, "", false
	}
	for i := range len(num) {
		if num[i] < '0' || num[i] > '9' {
			return "", 0, "", false
		}
	}
	return repoPath, raw[sigilIdx], num, true
}

func parsePathWithLines(token string) (string, contextmap.LineRange, bool) {
	if filePath, frag, ok := strings.Cut(token, "#L"); ok {
		lines, valid := parseLineSpec(frag, "-L")
		if valid && looksLikeFilePath(filePath) {
			return filePath, lines, true
		}
	}
	if idx := strings.LastIndexByte(token, ':'); idx > 0 {
		filePath := token[:idx]
		lines, valid := parseLineSpec(token[idx+1:], "-")
		if valid && looksLikeFilePath(filePath) {
			return filePath, lines, true
		}
	}
	return "", contextmap.LineRange{}, false
}

func parseLineSpec(spec, sep string) (contextmap.LineRange, bool) {
	startStr, endStr, hasRange := strings.Cut(spec, sep)
	start, ok := parsePositiveNumber(startStr)
	if !ok {
		return contextmap.LineRange{}, false
	}
	if !hasRange {
		return contextmap.LineRange{Start: start, End: start}, true
	}
	end, ok := parsePositiveNumber(endStr)
	if !ok || end < start {
		return contextmap.LineRange{}, false
	}
	return contextmap.LineRange{Start: start, End: end}, true
}

func parsePositiveNumber(raw string) (int, bool) {
	if len(raw) == 0 || len(raw) > 9 || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1
}

func looksLikeFilePath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.Contains(value, "..") || strings.Contains(value, "//") {
		return false
	}
	return strings.ContainsRune(value, '/') || strings.ContainsRune(value, '.')
}

func isCommitToken(value string) bool {
	if len(value) < 7 || len(value) > 64 {
		return false
	}
	for i := range len(value) {
		if !isLowerHexByte(value[i]) {
			return false
		}
	}
	return true
}

func isExplicitCommitSHA(value string) bool {
	if len(value) == 40 || len(value) == 64 {
		return isCommitToken(value)
	}
	if !isCommitToken(value) {
		return false
	}
	hasDigit, hasAlpha := false, false
	for i := range len(value) {
		if value[i] >= '0' && value[i] <= '9' {
			hasDigit = true
		} else {
			hasAlpha = true
		}
	}
	return hasDigit && hasAlpha
}

func matchesRepoFilter(target Target, repoFilter string) bool {
	if target.Repository != "" && strings.EqualFold(target.Repository, repoFilter) {
		return true
	}
	if strings.EqualFold(target.ID.Repository, repoFilter) {
		return true
	}
	return strings.HasSuffix(strings.ToLower(target.ID.Repository), "/"+strings.ToLower(repoFilter))
}

func issueRefKind(sigil byte) string {
	if sigil == '!' {
		return "change"
	}
	return "issue_or_change"
}

func wrapScored(targets []Target, score int) []ScoredCandidate {
	out := make([]ScoredCandidate, len(targets))
	for i, target := range targets {
		out[i] = ScoredCandidate{Target: target, Score: score}
	}
	return out
}

func validIssueSigilBoundary(text string, pos, segStart int) bool {
	if pos <= segStart {
		return true
	}
	prev := text[pos-1]
	return !isIdentifierByte(prev) && prev != '/' && prev != '#' && prev != '&' && prev != '!'
}

func validWordStart(text string, pos, segStart int) bool {
	if pos <= segStart {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[segStart:pos])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '/' && r != '.'
}

func validWordEnd(text string, pos, segEnd int) bool {
	if pos >= segEnd {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[pos:segEnd])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

func isTokenStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isRepoPathByte(b byte) bool {
	return isTokenStartByte(b) || b == '-' || b == '_' || b == '.' || b == '/'
}

func validRepoPath(value string) bool {
	if !strings.ContainsRune(value, '/') || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
		return false
	}
	return !strings.Contains(value, "//") && !strings.Contains(value, "..")
}

func isFileRefTokenByte(b byte) bool {
	return isRepoPathByte(b) || b == ':' || b == '#'
}

func isLowerHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')
}
