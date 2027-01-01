package linker

import "strings"

func matchFencedCodeBlock(text string, pos int) (int, bool) {
	indent := 0
	for pos+indent < len(text) && indent < 3 && text[pos+indent] == ' ' {
		indent++
	}
	cur := pos + indent
	if cur >= len(text) || (text[cur] != '`' && text[cur] != '~') {
		return pos, false
	}
	fenceChar := text[cur]
	fenceLen := countRepeatedByte(text, cur, fenceChar)
	if fenceLen < 3 {
		return pos, false
	}
	lineEnd := nextLineStart(text, cur+fenceLen)
	if fenceChar == '`' && strings.ContainsRune(text[cur+fenceLen:lineEnd], '`') {
		return pos, false
	}

	for scan := lineEnd; scan < len(text); {
		next := nextLineStart(text, scan)
		if isClosingFence(text[scan:next], fenceChar, fenceLen) {
			return next, true
		}
		scan = next
	}
	return len(text), true
}

func isClosingFence(line string, fenceChar byte, minLen int) bool {
	trimmed := strings.TrimRight(line, "\r\n")
	i := 0
	for i < len(trimmed) && i < 3 && trimmed[i] == ' ' {
		i++
	}
	count := countRepeatedByte(trimmed, i, fenceChar)
	if count < minLen {
		return false
	}
	return strings.TrimSpace(trimmed[i+count:]) == ""
}

func matchReferenceLinkDef(text string, pos int) (int, bool) {
	i := pos
	for i < len(text) && i-pos < 3 && text[i] == ' ' {
		i++
	}
	if i >= len(text) || text[i] != '[' || (i+1 < len(text) && text[i+1] == '[') {
		return pos, false
	}
	closeBracket := findMatchingBracket(text, i)
	if closeBracket < 0 || closeBracket+1 >= len(text) || text[closeBracket+1] != ':' {
		return pos, false
	}
	lineEnd := nextLineStart(text, closeBracket+2)
	if strings.TrimSpace(text[closeBracket+2:lineEnd]) == "" {
		return pos, false
	}
	return lineEnd, true
}

func nextLineStart(text string, pos int) int {
	if nl := strings.IndexByte(text[pos:], '\n'); nl >= 0 {
		return pos + nl + 1
	}
	return len(text)
}

func matchWikilink(text string, pos int) (int, bool) {
	if pos+4 > len(text) || text[pos] != '[' || text[pos+1] != '[' {
		return pos, false
	}
	for i := pos + 2; i+1 < len(text); i++ {
		if text[i] == '\n' || text[i] == '\r' {
			return pos, false
		}
		if text[i] == ']' && text[i+1] == ']' {
			if i == pos+2 {
				return pos, false
			}
			return i + 2, true
		}
	}
	return pos, false
}

func matchMarkdownLink(text string, pos int) (int, bool) {
	closeBracket := findMatchingBracket(text, pos)
	if closeBracket < 0 || closeBracket+1 >= len(text) {
		return pos, false
	}
	switch text[closeBracket+1] {
	case '(':
		if closeParen := findMatchingParen(text, closeBracket+1); closeParen >= 0 {
			return closeParen + 1, true
		}
	case '[':
		if closeRef := findMatchingBracket(text, closeBracket+1); closeRef >= 0 {
			return closeRef + 1, true
		}
	}
	return pos, false
}

func findMatchingBracket(text string, openPos int) int {
	depth := 0
	for i := openPos; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '\n':
			if i+1 < len(text) && text[i+1] == '\n' {
				return -1
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findMatchingParen(text string, openPos int) int {
	depth := 0
	for i := openPos; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '\n':
			return -1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func matchHTMLOrAutolink(text string, pos int) (int, bool) {
	if strings.HasPrefix(text[pos:], "<!--") {
		if end := strings.Index(text[pos+4:], "-->"); end >= 0 {
			return pos + 4 + end + 3, true
		}
		return pos, false
	}
	closeAngle := strings.IndexByte(text[pos+1:], '>')
	if closeAngle < 0 {
		return pos, false
	}
	inner := text[pos+1 : pos+1+closeAngle]
	if inner == "" || strings.ContainsAny(inner, "\n<") {
		return pos, false
	}
	end := pos + 1 + closeAngle + 1

	if isAnchorOpenTag(inner) {
		if closeIdx := findClosingAnchor(text, end); closeIdx >= 0 {
			return closeIdx, true
		}
	}
	if isAutolink(inner) || isHTMLTag(inner) {
		return end, true
	}
	return pos, false
}

func isAnchorOpenTag(inner string) bool {
	if len(inner) == 0 || (inner[0] != 'a' && inner[0] != 'A') {
		return false
	}
	return len(inner) == 1 || inner[1] == ' ' || inner[1] == '\t'
}

func findClosingAnchor(text string, from int) int {
	lower := strings.ToLower(text[from:])
	idx := strings.Index(lower, "</a>")
	if idx < 0 {
		return -1
	}
	return from + idx + 4
}

func isAutolink(inner string) bool {
	lower := strings.ToLower(inner)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "forge://") || strings.HasPrefix(lower, "mailto:")
}

func isHTMLTag(inner string) bool {
	if inner[0] == '/' {
		inner = inner[1:]
	}
	if len(inner) == 0 {
		return false
	}
	first := inner[0]
	return (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
}

func matchRawURL(text string, pos int) (int, bool) {
	if pos > 0 && isIdentifierByte(text[pos-1]) {
		return pos, false
	}
	rest := text[pos:]
	prefixes := []string{"https://", "http://", "forge://", "mailto:"}
	matched := false
	for _, prefix := range prefixes {
		if len(rest) > len(prefix) && strings.EqualFold(rest[:len(prefix)], prefix) {
			matched = true
			break
		}
	}
	if !matched {
		return pos, false
	}

	end := pos
	for end < len(text) && !isURLStopByte(text[end]) {
		end++
	}
	for end > pos && strings.ContainsRune(".,;:!?)", rune(text[end-1])) {
		if text[end-1] == ')' && strings.Count(text[pos:end], "(") >= strings.Count(text[pos:end], ")") {
			break
		}
		end--
	}
	return end, end > pos
}

func isURLStopByte(b byte) bool {
	return b <= ' ' || b == '<' || b == '>' || b == '"' || b == '\'' || b == '`'
}
