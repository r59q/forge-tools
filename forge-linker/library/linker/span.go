package linker

import (
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type lineIndex struct {
	text       string
	lineStarts []int
}

func buildLineIndex(text string) lineIndex {
	starts := []int{0}
	for i := range len(text) {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return lineIndex{text: text, lineStarts: starts}
}

func (idx lineIndex) span(byteStart, byteEnd int) Span {
	startLine, startCol := idx.position(byteStart)
	endLine, endCol := idx.position(byteEnd)
	return Span{
		ByteStart:   byteStart,
		ByteEnd:     byteEnd,
		StartLine:   startLine,
		StartColumn: startCol,
		EndLine:     endLine,
		EndColumn:   endCol,
	}
}

func (idx lineIndex) position(offset int) (int, int) {
	lineIdx := sort.Search(len(idx.lineStarts), func(i int) bool {
		return idx.lineStarts[i] > offset
	}) - 1
	if lineIdx < 0 {
		lineIdx = 0
	}
	col := 0
	for _, r := range idx.text[idx.lineStarts[lineIdx]:offset] {
		if r > 0xFFFF {
			col += 2
		} else {
			col++
		}
	}
	return lineIdx + 1, col
}

func (idx lineIndex) excerpt(byteStart, byteEnd, maxBytes int) string {
	if maxBytes <= 0 || len(idx.text) == 0 {
		return ""
	}
	lineIdx := sort.Search(len(idx.lineStarts), func(i int) bool {
		return idx.lineStarts[i] > byteStart
	}) - 1
	if lineIdx < 0 {
		lineIdx = 0
	}

	lineStart := idx.lineStarts[lineIdx]
	lineEnd := len(idx.text)
	if lineIdx+1 < len(idx.lineStarts) {
		lineEnd = idx.lineStarts[lineIdx+1] - 1
	}
	if lineEnd > lineStart && idx.text[lineEnd-1] == '\r' {
		lineEnd--
	}

	rawLine := strings.TrimSpace(idx.text[lineStart:lineEnd])
	if rawLine == "" {
		rawLine = strings.TrimSpace(idx.text[byteStart:byteEnd])
	}
	clean := collapseLineSpaces(rawLine)
	if len(clean) <= maxBytes {
		return clean
	}

	return trimExcerptCentered(idx.text, byteStart, byteEnd, lineStart, lineEnd, maxBytes)
}

func collapseLineSpaces(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, value)
}

func trimExcerptCentered(text string, byteStart, byteEnd, lineStart, lineEnd, maxBytes int) string {
	const ellipsis = "…"
	if maxBytes <= len(ellipsis)*2 {
		return truncateUTF8(collapseLineSpaces(text[byteStart:byteEnd]), maxBytes)
	}

	budget := maxBytes - len(ellipsis)*2
	matchLen := byteEnd - byteStart
	leftContext := max((budget-matchLen)/2, 0)
	winStart := max(byteStart-leftContext, lineStart)
	winEnd := min(winStart+budget, lineEnd)
	if winEnd-winStart < budget && winStart > lineStart {
		winStart = max(winEnd-budget, lineStart)
	}
	winStart = alignRuneStart(text, winStart, lineEnd)
	winEnd = alignRuneEnd(text, winEnd, winStart)

	var out strings.Builder
	if winStart > lineStart {
		out.WriteString(ellipsis)
	}
	out.WriteString(collapseLineSpaces(text[winStart:winEnd]))
	if winEnd < lineEnd {
		out.WriteString(ellipsis)
	}
	return truncateUTF8(out.String(), maxBytes)
}

func alignRuneStart(text string, pos, limit int) int {
	for pos < limit && !utf8.RuneStart(text[pos]) {
		pos++
	}
	return pos
}

func alignRuneEnd(text string, pos, floor int) int {
	for pos > floor && !utf8.RuneStart(text[pos]) {
		pos--
	}
	return pos
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := alignRuneEnd(value, maxBytes, 0)
	return value[:cut]
}

// Keep utf16 import intention clear for UTF-16 column accounting.
var _ = utf16.RuneLen
