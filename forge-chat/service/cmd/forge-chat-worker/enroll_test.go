package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestComposeEnrollmentPersistsPrivateCredentials(t *testing.T) {
	id := strings.Repeat("a", 32)
	var exchanges atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var proof struct{ EnrollmentCode, MachineID string }
		n := exchanges.Add(1)
		if r.URL.String() != "/api/worker/v1/machine-enrollments/exchange" || r.Header.Get("Authorization") != "" ||
			json.NewDecoder(r.Body).Decode(&proof) != nil || proof.MachineID != id || proof.EnrollmentCode != fmt.Sprint("code-", n) {
			t.Error("unexpected enrollment proof")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(enrollment{
			identity: identity{ID: id, Token: fmt.Sprint("reconnect-", n)},
			ProxyURL: "https://proxy.example.test", CheckoutToken: fmt.Sprint("fetch-only-", n),
		})
	}))
	defer server.Close()
	dir := t.TempDir()
	cfg := settings{
		gateway: server.URL, machine: id, enroll: true, replace: true,
		data: filepath.Join(dir, "worker-data"), localAuth: filepath.Join(dir, "machine-auth"),
		connectorAuth: filepath.Join(dir, "connector-auth"),
	}
	if err := run(t.Context(), cfg, strings.NewReader("code-1")); err != nil {
		t.Fatal(err)
	}
	assertGrantFiles(t, cfg, 1)
	local := localTokens(t, cfg)
	if err := run(t.Context(), cfg, strings.NewReader("code-2")); err != nil {
		t.Fatal(err)
	}
	assertGrantFiles(t, cfg, 2)
	if localTokens(t, cfg) != local {
		t.Fatal("retry changed the local service credentials")
	}
}

func assertGrantFiles(t *testing.T, cfg settings, issuance int) {
	t.Helper()
	grants := readPrivate(t, cfg.connectorAuth, "connector-token")
	url := readPrivate(t, cfg.connectorAuth, "connector-url")
	saved := readPrivate(t, cfg.data, identityFile)
	if strings.TrimSpace(grants) != fmt.Sprint("fetch-only-", issuance) ||
		strings.TrimSpace(url) != "https://proxy.example.test" ||
		!strings.Contains(saved, fmt.Sprint("reconnect-", issuance)) ||
		strings.Contains(saved, "fetch-only") || strings.Contains(saved, "code-") {
		t.Fatal("credential storage did not isolate fetch and reconnect access")
	}
}

func localTokens(t *testing.T, cfg settings) [3]string {
	t.Helper()
	tokens := [3]string{
		readPrivate(t, cfg.localAuth, "agents-token"),
		readPrivate(t, cfg.localAuth, "agents-delegation"),
		readPrivate(t, cfg.localAuth, "checkouts-token"),
	}
	if tokens[0] == tokens[1] || tokens[0] == tokens[2] || tokens[1] == tokens[2] {
		t.Fatal("local roles share a bearer")
	}
	return tokens
}

func readPrivate(t *testing.T, dir, file string) string {
	t.Helper()
	path := filepath.Join(dir, file)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("expected a mode 0600 credential file", file)
	}
	contents, err := os.ReadFile(path)
	if err != nil || len(contents) == 0 {
		t.Fatal("expected a populated credential file", file)
	}
	return string(contents)
}
