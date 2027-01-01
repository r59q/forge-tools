package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestParseAndStandaloneRun(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "linker-data")
	env := map[string]string{
		"FORGE_LINKER_TOKEN":           "standalone-secret",
		"FORGE_LINKER_DATA_DIR":        dataDir,
		"FORGE_LINKER_DEFAULT_CATALOG": "default",
		"FORGE_LINKER_GRPC_LISTEN":     "127.0.0.1:0",
		"FORGE_LINKER_HTTP_LISTEN":     "127.0.0.1:0",
	}
	t.Setenv("FORGE_LINKER_TOKEN", env["FORGE_LINKER_TOKEN"])

	var help bytes.Buffer
	s, err := parse(nil, func(k string) string { return env[k] }, &help)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- run(ctx, s, func(_, httpAddr net.Addr) {
			readyCh <- httpAddr.String()
		})
	}()

	var httpAddr string
	select {
	case httpAddr = <-readyCh:
	case err := <-errCh:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for standalone server")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+httpAddr+"/v1/catalogs/default", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer standalone-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/catalogs/default: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default catalog status = %d, want 200", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("graceful shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shutdown")
	}
}
