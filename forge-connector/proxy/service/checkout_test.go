package service_test

import (
	"net/http"
	"testing"
	"time"
)

func TestCheckoutGrantDoesNotAuthorizeWritesOrCacheApproval(t *testing.T) {
	e := newEnv(t, options{tokenTTL: time.Hour, verifyTTL: time.Hour, allowGitPush: true})
	e.broker.set(func() { e.broker.checkout = true })
	const git = "/g/" + connID + "/o/r.git/"
	const fetch = git + "info/refs?service=git-upload-pack"
	if got := e.git(t, http.MethodGet, fetch, ""); got != http.StatusOK {
		t.Fatalf("fetch status = %d", got)
	}
	if got, _ := e.get(t, callerToken, "user"); got != http.StatusForbidden {
		t.Fatalf("forge API status = %d", got)
	}
	if got := e.git(t, http.MethodGet, git+"info/refs?service=git-receive-pack", ""); got != http.StatusForbidden {
		t.Fatalf("push discovery status = %d", got)
	}
	if got := e.git(t, http.MethodPost, git+"git-receive-pack", "application/x-git-receive-pack-request"); got != http.StatusForbidden {
		t.Fatalf("push status = %d", got)
	}
	e.broker.set(func() { e.broker.revoked = true })
	if got := e.git(t, http.MethodGet, fetch, ""); got != http.StatusUnauthorized {
		t.Fatalf("revoked fetch status = %d", got)
	}
	if got := e.forgeHits.Load(); got != 1 {
		t.Fatalf("forge requests = %d, want 1", got)
	}
}
