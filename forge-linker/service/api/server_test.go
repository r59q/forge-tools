package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/library/sqlite"
	"github.com/r59q/forge-tools/forge-linker/service/api"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testBearerToken = "test-linker-service-token"

type testHarness struct {
	grpcClient pb.LinkerServiceClient
	httpServer *httptest.Server
	server     *api.Server
}

type fakeSyncAdapter struct {
	name    string
	targets []linker.Target
}

func (f fakeSyncAdapter) Name() string { return f.name }

func (f fakeSyncAdapter) Sync(_ context.Context, _, _ string) (syncer.SyncResult, error) {
	return syncer.SyncResult{Targets: f.targets, Cursor: "sync-v1"}, nil
}

func startTestHarness(t *testing.T, adapters ...syncer.Adapter) *testHarness {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()

	catStore, err := sqlite.Open(ctx, filepath.Join(dir, "catalogs.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = catStore.Close() })

	ctxStore, err := contextstore.OpenSQLite(ctx, filepath.Join(dir, "context.db"))
	if err != nil {
		t.Fatalf("contextstore.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = ctxStore.Close() })

	eng := linker.NewEngine(linker.EngineOptions{
		Store:        catStore,
		ContextStore: ctxStore,
	})
	coord, err := syncer.New(syncer.Config{
		Engine:   eng,
		Adapters: adapters,
	})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}

	srv, err := api.New(api.Config{
		Engine:          eng,
		Store:           catStore,
		ContextStore:    ctxStore,
		Coordinator:     coord,
		Token:           forgeauth.StaticToken(testBearerToken),
		Timeout:         10 * time.Second,
		SyncTimeout:     10 * time.Second,
		MaxCatalogs:     4,
		MaxMessageBytes: 1 << 20,
		MaxBodyBytes:    1 << 20,
	})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	grpcServer := grpc.NewServer(srv.GRPCOptions()...)
	pb.RegisterLinkerServiceServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = lis.Close()
	})

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	restHandler, err := srv.REST(ctx)
	if err != nil {
		t.Fatalf("srv.REST: %v", err)
	}
	httpSrv := httptest.NewServer(restHandler)
	t.Cleanup(httpSrv.Close)

	return &testHarness{
		grpcClient: pb.NewLinkerServiceClient(conn),
		httpServer: httpSrv,
		server:     srv,
	}
}

func authCtx(ctx context.Context) context.Context {
	return metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+testBearerToken))
}

type restResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func doREST(t *testing.T, url, method, token string, body any) restResponse {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal REST body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return restResponse{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), Body: data}
}

func TestGRPCAndRESTAuthAndSizeLimits(t *testing.T) {
	h := startTestHarness(t)
	ctx := context.Background()

	// Unauthenticated gRPC rejected before handler.
	_, err := h.grpcClient.ListCatalogs(ctx, &pb.ListCatalogsRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated gRPC code = %v, want Unauthenticated", status.Code(err))
	}

	// Wrong token gRPC rejected.
	badCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer wrong"))
	_, err = h.grpcClient.ListCatalogs(badCtx, &pb.ListCatalogsRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong-token gRPC code = %v, want Unauthenticated", status.Code(err))
	}

	// Unauthenticated REST rejected with 401 and no-store headers.
	resp := doREST(t, h.httpServer.URL+"/v1/catalogs", http.MethodGet, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated REST status = %d, want 401", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %+v", resp.Header)
	}

	// Oversized control-plane gRPC request rejected with ResourceExhausted.
	_, err = h.grpcClient.CreateCatalog(authCtx(ctx), &pb.CreateCatalogRequest{
		Name: strings.Repeat("a", api.SmallRequestBytes+128),
	})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("oversized gRPC code = %v, want ResourceExhausted", status.Code(err))
	}

	// Oversized REST control-plane body rejected with 429 (ResourceExhausted).
	resp = doREST(t, h.httpServer.URL+"/v1/catalogs", http.MethodPost, testBearerToken, map[string]any{
		"name": strings.Repeat("a", api.SmallRequestBytes+256),
	})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("oversized REST status = %d, want 429", resp.StatusCode)
	}

	// Unknown JSON field rejected strictly.
	resp = doREST(t, h.httpServer.URL+"/v1/catalogs", http.MethodPost, testBearerToken, map[string]any{
		"name":    "valid",
		"unknown": true,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown JSON field status = %d, want 400", resp.StatusCode)
	}
}

func TestGRPCCatalogLinkingWriteBackAndWebQueries(t *testing.T) {
	syncedTarget := linker.Target{
		ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/r59q/forge-tools", Ref: "340"},
		Title:      "Linker service",
		WebURL:     "https://github.com/r59q/forge-tools/issues/340",
		Connection: "github",
		Forge:      "github",
		Repository: "r59q/forge-tools",
	}
	h := startTestHarness(t, fakeSyncAdapter{name: "issues", targets: []linker.Target{syncedTarget}})
	ctx := authCtx(context.Background())

	// Create catalog and verify duplicate -> AlreadyExists.
	created, err := h.grpcClient.CreateCatalog(ctx, &pb.CreateCatalogRequest{Name: "main"})
	if err != nil || created.GetCatalog().GetName() != "main" {
		t.Fatalf("CreateCatalog = (%+v, %v)", created, err)
	}
	if _, err := h.grpcClient.CreateCatalog(ctx, &pb.CreateCatalogRequest{Name: "main"}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("duplicate CreateCatalog code = %v, want AlreadyExists", status.Code(err))
	}

	// Upsert manual concept target.
	upserted, err := h.grpcClient.UpsertTargets(ctx, &pb.UpsertTargetsRequest{
		Catalog: "main",
		Targets: []*pb.Target{{
			Id:      &pb.NodeID{Kind: "concept", Concept: "heading:linking"},
			Title:   "Linking",
			Aliases: []string{"auto-linker"},
		}},
	})
	if err != nil || upserted.GetCatalog().GetTargets() != 1 {
		t.Fatalf("UpsertTargets = (%+v, %v)", upserted, err)
	}

	// Trigger sync and verify status & cursor.
	syncResp, err := h.grpcClient.TriggerSync(ctx, &pb.TriggerSyncRequest{Catalog: "main"})
	if err != nil || syncResp.GetStatus().GetState() != syncer.StateSucceeded || len(syncResp.GetStatus().GetSources()) != 1 {
		t.Fatalf("TriggerSync = (%+v, %v)", syncResp, err)
	}
	if syncResp.GetStatus().GetSources()[0].GetCursor() != "sync-v1" {
		t.Fatalf("sync cursor = %q, want sync-v1", syncResp.GetStatus().GetSources()[0].GetCursor())
	}

	// ListTargets sees both manual concept and synced issue.
	listed, err := h.grpcClient.ListTargets(ctx, &pb.ListTargetsRequest{Catalog: "main"})
	if err != nil || len(listed.GetTargets()) != 2 {
		t.Fatalf("ListTargets = (%d, %v), want 2", len(listed.GetTargets()), err)
	}

	// Link against catalog with write-back to forge-context.
	srcNode := &pb.Node{
		Id:    &pb.NodeID{Kind: "file", Repository: "gh/r59q/forge-tools", Path: "docs/design.md"},
		Label: "Design Doc",
	}
	linkResp, err := h.grpcClient.Link(ctx, &pb.LinkRequest{
		Options: &pb.LinkOptions{
			Text:            "Track #340 for the auto-linker and [[Missing]].",
			Scope:           &pb.Scope{Catalogs: []string{"main"}},
			DestinationMode: "web_url",
			Source:          srcNode,
			WriteBack:       true,
		},
	})
	if err != nil {
		t.Fatalf("Link: %v", err)
	}
	if !strings.Contains(linkResp.GetRendered(), "[#340](https://github.com/r59q/forge-tools/issues/340)") ||
		!strings.Contains(linkResp.GetRendered(), "[auto-linker](forge://concept/heading:linking)") {
		t.Fatalf("unexpected rendered output: %s", linkResp.GetRendered())
	}
	if len(linkResp.GetUnresolvedRefs()) != 1 || linkResp.GetUnresolvedRefs()[0].GetRawRef() != "Missing" {
		t.Fatalf("unexpected unresolved refs: %+v", linkResp.GetUnresolvedRefs())
	}

	// Verify ForwardLinks, Backlinks (by canonical URI!), DirectView, and ExpandedView.
	fwd, err := h.grpcClient.GetForwardLinks(ctx, &pb.GetForwardLinksRequest{Node: srcNode.GetId()})
	if err != nil || len(fwd.GetLinks()) != 2 {
		t.Fatalf("GetForwardLinks = (%d, %v), want 2", len(fwd.GetLinks()), err)
	}
	issueURI := "forge://issue/gh%2Fr59q%2Fforge-tools/340"
	back, err := h.grpcClient.GetBacklinks(ctx, &pb.GetBacklinksRequest{
		Node: &pb.NodeID{Uri: issueURI},
	})
	if err != nil || len(back.GetLinks()) != 1 || back.GetLinks()[0].GetFrom().GetLabel() != "Design Doc" ||
		back.GetLinks()[0].GetLink().GetOccurrence().GetExcerpt() == "" {
		t.Fatalf("GetBacklinks = (%+v, %v)", back, err)
	}

	direct, err := h.grpcClient.GetDirectView(ctx, &pb.GetDirectViewRequest{Focus: &pb.NodeID{Uri: issueURI}})
	if err != nil || !direct.GetFound() || len(direct.GetNodes()) != 2 || len(direct.GetLinks()) != 1 {
		t.Fatalf("GetDirectView = (%+v, %v)", direct, err)
	}
	expanded, err := h.grpcClient.GetExpandedView(ctx, &pb.GetExpandedViewRequest{
		Focus:    &pb.NodeID{Uri: issueURI},
		MaxDepth: 2,
	})
	if err != nil || !expanded.GetFound() || len(expanded.GetNodes()) != 3 || len(expanded.GetLinks()) != 2 {
		t.Fatalf("GetExpandedView = (%+v, %v)", expanded, err)
	}

	// Delete target by canonical URI and delete catalog.
	delTargets, err := h.grpcClient.DeleteTargets(ctx, &pb.DeleteTargetsRequest{
		Catalog: "main",
		Ids:     []*pb.NodeID{{Uri: issueURI}},
	})
	if err != nil || delTargets.GetCatalog().GetTargets() != 1 {
		t.Fatalf("DeleteTargets = (%+v, %v)", delTargets, err)
	}
	if _, err := h.grpcClient.DeleteCatalog(ctx, &pb.DeleteCatalogRequest{Name: "main"}); err != nil {
		t.Fatalf("DeleteCatalog: %v", err)
	}
	if _, err := h.grpcClient.GetCatalog(ctx, &pb.GetCatalogRequest{Name: "main"}); status.Code(err) != codes.NotFound {
		t.Fatalf("GetCatalog after delete code = %v, want NotFound", status.Code(err))
	}
}

func TestRESTInlineCatalogWriteBackAndBacklinks(t *testing.T) {
	h := startTestHarness(t)

	// Inline linking over REST with write-back.
	resp := doREST(t, h.httpServer.URL+"/v1/link:inline", http.MethodPost, testBearerToken, map[string]any{
		"options": map[string]any{
			"text":      "Review #42 in `NodeID`.",
			"writeBack": true,
			"source": map[string]any{
				"id":    map[string]any{"uri": "forge://file/gh%2Fr59q%2Fforge-tools/README.md"},
				"label": "README",
			},
		},
		"targets": []map[string]any{
			{
				"id":         map[string]any{"kind": "issue", "repository": "gh/r59q/forge-tools", "ref": "42"},
				"title":      "Forge-linker",
				"repository": "r59q/forge-tools",
			},
			{
				"id":    map[string]any{"kind": "symbol", "repository": "gh/r59q/forge-tools", "path": "node.go", "ref": "NodeID"},
				"title": "NodeID",
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("REST LinkInline status = %d body=%s", resp.StatusCode, string(resp.Body))
	}
	var inlineOut struct {
		Rendered    string `json:"rendered"`
		Annotations []any  `json:"annotations"`
	}
	if err := json.Unmarshal(resp.Body, &inlineOut); err != nil {
		t.Fatalf("unmarshal LinkInline response: %v", err)
	}
	if !strings.Contains(inlineOut.Rendered, "[#42](forge://issue/gh%2Fr59q%2Fforge-tools/42)") ||
		!strings.Contains(inlineOut.Rendered, "[`NodeID`](forge://symbol/gh%2Fr59q%2Fforge-tools/node.go#NodeID)") ||
		len(inlineOut.Annotations) != 2 {
		t.Fatalf("unexpected REST LinkInline response: %+v", inlineOut)
	}

	// Query backlinks over REST.
	resp = doREST(t, h.httpServer.URL+"/v1/web:backlinks", http.MethodPost, testBearerToken, map[string]any{
		"node": map[string]any{"uri": "forge://issue/gh%2Fr59q%2Fforge-tools/42"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("REST Backlinks status = %d body=%s", resp.StatusCode, string(resp.Body))
	}
	var backOut struct {
		Links []struct {
			From struct {
				Label string `json:"label"`
			} `json:"from"`
			Link struct {
				Occurrence struct {
					Excerpt string `json:"excerpt"`
				} `json:"occurrence"`
			} `json:"link"`
		} `json:"links"`
	}
	if err := json.Unmarshal(resp.Body, &backOut); err != nil {
		t.Fatalf("unmarshal Backlinks: %v", err)
	}
	if len(backOut.Links) != 1 || backOut.Links[0].From.Label != "README" || backOut.Links[0].Link.Occurrence.Excerpt == "" {
		t.Fatalf("unexpected REST backlinks: %+v", backOut)
	}

	// Create catalog + upsert + sync status over REST.
	resp = doREST(t, h.httpServer.URL+"/v1/catalogs", http.MethodPost, testBearerToken, map[string]any{"name": "rest-cat"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("REST CreateCatalog status = %d", resp.StatusCode)
	}
	resp = doREST(t, h.httpServer.URL+"/v1/catalogs/rest-cat/sync", http.MethodGet, testBearerToken, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"state":"idle"`) {
		t.Fatalf("REST GetSyncStatus = (%d, %s)", resp.StatusCode, string(resp.Body))
	}
}
