package textclean

import "testing"

func TestMultilineAndInline(t *testing.T) {
	raw := "hello\x1b[31m red\x1b[0m\r\n\x1b]0;title\x07line\u202etwo\x00\tthree"
	got := Multiline(raw)
	want := "hello red\nlinetwo\tthree"
	if got != want {
		t.Fatalf("Multiline() = %q, want %q", got, want)
	}

	inline := Inline(raw)
	wantInline := "hello red linetwo three"
	if inline != wantInline {
		t.Fatalf("Inline() = %q, want %q", inline, wantInline)
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := TruncateUTF8("ab€cd", 4); got != "ab" {
		t.Fatalf("TruncateUTF8() = %q, want %q", got, "ab")
	}
	if got := TruncateUTF8("ab€cd", 5); got != "ab€" {
		t.Fatalf("TruncateUTF8() = %q, want %q", got, "ab€")
	}
	if got := TruncateUTF8("abc", 0); got != "" {
		t.Fatalf("TruncateUTF8(0) = %q, want empty", got)
	}
}

func TestSafeWebURL(t *testing.T) {
	if got := SafeWebURL("https://github.com/acme/app/pull/1"); got != "https://github.com/acme/app/pull/1" {
		t.Fatalf("SafeWebURL valid = %q", got)
	}
	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"https://user:secret@github.com/acme/app",
		"not a url",
	} {
		if got := SafeWebURL(bad); got != "" {
			t.Fatalf("SafeWebURL(%q) = %q, want empty", bad, got)
		}
	}
}
