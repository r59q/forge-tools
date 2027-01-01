package linker

import (
	"strings"
	"unicode"
)

func scanSegments(text string, mode InputMode, wrapInlineCode bool) []TextSegment {
	if mode == InputPlain {
		return scanPlainSegments(text)
	}
	return scanMarkdownSegments(text, wrapInlineCode)
}

func scanPlainSegments(text string) []TextSegment {
	var segments []TextSegment
	proseStart := 0
	for i := 0; i < len(text); {
		if end, ok := matchWikilink(text, i); ok {
			segments = appendProse(segments, proseStart, i)
			segments = append(segments, TextSegment{
				Kind: SegmentWikilink, ByteStart: i, ByteEnd: end,
				InnerStart: i + 2, InnerEnd: end - 2,
			})
			i = end
			proseStart = i
			continue
		}
		i++
	}
	return appendProse(segments, proseStart, len(text))
}

func scanMarkdownSegments(text string, wrapInlineCode bool) []TextSegment {
	var segments []TextSegment
	proseStart := 0
	atLineStart := true

	for i := 0; i < len(text); {
		if atLineStart {
			if end, ok := matchFencedCodeBlock(text, i); ok {
				segments = appendProse(segments, proseStart, i)
				i = end
				proseStart = i
				atLineStart = true
				continue
			}
			if end, ok := matchReferenceLinkDef(text, i); ok {
				segments = appendProse(segments, proseStart, i)
				i = end
				proseStart = i
				atLineStart = true
				continue
			}
		}

		ch := text[i]
		if ch == '\n' {
			atLineStart = true
			i++
			continue
		}
		atLineStart = false

		if ch == '\\' && i+1 < len(text) {
			i += 2
			continue
		}
		if next, handled := scanMarkdownConstruct(text, i, wrapInlineCode, &segments, &proseStart); handled {
			atLineStart = next > 0 && text[next-1] == '\n'
			i = next
			continue
		}
		i++
	}
	return appendProse(segments, proseStart, len(text))
}

func scanMarkdownConstruct(
	text string,
	pos int,
	wrapInlineCode bool,
	segments *[]TextSegment,
	proseStart *int,
) (int, bool) {
	switch text[pos] {
	case '`':
		return scanInlineCode(text, pos, wrapInlineCode, segments, proseStart)
	case '[':
		return scanBracketConstruct(text, pos, segments, proseStart)
	case '!':
		if pos+1 < len(text) && text[pos+1] == '[' {
			if end, ok := matchMarkdownLink(text, pos+1); ok {
				*segments = appendProse(*segments, *proseStart, pos)
				*proseStart = end
				return end, true
			}
		}
	case '<':
		if end, ok := matchHTMLOrAutolink(text, pos); ok {
			*segments = appendProse(*segments, *proseStart, pos)
			*proseStart = end
			return end, true
		}
	default:
		if end, ok := matchRawURL(text, pos); ok {
			*segments = appendProse(*segments, *proseStart, pos)
			*proseStart = end
			return end, true
		}
	}
	return pos, false
}

func scanInlineCode(
	text string,
	pos int,
	wrapInlineCode bool,
	segments *[]TextSegment,
	proseStart *int,
) (int, bool) {
	ticks := countRepeatedByte(text, pos, '`')
	closeStart := findClosingTicks(text, pos+ticks, ticks)
	if closeStart < 0 {
		return pos + ticks, true
	}
	end := closeStart + ticks
	*segments = appendProse(*segments, *proseStart, pos)
	if wrapInlineCode {
		innerStart, innerEnd := trimSingleTokenSpan(text, pos+ticks, closeStart)
		if innerStart < innerEnd {
			*segments = append(*segments, TextSegment{
				Kind: SegmentInlineCode, ByteStart: pos, ByteEnd: end,
				InnerStart: innerStart, InnerEnd: innerEnd,
			})
		}
	}
	*proseStart = end
	return end, true
}

func scanBracketConstruct(
	text string,
	pos int,
	segments *[]TextSegment,
	proseStart *int,
) (int, bool) {
	if end, ok := matchWikilink(text, pos); ok {
		*segments = appendProse(*segments, *proseStart, pos)
		*segments = append(*segments, TextSegment{
			Kind: SegmentWikilink, ByteStart: pos, ByteEnd: end,
			InnerStart: pos + 2, InnerEnd: end - 2,
		})
		*proseStart = end
		return end, true
	}
	if end, ok := matchMarkdownLink(text, pos); ok {
		*segments = appendProse(*segments, *proseStart, pos)
		*proseStart = end
		return end, true
	}
	return pos, false
}

func appendProse(segments []TextSegment, start, end int) []TextSegment {
	if start >= end {
		return segments
	}
	return append(segments, TextSegment{
		Kind: SegmentProse, ByteStart: start, ByteEnd: end, InnerStart: start, InnerEnd: end,
	})
}

func findClosingTicks(text string, from, ticks int) int {
	for i := from; i < len(text); {
		if text[i] == '\n' && i+1 < len(text) && text[i+1] == '\n' {
			return -1
		}
		if text[i] == '`' {
			run := countRepeatedByte(text, i, '`')
			if run == ticks {
				return i
			}
			i += run
			continue
		}
		i++
	}
	return -1
}

func trimSingleTokenSpan(text string, start, end int) (int, int) {
	if start >= end {
		return 0, 0
	}
	if end-start >= 2 && text[start] == ' ' && text[end-1] == ' ' && strings.TrimSpace(text[start:end]) != "" {
		start++
		end--
	}
	inner := text[start:end]
	if inner == "" || strings.ContainsFunc(inner, unicode.IsSpace) {
		return 0, 0
	}
	return start, end
}

func countRepeatedByte(text string, pos int, ch byte) int {
	n := 0
	for pos+n < len(text) && text[pos+n] == ch {
		n++
	}
	return n
}

func isIdentifierByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
