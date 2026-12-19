// Package textclean provides shared text sanitization and UTF-8 bounding
// helpers for untrusted forge, log and workspace text in forge-flows/library.
package textclean

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// Multiline normalizes line endings, ensures valid UTF-8, strips ANSI escape
// sequences, removes C0/C1 control characters (keeping '\n' and '\t') and
// strips Unicode bidirectional override/isolate controls.
func Multiline(raw string) string {
	s := strings.ToValidUTF8(raw, "\uFFFD")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipEscapeSequence(s, i)
			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if keepRune(r) {
			b.WriteRune(r)
		}
	}

	return b.String()
}

// Inline sanitizes raw with Multiline and collapses line breaks and tabs into
// single spaces so untrusted metadata stays on one line.
func Inline(raw string) string {
	cleaned := Multiline(raw)
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\t", " ")
	return strings.TrimSpace(cleaned)
}

// TruncateUTF8 returns a prefix of s of at most limit bytes without splitting
// a UTF-8 rune.
func TruncateUTF8(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}

	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}

	return s[:end]
}

// SafeWebURL returns a sanitized http or https URL with no embedded userinfo,
// or "" if raw is not a safe web URL.
func SafeWebURL(raw string) string {
	trimmed := Inline(raw)
	if trimmed == "" {
		return ""
	}

	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return ""
	}

	return u.String()
}

func skipEscapeSequence(s string, start int) int {
	n := len(s)
	if start+1 >= n {
		return n
	}

	switch s[start+1] {
	case '[':
		return skipCSISequence(s, start+2)
	case ']':
		return skipOSCSequence(s, start+2)
	default:
		return start + 2
	}
}

func skipCSISequence(s string, i int) int {
	for i < len(s) {
		ch := s[i]
		i++
		if ch >= 0x40 && ch <= 0x7e {
			return i
		}
	}

	return len(s)
}

func skipOSCSequence(s string, i int) int {
	for i < len(s) {
		if s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		i++
	}

	return len(s)
}

func keepRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return true
	}
	if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
		return false
	}

	return !isBidiControl(r)
}

func isBidiControl(r rune) bool {
	switch {
	case r == 0x061c:
		return true
	case r >= 0x200e && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	default:
		return false
	}
}
