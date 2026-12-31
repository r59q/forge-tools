package agy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const fakeAgyScript = `#!/bin/sh
set -eu
if [ "$1" = "login" ] && [ "${2:-}" = "--help" ]; then
  echo "Usage: agy login [--no-browser] [--status]" >&2
  exit 0
fi
if [ "$1" = "login" ] && [ "${2:-}" = "--status" ]; then
  token="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
  if [ -f "$token" ] && grep -q "valid-access-token" "$token"; then
    echo "Signed in with Google."
    exit 0
  fi
  echo "not signed in" >&2
  exit 1
fi
if [ "$1" = "login" ] && [ "${2:-}" = "--no-browser" ]; then
  echo "Open this URL in a browser to sign in with Google:"
  echo ""
  echo "  https://accounts.google.com/o/oauth2/auth?client_id=test&code_challenge=abc&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=xyz"
  echo ""
  echo "Paste the authorization code (or full callback URL) and press Enter:"
  IFS= read -r code || exit 1
  if [ "$code" = "good-auth-code" ] || [ "$code" = "https://antigravity.google/oauth-callback?code=good-auth-code&state=xyz" ]; then
    mkdir -p "$HOME/.gemini/antigravity-cli"
    printf '{"token":{"access_token":"valid-access-token","refresh_token":"valid-refresh-token"},"auth_method":"consumer"}\n' \
      > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
    chmod 600 "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
    exit 0
  fi
  echo "oauth2: invalid_grant" >&2
  exit 1
fi
exit 2
`

func writeFakeAgy(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAccountSignInCompleteLaunchAndSignOut(t *testing.T) {
	p := NewAccountProvider(t.Context(), writeFakeAgy(t, fakeAgyScript), []string{"PATH=" + os.Getenv("PATH")})
	t.Cleanup(p.Close)
	home := newPrivateHome(t)

	if !p.SupportsAccountLogin(t.Context(), home) {
		t.Fatal("SupportsAccountLogin = false, want true")
	}

	state, err := p.Check(t.Context(), credential.Material{Source: credential.Account, Home: home})
	if err != nil || state != credential.Missing {
		t.Fatalf("initial Check(Account) = (%q, %v), want (needs_setup, nil)", state, err)
	}

	// Plant key-mode settings before login to verify account login removes them.
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "settings.json"), []byte(geminiKeySettings), 0o600); err != nil {
		t.Fatal(err)
	}

	started, err := p.SignIn(t.Context(), home, credential.Start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.Phase != credential.Pending || !started.AcceptsInput {
		t.Fatalf("Start progress = %+v, want pending with AcceptsInput=true", started)
	}
	if !strings.Contains(started.Instruction, "https://accounts.google.com/o/oauth2/auth?") {
		t.Fatalf("Start instruction missing Google OAuth URL: %q", started.Instruction)
	}

	polled, err := p.SignIn(t.Context(), home, credential.Poll)
	if err != nil || polled != started {
		t.Fatalf("Poll = (%+v, %v), want %+v", polled, err, started)
	}

	completed, err := p.CompleteSignIn(t.Context(), home, "good-auth-code")
	if err != nil || completed.Phase != credential.Completed || completed.AcceptsInput || completed.Instruction != "" {
		t.Fatalf("CompleteSignIn = (%+v, %v), want completed with empty instruction", completed, err)
	}

	if _, err := os.Lstat(filepath.Join(cliDir, "settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("settings.json survived account login: %v", err)
	}

	state, err = p.Check(t.Context(), credential.Material{Source: credential.Account, Home: home})
	if err != nil || state != credential.Ready {
		t.Fatalf("post-login Check(Account) = (%q, %v), want (ready, nil)", state, err)
	}

	launch, err := p.Launch(t.Context(), credential.Material{Source: credential.Account, Home: home})
	if err != nil {
		t.Fatalf("Launch(Account): %v", err)
	}
	if !slices.Contains(launch.Env, KeyEnv+"=") || !slices.Contains(launch.Env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1") {
		t.Fatalf("unexpected Account Launch.Env: %v", launch.Env)
	}
	if !slices.Contains(launch.Secrets, "valid-access-token") || !slices.Contains(launch.Secrets, "valid-refresh-token") {
		t.Fatalf("Account Launch.Secrets missing tokens: %v", launch.Secrets)
	}

	signedOut, err := p.SignIn(t.Context(), home, credential.SignOut)
	if err != nil || signedOut.Phase != credential.Cancelled {
		t.Fatalf("SignOut = (%+v, %v), want cancelled", signedOut, err)
	}
	state, err = p.Check(t.Context(), credential.Material{Source: credential.Account, Home: home})
	if err != nil || state != credential.Missing {
		t.Fatalf("post-signout Check(Account) = (%q, %v), want (needs_setup, nil)", state, err)
	}
}

func TestAccountSignInDeniedAndCancelled(t *testing.T) {
	p := NewAccountProvider(t.Context(), writeFakeAgy(t, fakeAgyScript), []string{"PATH=" + os.Getenv("PATH")})
	t.Cleanup(p.Close)
	home := newPrivateHome(t)

	started, err := p.SignIn(t.Context(), home, credential.Start)
	if err != nil || started.Phase != credential.Pending {
		t.Fatalf("Start = (%+v, %v)", started, err)
	}
	denied, err := p.CompleteSignIn(t.Context(), home, "wrong-code")
	if err != nil || denied.Phase != credential.Denied {
		t.Fatalf("CompleteSignIn(wrong) = (%+v, %v), want denied", denied, err)
	}

	started, err = p.SignIn(t.Context(), home, credential.Start)
	if err != nil || started.Phase != credential.Pending {
		t.Fatalf("second Start = (%+v, %v)", started, err)
	}
	cancelled, err := p.SignIn(t.Context(), home, credential.Cancel)
	if err != nil || cancelled.Phase != credential.Cancelled {
		t.Fatalf("Cancel = (%+v, %v), want cancelled", cancelled, err)
	}
}

func TestValidGoogleAuthURL(t *testing.T) {
	valid := "https://accounts.google.com/o/oauth2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=abc"
	if !validGoogleAuthURL(valid) {
		t.Fatalf("validGoogleAuthURL(%q) = false, want true", valid)
	}
	for _, bad := range []string{
		"http://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback",
		"https://evil.example/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback",
		"https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fevil.example%2Fcb",
		"https://user:pass@accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback",
		"https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback<script>",
	} {
		if validGoogleAuthURL(bad) {
			t.Fatalf("validGoogleAuthURL(%q) = true, want false", bad)
		}
	}
}
