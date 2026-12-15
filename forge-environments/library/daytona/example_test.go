package daytona_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/daytona"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

func ExampleProvider_RunWorkload() {
	// A minimal local Daytona API + toolbox stub so the example runs without a live rental.
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/sandbox":
			_ = json.NewEncoder(w).Encode(daytona.Sandbox{
				ID:              "sb-demo",
				State:           daytona.StateStarted,
				ToolboxProxyURL: server.URL + "/toolbox",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/sandbox/sb-demo":
			_ = json.NewEncoder(w).Encode(daytona.Sandbox{
				ID:              "sb-demo",
				State:           daytona.StateStarted,
				ToolboxProxyURL: server.URL + "/toolbox",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/sandbox/sb-demo":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/toolbox/sb-demo/files/upload":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/toolbox/sb-demo/process/session":
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/exec"):
			var req daytona.SessionExecuteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.RunAsync {
				_ = json.NewEncoder(w).Encode(map[string]any{"cmdId": "svc-1"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cmdId":    "test-1",
				"exitCode": 0,
				"stdout":   "ok  example.com/app\n",
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/toolbox/sb-demo/process/session/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	provider, err := daytona.New(daytona.Config{
		APIKey:       daytona.Secret("dtn_example-only-key"),
		APIURL:       server.URL + "/api",
		Snapshot:     "go-1.27",
		PollInterval: time.Millisecond,
	})
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	broker, err := environments.New(ctx, environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{daytona.Vendor: provider},
	})
	if err != nil {
		panic(err)
	}
	defer func() { _ = broker.Close() }()

	deadline := time.Now().UTC().Add(30 * time.Minute)
	rental, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    daytona.Vendor,
		Segment:   environments.SegmentOnDemand,
		Spec:      environments.Spec{Name: "agent-build"},
		ExpiresAt: &deadline,
	})
	if err != nil {
		panic(err)
	}

	// Stage workload files and run tests inside the selected running rental.
	testRun, err := broker.RunWorkload(ctx, rental.ID, environments.WorkloadInput{
		WorkDir: "app",
		Files: map[string][]byte{
			"go.mod":       []byte("module example.com/app\n\ngo 1.27\n"),
			"main.go":      []byte("package main\nfunc add(a, b int) int { return a + b }\n"),
			"main_test.go": []byte("package main\nimport \"testing\"\nfunc TestAdd(t *testing.T) {}\n"),
		},
		Command: []string{"go", "test", "./..."},
		Timeout: 2 * time.Minute,
	})
	if err != nil {
		panic(err)
	}

	// Start a temporary service that keeps running for a separate preview request.
	service, err := broker.RunWorkload(ctx, rental.ID, environments.WorkloadInput{
		WorkDir:    "app",
		Command:    []string{"go", "run", "."},
		Background: true,
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("tests exit=%d truncated=%v output=%s", testRun.ExitCode, testRun.StdoutTruncated, string(testRun.Stdout))
	fmt.Printf("service background=%v started=%v\n", service.Background, service.ProcessID != "")

	// Output:
	// tests exit=0 truncated=false output=ok  example.com/app
	// service background=true started=true
}

func ExampleProvider_OpenDemo() {
	// A minimal local Daytona API stub so the example runs without opening a real public service.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/sandbox":
			_ = json.NewEncoder(w).Encode(daytona.Sandbox{ID: "sb-demo", State: daytona.StateStarted})
		case r.Method == http.MethodGet && r.URL.Path == "/api/sandbox/sb-demo":
			_ = json.NewEncoder(w).Encode(daytona.Sandbox{ID: "sb-demo", State: daytona.StateStarted})
		case r.Method == http.MethodGet && r.URL.Path == "/api/sandbox/sb-demo/ports/3000/signed-preview-url":
			_ = json.NewEncoder(w).Encode(daytona.SignedPreviewURL{
				SandboxID: "sb-demo",
				Port:      3000,
				Token:     "example-signed-token",
				URL:       "https://3000-example-signed-token.proxy.daytona.example",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/expire"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/sandbox/sb-demo":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	provider, err := daytona.New(daytona.Config{
		APIKey:       daytona.Secret("dtn_example-only-key"),
		APIURL:       server.URL + "/api",
		PollInterval: time.Millisecond,
		Now:          clock,
	})
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	broker, err := environments.New(ctx, environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{daytona.Vendor: provider},
		Now:       clock,
	})
	if err != nil {
		panic(err)
	}
	defer func() { _ = broker.Close() }()

	rentalExp := now.Add(30 * time.Minute)
	rental, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    daytona.Vendor,
		Segment:   environments.SegmentOnDemand,
		Spec:      environments.Spec{Name: "qa-app"},
		ExpiresAt: &rentalExp,
	})
	if err != nil {
		panic(err)
	}

	demo, err := broker.RequestDemo(ctx, rental.ID, environments.DemoInput{
		Port: 3000,
		Name: "qa-preview",
	})
	if err != nil {
		panic(err)
	}

	// Keep the bearer URL out of logs; pass demo.URL only to the caller opening it.
	fmt.Printf("port=%d access=%s scope=%s ttl=%s expires=%s has_url=%v\n",
		demo.Port, demo.Access, demo.Details["scope"], demo.Details["ttl_seconds"],
		demo.ExpiresAt.Format(time.RFC3339), demo.URL != "")

	if err = broker.CloseDemo(ctx, rental.ID, demo.ID); err != nil {
		panic(err)
	}

	// Output:
	// port=3000 access=bearer_link scope=port ttl=1800 expires=2026-12-15T18:30:00Z has_url=true
}
