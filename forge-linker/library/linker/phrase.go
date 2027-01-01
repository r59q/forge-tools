package linker

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

// PhraseMatcher matches target titles, aliases, file/folder paths, and code symbols
// using a rune trie with longest-match and word-boundary checks.
// In bare prose, concepts and aliases match freely while code symbols require a
// case-exact unique code-like identifier (or inline code / wikilinks).
type PhraseMatcher struct{}

type phraseEntry struct {
	target        Target
	exactText     string
	caseSensitive bool
	inlineOnly    bool
	proseSymbol   bool
	baseScore     int
}

type trieNode struct {
	children map[rune]*trieNode
	entries  []phraseEntry
}

// Match implements Matcher for catalog phrase, alias, path, and symbol matching.
func (PhraseMatcher) Match(ctx context.Context, input MatchInput) ([]MatchProposal, error) {
	root := buildPhraseTrie(input.Targets)
	if len(root.children) == 0 {
		return nil, nil
	}

	var proposals []MatchProposal
	for _, seg := range input.Segments {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch seg.Kind {
		case SegmentProse:
			proposals = append(proposals, matchProseTrie(root, input.Text, seg)...)
		case SegmentInlineCode:
			if prop, ok := matchInlineCodeTrie(root, input.Text, seg); ok {
				proposals = append(proposals, prop)
			}
		}
	}
	return proposals, nil
}

func buildPhraseTrie(targets []Target) *trieNode {
	root := &trieNode{}
	symbolCounts := countBareSymbols(targets)

	for _, target := range targets {
		addTargetPhrases(root, target, symbolCounts)
	}
	return root
}

func countBareSymbols(targets []Target) map[string]int {
	counts := make(map[string]int)
	for _, target := range targets {
		if target.ID.Kind == contextmap.KindSymbol && target.ID.Ref != "" {
			counts[target.ID.Ref]++
		}
	}
	return counts
}

func addTargetPhrases(root *trieNode, target Target, symbolCounts map[string]int) {
	for _, alias := range target.Aliases {
		trimmed := strings.TrimSpace(alias)
		if trimmed != "" {
			insertTrie(root, trimmed, phraseEntry{
				target:    target,
				exactText: trimmed,
				baseScore: 60,
			})
		}
	}

	switch target.ID.Kind {
	case contextmap.KindConcept:
		if title := strings.TrimSpace(target.Title); title != "" {
			insertTrie(root, title, phraseEntry{
				target:    target,
				exactText: title,
				baseScore: 70,
			})
		}
	case contextmap.KindFile, contextmap.KindFolder:
		if target.ID.Path != "" {
			insertTrie(root, target.ID.Path, phraseEntry{
				target:        target,
				exactText:     target.ID.Path,
				caseSensitive: true,
				baseScore:     75,
			})
		}
	case contextmap.KindRepository:
		if repo := strings.TrimSpace(target.Repository); strings.ContainsRune(repo, '/') {
			insertTrie(root, repo, phraseEntry{
				target:    target,
				exactText: repo,
				baseScore: 70,
			})
		}
	case contextmap.KindSymbol:
		addSymbolPhrase(root, target, symbolCounts)
	case contextmap.KindEvidence:
		if title := strings.TrimSpace(target.Title); title != "" {
			insertTrie(root, title, phraseEntry{
				target:    target,
				exactText: title,
				baseScore: 65,
			})
		}
	}
}

func addSymbolPhrase(root *trieNode, target Target, symbolCounts map[string]int) {
	name := strings.TrimSpace(target.ID.Ref)
	if name == "" {
		return
	}
	// Bare-prose symbol matching stays conservative: case-exact, unique, and code-shaped.
	allowProse := symbolCounts[name] == 1 && looksLikeCodeIdentifier(name)
	insertTrie(root, name, phraseEntry{
		target:        target,
		exactText:     name,
		caseSensitive: allowProse,
		inlineOnly:    !allowProse,
		proseSymbol:   allowProse,
		baseScore:     72,
	})
}

func insertTrie(root *trieNode, term string, entry phraseEntry) {
	node := root
	for _, r := range strings.ToLower(term) {
		if node.children == nil {
			node.children = make(map[rune]*trieNode)
		}
		next := node.children[r]
		if next == nil {
			next = &trieNode{}
			node.children[r] = next
		}
		node = next
	}
	node.entries = append(node.entries, entry)
}

func matchInlineCodeTrie(root *trieNode, text string, seg TextSegment) (MatchProposal, bool) {
	token := text[seg.InnerStart:seg.InnerEnd]
	node := walkTrieExact(root, token)
	if node == nil || len(node.entries) == 0 {
		return MatchProposal{}, false
	}

	candidates := evaluatePhraseEntries(node.entries, token, true)
	if len(candidates) == 0 {
		return MatchProposal{}, false
	}
	return MatchProposal{
		ByteStart:   seg.ByteStart,
		ByteEnd:     seg.ByteEnd,
		DisplayText: token,
		Explicit:    false,
		InlineCode:  true,
		RefKind:     "inline_code",
		RawRef:      token,
		Candidates:  candidates,
	}, true
}

func walkTrieExact(root *trieNode, term string) *trieNode {
	node := root
	for _, r := range strings.ToLower(term) {
		if node.children == nil {
			return nil
		}
		node = node.children[r]
		if node == nil {
			return nil
		}
	}
	return node
}

func matchProseTrie(root *trieNode, text string, seg TextSegment) []MatchProposal {
	var proposals []MatchProposal
	for pos := seg.InnerStart; pos < seg.InnerEnd; {
		if !validPhraseStart(text, pos, seg.InnerStart) {
			_, size := utf8.DecodeRuneInString(text[pos:seg.InnerEnd])
			pos += size
			continue
		}
		bestEnd, bestCandidates := longestTrieMatch(root, text, pos, seg.InnerEnd)
		if bestEnd > pos && len(bestCandidates) > 0 {
			matched := text[pos:bestEnd]
			proposals = append(proposals, MatchProposal{
				ByteStart:   pos,
				ByteEnd:     bestEnd,
				DisplayText: matched,
				Explicit:    false,
				RefKind:     "phrase",
				RawRef:      matched,
				Candidates:  bestCandidates,
			})
			pos = bestEnd
			continue
		}
		_, size := utf8.DecodeRuneInString(text[pos:seg.InnerEnd])
		pos += size
	}
	return proposals
}

func longestTrieMatch(root *trieNode, text string, start, segEnd int) (int, []ScoredCandidate) {
	node := root
	bestEnd := start
	var bestCandidates []ScoredCandidate

	for cur := start; cur < segEnd; {
		r, size := utf8.DecodeRuneInString(text[cur:segEnd])
		if node.children == nil {
			break
		}
		next := node.children[unicode.ToLower(r)]
		if next == nil {
			break
		}
		node = next
		cur += size
		if len(node.entries) == 0 || !validPhraseEnd(text, cur, segEnd) {
			continue
		}
		matched := text[start:cur]
		candidates := evaluatePhraseEntries(node.entries, matched, false)
		if len(candidates) > 0 {
			bestEnd = cur
			bestCandidates = candidates
		}
	}
	return bestEnd, bestCandidates
}

func evaluatePhraseEntries(entries []phraseEntry, matched string, inlineCode bool) []ScoredCandidate {
	var out []ScoredCandidate
	for _, entry := range entries {
		if entry.inlineOnly && !inlineCode {
			continue
		}
		exact := entry.exactText == matched
		if entry.caseSensitive && !exact && !inlineCode {
			continue
		}
		score := entry.baseScore
		if exact {
			score += 5
		}
		if inlineCode && entry.target.ID.Kind == contextmap.KindSymbol {
			score += 10
		}
		out = append(out, ScoredCandidate{Target: entry.target, Score: score})
	}
	return out
}

func validPhraseStart(text string, pos, segStart int) bool {
	if pos <= segStart {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[segStart:pos])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

func validPhraseEnd(text string, pos, segEnd int) bool {
	if pos >= segEnd {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[pos:segEnd])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

// looksLikeCodeIdentifier distinguishes CamelCase, snake_case, and qualified
// symbols (e.g., DiscoverConcepts, Store.Open, parse_uri) from ordinary words.
func looksLikeCodeIdentifier(name string) bool {
	if strings.ContainsAny(name, "_.:") {
		return true
	}
	hasUpper, hasLower := false, false
	for i, r := range name {
		if unicode.IsUpper(r) {
			if i > 0 {
				return true
			}
			hasUpper = true
		} else if unicode.IsLower(r) {
			hasLower = true
		}
	}
	// Accept acronym-like uppercase identifiers (e.g., "HTTP", "URI") of length >= 3,
	// but reject ordinary capitalized English words like "Billing" or lowercase words like "open".
	return hasUpper && !hasLower && len(name) >= 3
}
