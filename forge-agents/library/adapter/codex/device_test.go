package codex

import (
	"strings"
	"testing"
)

func TestDevicePrompt(t *testing.T) {
	const prompt = "\x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\n" +
		"2. Enter this one-time code \x1b[90m(expires in 15 minutes)\x1b[0m\n"
	for _, tc := range []struct{ name, output, want string }{
		{"valid", "other diagnostics\n" + prompt + "  \x1b[94mABCD-12345\x1b[0m\nprivate diagnostic", "ABCD-12345"},
		{"foreign URL", strings.Replace(prompt, deviceURL, deviceURL+".invalid", 1) + "ABCD-12345\n", ""},
		{"diagnostic instead of code", prompt + "private diagnostic\n", ""},
		{"no code marker", deviceURL + "\nABCD-12345\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var code string
			readDevicePrompt(strings.NewReader(tc.output), func(value string) { code = value })
			if code != tc.want {
				t.Fatalf("got %q, want %q", code, tc.want)
			}
		})
	}
}
