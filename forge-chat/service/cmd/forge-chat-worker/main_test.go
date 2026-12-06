package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	"github.com/r59q/forge-tools/forge-chat/service/internal/workerlink"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
)

type unreadable struct{ t *testing.T }

func (u unreadable) Read([]byte) (int, error) {
	u.t.Fatal("saved worker read enrollment again")
	return 0, io.EOF
}

func TestWorkerEnrollmentAndReconnect(t *testing.T) {
	central := t.TempDir()
	var ingress atomic.Value
	var exchanges atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			exchanges.Add(1)
		}
		ingress.Load().(http.Handler).ServeHTTP(w, r)
	}))
	defer s.Close()
	open := func() (*machines.Registry, *workerlink.Gateway) {
		t.Helper()
		reg, err := machines.Open(t.Context(), central)
		if err != nil {
			t.Fatal(err)
		}
		mux, err := api.REST(t.Context(), nil, api.NewMachines(reg, nil, nil, time.Second))
		if err != nil {
			t.Fatal(err)
		}
		g := workerlink.NewGateway(reg)
		ingress.Store(http.StripPrefix("/api/worker", g.Routes(mux)))
		return reg, g
	}
	reg, g := open()
	defer func() { _ = reg.Close() }()
	e, err := reg.Create(t.Context(), "Builder")
	if err != nil {
		t.Fatal(err)
	}

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-token" {
			t.Error("wrong local credential")
		}
		_, _ = io.WriteString(w, "local worker")
	}))
	defer local.Close()
	data := filepath.Join(t.TempDir(), "state")
	tokenFile := filepath.Join(t.TempDir(), "local-token")
	if err := os.WriteFile(tokenFile, []byte("local-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := settings{enroll: true, data: data, gateway: s.URL, agents: local.URL, tokenFile: tokenFile}
	if err := run(t.Context(), cfg, strings.NewReader(e.EnrollmentCode+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), cfg, unreadable{t}); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(data, identityFile))
	if err != nil || bytes.Contains(saved, []byte(e.EnrollmentCode)) || !bytes.Contains(saved, []byte(e.MachineId)) {
		t.Fatal("enrollment retained or identity missing")
	}
	info, err := os.Stat(filepath.Join(data, identityFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("identity is not private")
	}
	cfg.enroll = false
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- run(ctx, cfg, unreadable{t}) }()
		return func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second * 5):
				t.Fatal("worker did not stop")
			}
		}
	}
	stop := start()
	connected(t, g, e.MachineId)
	stop()
	stop = start()
	defer stop()
	connected(t, g, e.MachineId)
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	reg, g = open()
	connected(t, g, e.MachineId)
	if exchanges.Load() != 1 {
		t.Fatal("worker replayed enrollment")
	}
}

func connected(t *testing.T, g *workerlink.Gateway, id string) {
	t.Helper()
	timeout := time.Now().Add(5 * time.Second)
	for time.Now().Before(timeout) {
		req := httptest.NewRequest("GET", "/v1/agents", nil).WithContext(t.Context())
		resp, err := g.Dispatch(id, req)
		if err == nil {
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != 200 || string(data) != "local worker" {
				t.Fatal("invalid reply after reconnect")
			}
			return
		}
		time.Sleep(time.Millisecond * 10)
	}
	t.Fatal("worker did not restore routing")
}

func TestPrivateEnrollmentFailure(t *testing.T) {
	const secret = "synthetic-private-code"
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed enrollment redirect") }))
	defer other.Close()
	for _, code := range []int{307, 401, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", other.URL)
				w.WriteHeader(code)
				_, _ = io.WriteString(w, secret)
			}))
			defer s.Close()
			cfg := settings{enroll: true, data: filepath.Join(t.TempDir(), "state"), gateway: s.URL}
			err := run(t.Context(), cfg, strings.NewReader(secret))
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatal("exchange failed to redact credential")
			}
			if _, err := os.Stat(filepath.Join(cfg.data, identityFile)); !os.IsNotExist(err) {
				t.Fatal("partial identity persisted")
			}
		})
	}
}

func TestWorkerConfiguration(t *testing.T) {
	t.Setenv("FORGE_WORKER_GATEWAY_URL", "https://gateway.example")
	s, err := parse([]string{"-agents-url", "http://worker-agents:8080", "-enroll"})
	if err != nil || s.gateway != "https://gateway.example" || s.agents != "http://worker-agents:8080" || !s.enroll {
		t.Fatal("worker configuration")
	}
	for _, raw := range []string{"http://remote.example", "https://secret@host", "https://host/?secret", "https://host/secret", "https://host/#secret"} {
		if _, err := origin(raw, true); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe gateway accepted or echoed")
		}
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := privateDir(dir); err == nil {
		t.Fatal("public data directory accepted")
	}
}

func TestIdentityIsBoundToGateway(t *testing.T) {
	root, err := privateDir(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	i := identity{Origin: "https://first.example", ID: strings.Repeat("a", 32), Token: "secret-token"}
	if err := persistIdentity(root, i, false); err != nil {
		t.Fatal(err)
	}
	if err := persistIdentity(root, i, false); err == nil {
		t.Fatal("overwrote an existing identity")
	}
	u, _ := origin("https://second.example", true)
	if _, err := loadIdentity(root, u); err == nil || strings.Contains(err.Error(), i.Token) {
		t.Fatal("identity reused with another gateway")
	}
}
