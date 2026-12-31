package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/adapter/codex"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/climanager"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestClientCLIRoutesRequireOperatorAndUpdateReset(t *testing.T) {
	binDir := t.TempDir()
	codexBin := filepath.Join(binDir, "codex")
	if err := os.WriteFile(codexBin, []byte("#!/bin/sh\necho 'codex-cli 0.169.0'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeNPM := filepath.Join(binDir, "npm")
	npmScript := `#!/bin/sh
prefix=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--prefix" ]; then prefix="$2"; shift 2; else shift; fi
done
mkdir -p "$prefix/node_modules/.bin"
printf '#!/bin/sh\necho "codex-cli 0.180.0"\n' > "$prefix/node_modules/.bin/codex"
chmod 700 "$prefix/node_modules/.bin/codex"
`
	if err := os.WriteFile(fakeNPM, []byte(npmScript), 0o700); err != nil {
		t.Fatal(err)
	}

	cliMgr, err := climanager.Open(t.Context(), climanager.Config{
		DataDir: t.TempDir(),
		Bundled: map[string]string{"codex": codexBin},
		Env:     []string{"PATH=" + os.Getenv("PATH")},
		NPMPath: fakeNPM,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cliMgr.Close)

	m, err := agent.Open(t.Context(), agent.Config{
		Store:      agent.NewMemoryStore(),
		Clients:    map[string]agent.Client{"codex": {Adapter: codex.Adapter{}, Path: cliMgr.BinaryPath("codex")}},
		Executor:   fakeExecutor{},
		Workspaces: workspace.Local{ScratchDir: t.TempDir()},
		RunDir:     t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })

	const delegationToken = "delegation-token"
	s, err := New(Config{
		Manager:       m,
		CLI:           cliMgr,
		Token:         forgeauth.StaticToken(token),
		Delegation:    forgeauth.StaticToken(delegationToken),
		Timeout:       10 * time.Second,
		StreamTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	client := dial(t, s)

	// Shared bearer without operator authority is denied.
	if _, err := client.ListClientCLIs(authorized(t, "Bearer "+token), &pb.ListClientCLIsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-operator ListClientCLIs = %v, want PermissionDenied", err)
	}

	opCtx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+delegationToken, "x-forge-operator", "true")
	listed, err := client.ListClientCLIs(opCtx, &pb.ListClientCLIsRequest{})
	if err != nil || len(listed.GetClients()) != 1 || listed.GetClients()[0].GetVersion() != "0.169.0" {
		t.Fatalf("ListClientCLIs = %+v, %v", listed, err)
	}

	// Trigger update via REST with operator delegation headers.
	srv := restServer(t, s)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/cli/codex/update", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+delegationToken)
	req.Header.Set("X-Forge-Operator", "true")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/cli/codex/update = %d", resp.StatusCode)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := client.ListClientCLIs(opCtx, &pb.ListClientCLIsRequest{})
		if err == nil && len(got.GetClients()) == 1 && !got.GetClients()[0].GetUpdating() {
			if got.GetClients()[0].GetVersion() != "0.180.0" || !got.GetClients()[0].GetManaged() {
				t.Fatalf("unexpected updated CLI: %+v", got.GetClients()[0])
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Reset back to bundled via REST.
	delReq, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/v1/cli/codex", nil)
	if err != nil {
		t.Fatal(err)
	}
	delReq.Header.Set("Authorization", "Bearer "+delegationToken)
	delReq.Header.Set("X-Forge-Operator", "true")
	delResp, err := srv.Client().Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = delResp.Body.Close() }()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/cli/codex = %d", delResp.StatusCode)
	}
	var reset pb.ClientCLI
	buf := make([]byte, 4096)
	n, _ := delResp.Body.Read(buf)
	if err := protojson.Unmarshal(buf[:n], &reset); err != nil || reset.GetVersion() != "0.169.0" || reset.GetManaged() {
		t.Fatalf("reset response = %+v, err = %v", &reset, err)
	}
}
