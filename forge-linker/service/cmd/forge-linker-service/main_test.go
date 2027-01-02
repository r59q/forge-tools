package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-repositories/service/repositoriespb"
	"google.golang.org/grpc"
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

type stubReposServer struct {
	repositoriespb.UnimplementedRepositoriesServiceServer
}

func (stubReposServer) ListRepositories(
	_ context.Context,
	_ *repositoriespb.ListRepositoriesRequest,
) (*repositoriespb.ListRepositoriesResponse, error) {
	return &repositoriespb.ListRepositoriesResponse{
		Repositories: []*repositoriespb.Repository{
			{Source: &repositoriespb.SourceInfo{Id: "gh", Kind: "github"}, Path: "acme/demo"},
		},
	}, nil
}

func (stubReposServer) ListBranches(
	_ context.Context,
	_ *repositoriespb.ListBranchesRequest,
) (*repositoriespb.ListBranchesResponse, error) {
	return &repositoriespb.ListBranchesResponse{}, nil
}

func (stubReposServer) ListTags(
	_ context.Context,
	_ *repositoriespb.ListTagsRequest,
) (*repositoriespb.ListTagsResponse, error) {
	return &repositoriespb.ListTagsResponse{}, nil
}

func TestParseAdapterValidationAndLiveSync(t *testing.T) {
	var help bytes.Buffer
	// Invalid checkouts-reported-data-dir without checkouts-data-dir fails fast.
	_, err := parse([]string{"--checkouts-reported-data-dir=/data"}, func(string) string { return "" }, &help)
	if err == nil || !strings.Contains(err.Error(), "checkouts-data-dir") {
		t.Fatalf("expected checkouts-data-dir error, got %v", err)
	}

	// Spin up fake forge-repositories gRPC server and connect forge-linker-service to it.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	repoSrv := grpc.NewServer()
	repositoriespb.RegisterRepositoriesServiceServer(repoSrv, stubReposServer{})
	go func() { _ = repoSrv.Serve(lis) }()
	t.Cleanup(func() {
		repoSrv.Stop()
		_ = lis.Close()
	})

	dataDir := filepath.Join(t.TempDir(), "linker-data")
	t.Setenv("FORGE_LINKER_TOKEN", "svc-secret")
	t.Setenv("FORGE_LINKER_REPOSITORIES_TOKEN", "repo-secret")
	env := map[string]string{
		"FORGE_LINKER_DATA_DIR":              dataDir,
		"FORGE_LINKER_DEFAULT_CATALOG":       "main",
		"FORGE_LINKER_GRPC_LISTEN":           "127.0.0.1:0",
		"FORGE_LINKER_HTTP_LISTEN":           "127.0.0.1:0",
		"FORGE_LINKER_REPOSITORIES_ADDR":     lis.Addr().String(),
		"FORGE_LINKER_REPOSITORIES_INSECURE": "true",
	}
	s, err := parse(nil, func(k string) string { return env[k] }, &help)
	if err != nil {
		t.Fatalf("parse with repos adapter: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- run(ctx, s, func(_, httpAddr net.Addr) { readyCh <- httpAddr.String() })
	}()

	var httpAddr string
	select {
	case httpAddr = <-readyCh:
	case err := <-errCh:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+httpAddr+"/v1/catalogs/main:sync", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer svc-secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST :sync: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST :sync status = %d, want 200", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shutdown")
	}
}
