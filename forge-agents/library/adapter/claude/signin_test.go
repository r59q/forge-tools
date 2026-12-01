package claude

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

func TestExpiredAttemptCannotActivateLateLogin(t *testing.T) {
	home := t.TempDir()
	p := NewProvider("unused", nil)
	pending, err := p.SignIn(t.Context(), home, credential.Start)
	if err != nil || pending.Phase != credential.Pending {
		t.Fatal("expected a pending attempt", err)
	}
	f, err := readFlow(home)
	if err != nil {
		t.Fatal(err)
	}
	f.Deadline = time.Now().Add(-time.Second)
	if err := f.save(home); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := p.SignIn(t.Context(), home, credential.Poll)
		if err != nil || res.Phase != credential.Expired || res.Instruction != "" {
			t.Fatal("expected expiry", err)
		}
	}
	if _, err := os.Stat(f.config(home)); !os.IsNotExist(err) {
		t.Fatal("expired profile survived")
	}
	_, err = p.SignIn(t.Context(), home, credential.Start)
	next, readErr := readFlow(home)
	if err != nil || readErr != nil || next.Profile == f.Profile {
		t.Fatal("retried with stale profile")
	}
}

func TestFlowRejectsInvalidProfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, setupFile), []byte(`{"Phase":"cancelled","Profile":"../outside"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewProvider("unused", nil).SignIn(t.Context(), dir, credential.SignOut); err == nil {
		t.Fatal("accepted invalid profile")
	}
}

func TestNativeTokensCannotBeVerifiedAsKeys(t *testing.T) {
	// No HTTP client is installed: rejected inputs must not reach a transport.
	var p Provider
	for _, key := range []string{"sk-ant-oat01-synthetic", " sk-ant-ort01-synthetic"} {
		state, err := p.Check(t.Context(), credential.Material{Source: credential.Saved, Key: key})
		if state != credential.Attention || err == nil {
			t.Fatal("accepted a native token in key setup")
		}
	}
}

func TestStatusRejectsLinkedProfile(t *testing.T) {
	home := t.TempDir()
	f := flow{Phase: credential.Completed, Profile: "login-123"}
	if err := os.Symlink(t.TempDir(), f.config(home)); err != nil {
		t.Fatal(err)
	}
	if err := f.save(home); err != nil {
		t.Fatal(err)
	}
	p := NewProvider("unused", nil)
	state, err := p.Check(t.Context(), credential.Material{Home: home, Source: credential.Account})
	if state != credential.Attention || !errors.Is(err, credential.ErrStorage) {
		t.Fatal("expected an unsafe profile to be rejected before starting Claude")
	}
}
