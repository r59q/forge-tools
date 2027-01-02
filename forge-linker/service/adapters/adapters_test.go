package adapters_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/r59q/forge-tools/forge-checkouts/service/checkoutspb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-evidence/library/evidence"
	"github.com/r59q/forge-tools/forge-evidence/library/folder"
	"github.com/r59q/forge-tools/forge-evidence/library/storage"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/library/sqlite"
	"github.com/r59q/forge-tools/forge-linker/service/adapters"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
	"github.com/r59q/forge-tools/forge-reactor/service/reactorpb"
	"github.com/r59q/forge-tools/forge-repositories/service/repositoriespb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testUpstreamToken = "upstream-secret-token"

func requireAuth(ctx context.Context) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing metadata")
	}
	vals := md.Get("authorization")
	if len(vals) == 0 || vals[0] != "Bearer "+testUpstreamToken {
		return status.Error(codes.Unauthenticated, "invalid token")
	}
	return nil
}

func startFakeGRPC(t *testing.T, register func(*grpc.Server)) *grpc.ClientConn {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	srv := grpc.NewServer()
	register(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func listCatalogTargets(t *testing.T, catStore *sqlite.Store, catalog string) []linker.Target {
	t.Helper()
	targets, err := catStore.ListTargets(context.Background(), []string{catalog}, linker.TargetFilter{})
	if err != nil {
		t.Fatalf("ListTargets(%s): %v", catalog, err)
	}
	return targets
}

func openTestStores(t *testing.T) (*linker.Engine, *sqlite.Store, contextstore.Store) {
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
	eng := linker.NewEngine(linker.EngineOptions{Store: catStore, ContextStore: ctxStore})
	return eng, catStore, ctxStore
}

type fakeReposServer struct {
	repositoriespb.UnimplementedRepositoriesServiceServer
	mu       sync.Mutex
	repos    []*repositoriespb.Repository
	branches map[string][]*repositoriespb.Branch
	tags     map[string][]*repositoriespb.Tag
	calls    atomic.Int32
}

func (f *fakeReposServer) ListRepositories(
	ctx context.Context,
	_ *repositoriespb.ListRepositoriesRequest,
) (*repositoriespb.ListRepositoriesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return &repositoriespb.ListRepositoriesResponse{Repositories: f.repos}, nil
}

func (f *fakeReposServer) ListBranches(
	ctx context.Context,
	req *repositoriespb.ListBranchesRequest,
) (*repositoriespb.ListBranchesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return &repositoriespb.ListBranchesResponse{Branches: f.branches[req.GetSource()+"/"+req.GetPath()]}, nil
}

func (f *fakeReposServer) ListTags(
	ctx context.Context,
	req *repositoriespb.ListTagsRequest,
) (*repositoriespb.ListTagsResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return &repositoriespb.ListTagsResponse{Tags: f.tags[req.GetSource()+"/"+req.GetPath()]}, nil
}

type fakeIssuesServer struct {
	issuespb.UnimplementedIssuesServiceServer
	mu     sync.Mutex
	issues []*issuespb.Issue
	calls  atomic.Int32
}

func (f *fakeIssuesServer) ListIssues(
	ctx context.Context,
	req *issuespb.ListIssuesRequest,
) (*issuespb.ListIssuesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*issuespb.Issue
	for _, iss := range f.issues {
		if req.GetSource() != "" && iss.GetSource().GetId() != req.GetSource() {
			continue
		}
		if req.GetRepository() != "" && !strings.EqualFold(iss.GetRepository(), req.GetRepository()) {
			continue
		}
		out = append(out, iss)
	}
	return &issuespb.ListIssuesResponse{Issues: out}, nil
}

func (f *fakeIssuesServer) GetIssue(
	ctx context.Context,
	req *issuespb.GetIssueRequest,
) (*issuespb.GetIssueResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, iss := range f.issues {
		if req.GetSource() != "" && iss.GetSource().GetId() != req.GetSource() {
			continue
		}
		if strings.EqualFold(iss.GetRepository(), req.GetRepository()) && iss.GetNumber() == req.GetNumber() {
			return &issuespb.GetIssueResponse{Issue: iss}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "issue not found")
}

type fakeCheckoutsServer struct {
	checkoutspb.UnimplementedCheckoutsServiceServer
	mu        sync.Mutex
	checkouts []*checkoutspb.Checkout
}

func (f *fakeCheckoutsServer) ListCheckouts(
	ctx context.Context,
	_ *checkoutspb.ListCheckoutsRequest,
) (*checkoutspb.ListCheckoutsResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return &checkoutspb.ListCheckoutsResponse{Checkouts: f.checkouts}, nil
}

type fakeReactorServer struct {
	reactorpb.UnimplementedReactorServiceServer
	mu     sync.Mutex
	events []*reactorpb.Event
}

func (f *fakeReactorServer) ListEvents(
	ctx context.Context,
	_ *reactorpb.ListEventsRequest,
) (*reactorpb.ListEventsResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return &reactorpb.ListEventsResponse{Events: f.events}, nil
}

func TestRepositoriesAndIssuesSyncUpdateDeleteAndIsolation(t *testing.T) {
	ctx := context.Background()
	eng, catStore, _ := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "gh-cat"); err != nil {
		t.Fatalf("CreateCatalog gh-cat: %v", err)
	}
	if err := eng.CreateCatalog(ctx, "fj-cat"); err != nil {
		t.Fatalf("CreateCatalog fj-cat: %v", err)
	}

	fakeRepos := &fakeReposServer{
		repos: []*repositoriespb.Repository{
			{
				Source:        &repositoriespb.SourceInfo{Id: "gh", Kind: "github"},
				Path:          "acme/web",
				Name:          "web",
				WebUrl:        "https://github.com/acme/web",
				DefaultBranch: "main",
			},
			{
				Source: &repositoriespb.SourceInfo{Id: "fj", Kind: "forgejo"},
				Path:   "local/ops",
				Name:   "ops",
				WebUrl: "https://forge.local/local/ops",
			},
		},
		branches: map[string][]*repositoriespb.Branch{
			"gh/acme/web":  {{Name: "main", Default: true, Sha: "1111111"}, {Name: "feat/old", Sha: "2222222"}},
			"fj/local/ops": {{Name: "master", Default: true}},
		},
		tags: map[string][]*repositoriespb.Tag{
			"gh/acme/web": {{Name: "v1.0.0", Sha: "1111111"}},
		},
	}
	fakeIssues := &fakeIssuesServer{
		issues: []*issuespb.Issue{
			{
				Source:     &issuespb.SourceInfo{Id: "gh", Kind: "github"},
				Repository: "acme/web",
				Number:     10,
				Title:      "Initial title",
				State:      "open",
				WebUrl:     "https://github.com/acme/web/issues/10",
			},
			{
				Source:     &issuespb.SourceInfo{Id: "gh", Kind: "github"},
				Repository: "acme/web",
				Number:     11,
				Title:      "To be deleted",
				State:      "open",
			},
			{
				Source:     &issuespb.SourceInfo{Id: "fj", Kind: "forgejo"},
				Repository: "local/ops",
				Number:     5,
				Title:      "Forgejo issue",
				State:      "open",
			},
		},
	}

	conn := startFakeGRPC(t, func(s *grpc.Server) {
		repositoriespb.RegisterRepositoriesServiceServer(s, fakeRepos)
		issuespb.RegisterIssuesServiceServer(s, fakeIssues)
	})
	tok := forgeauth.StaticToken(testUpstreamToken)
	scopes := map[string]adapters.CatalogScope{
		"gh-cat": {Connections: []string{"gh"}},
		"fj-cat": {Connections: []string{"fj"}},
	}

	repoAdapter := adapters.NewRepositories(adapters.RepositoriesConfig{
		Client:        repositoriespb.NewRepositoriesServiceClient(conn),
		Token:         tok,
		CatalogScopes: scopes,
	})
	issueAdapter := adapters.NewIssues(adapters.IssuesConfig{
		Client:        issuespb.NewIssuesServiceClient(conn),
		Token:         tok,
		Repos:         repoAdapter,
		CatalogScopes: scopes,
	})

	coord, err := syncer.New(syncer.Config{
		Engine:   eng,
		Adapters: []syncer.Adapter{repoAdapter, issueAdapter},
	})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}

	// Sync both catalogs and verify multi-catalog isolation.
	stGH, err := coord.SyncCatalog(ctx, "gh-cat", nil)
	if err != nil || stGH.State != syncer.StateSucceeded {
		t.Fatalf("SyncCatalog gh-cat = (%+v, %v)", stGH, err)
	}
	stFJ, err := coord.SyncCatalog(ctx, "fj-cat", nil)
	if err != nil || stFJ.State != syncer.StateSucceeded {
		t.Fatalf("SyncCatalog fj-cat = (%+v, %v)", stFJ, err)
	}

	ghTargets := listCatalogTargets(t, catStore, "gh-cat")
	// Expect: 1 repo + 2 branches + 1 tag + 2 issues = 6 targets, all connection=="gh".
	if len(ghTargets) != 6 {
		t.Fatalf("gh-cat targets = %d, want 6 (%+v)", len(ghTargets), ghTargets)
	}
	for _, tgt := range ghTargets {
		if tgt.Connection != "gh" {
			t.Fatalf("gh-cat leaked target from connection %q", tgt.Connection)
		}
	}

	fjTargets := listCatalogTargets(t, catStore, "fj-cat")
	// Expect: 1 repo + 1 branch + 1 issue = 3 targets, all connection=="fj".
	if len(fjTargets) != 3 {
		t.Fatalf("fj-cat targets = %d, want 3", len(fjTargets))
	}
	for _, tgt := range fjTargets {
		if tgt.Connection != "fj" {
			t.Fatalf("fj-cat leaked target from connection %q", tgt.Connection)
		}
	}

	// Update issue #10 title, delete issue #11 and branch feat/old, then re-sync gh-cat.
	fakeRepos.mu.Lock()
	fakeRepos.branches["gh/acme/web"] = []*repositoriespb.Branch{{Name: "main", Default: true, Sha: "1111111"}}
	fakeRepos.mu.Unlock()
	fakeIssues.mu.Lock()
	fakeIssues.issues[0].Title = "Updated title"
	fakeIssues.issues = []*issuespb.Issue{fakeIssues.issues[0], fakeIssues.issues[2]}
	fakeIssues.mu.Unlock()

	if _, err := coord.SyncCatalog(ctx, "gh-cat", nil); err != nil {
		t.Fatalf("re-sync gh-cat: %v", err)
	}
	ghTargets = listCatalogTargets(t, catStore, "gh-cat")
	// Expect: 1 repo + 1 branch + 1 tag + 1 issue = 4 targets.
	if len(ghTargets) != 4 {
		t.Fatalf("gh-cat targets after delete = %d, want 4", len(ghTargets))
	}
	for _, tgt := range ghTargets {
		if tgt.ID.Ref == "11" || tgt.ID.Ref == "feat/old" {
			t.Fatalf("stale target not cleaned up: %+v", tgt.ID)
		}
		if tgt.ID.Kind == contextmap.KindIssue && tgt.ID.Ref == "10" && tgt.Title != "Updated title" {
			t.Fatalf("issue #10 title = %q, want Updated title", tgt.Title)
		}
	}
}

func TestCheckoutSymbolsConceptsAndEvidenceAdapters(t *testing.T) {
	ctx := context.Background()
	eng, catStore, ctxStore := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "work"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	// Build a mounted checkout root with copies/chk-1 and a secret outside file.
	mountRoot := t.TempDir()
	copiesDir := filepath.Join(mountRoot, "copies")
	chkDir := filepath.Join(copiesDir, "chk-1")
	outsideFile := filepath.Join(mountRoot, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	writeFixtureFile(t, chkDir, "pkg/billing.go", "package pkg\n\ntype Invoice struct{}\n\nfunc (Invoice) Total() int { return 1 }\n")
	writeFixtureFile(t, chkDir, "pkg/helper.go", "package pkg\n\nfunc FormatTotal(v int) string { return \"\" }\n")
	writeFixtureFile(t, chkDir, "docs/a.md", "# Billing\n\nBilling domain overview.\n")
	writeFixtureFile(t, chkDir, "docs/b.md", "# Billing\n\nBilling retry policy.\n")
	writeFixtureFile(t, chkDir, "node_modules/ignored.js", "function Ignored() {}\n")
	writeFixtureFile(t, chkDir, ".git", "gitdir: /data/repos/acme/worktrees/chk-1\n")
	writeFixtureFile(t, chkDir, "sub/.git/HEAD", "ref: refs/heads/main\n")
	_ = os.Symlink(outsideFile, filepath.Join(chkDir, "escape-link.go"))

	// Write a real forge-evidence entry via folder.Store.
	evStore, err := folder.Open(chkDir, evidence.Limits{})
	if err != nil {
		t.Fatalf("folder.Open: %v", err)
	}
	t.Cleanup(func() { _ = evStore.Close() })
	const commitSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	if _, err := evStore.Add(ctx, storage.Draft{
		Name:    "billing-tests",
		Title:   "Billing unit tests pass",
		Kind:    evidence.KindTestResult,
		Subject: evidence.Subject{Commit: commitSHA, Path: "pkg/billing.go"},
		Files:   []storage.Content{{Name: "go-test.log", Data: []byte("PASS\n")}},
	}); err != nil {
		t.Fatalf("evStore.Add: %v", err)
	}

	// Fake forge-checkouts reporting a valid checkout and an escaping path that must be rejected.
	fakeChk := &fakeCheckoutsServer{
		checkouts: []*checkoutspb.Checkout{
			{
				Id:         "chk-1",
				State:      "ready",
				Location:   "/reported/copies/chk-1",
				Repository: &checkoutspb.Repository{Source: "gh", Path: "acme/billing"},
			},
			{
				Id:         "chk-escape",
				State:      "ready",
				Location:   "/reported/copies/../../etc",
				Repository: &checkoutspb.Repository{Source: "gh", Path: "acme/evil"},
			},
			{
				Id:         "chk-failed",
				State:      "failed",
				Location:   "/reported/copies/chk-failed",
				Repository: &checkoutspb.Repository{Source: "gh", Path: "acme/failed"},
			},
		},
	}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		checkoutspb.RegisterCheckoutsServiceServer(s, fakeChk)
	})
	lister := &adapters.RemoteCheckouts{
		Client: checkoutspb.NewCheckoutsServiceClient(conn),
		Token:  forgeauth.StaticToken(testUpstreamToken),
		Root:   adapters.CheckoutRoot{Local: copiesDir, Reported: "/reported/copies"},
	}

	symAdapter := adapters.NewSymbols(adapters.SymbolsConfig{Checkouts: lister, MaxParses: 2})
	t.Cleanup(func() { _ = symAdapter.Close(ctx) })

	coord, err := syncer.New(syncer.Config{
		Engine: eng,
		Adapters: []syncer.Adapter{
			adapters.NewCheckouts(adapters.CheckoutsConfig{Checkouts: lister}),
			symAdapter,
			adapters.NewConcepts(adapters.ConceptsConfig{Checkouts: lister, ContextStore: ctxStore}),
			adapters.NewEvidence(adapters.EvidenceConfig{Checkouts: lister}),
		},
	})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}

	st, err := coord.SyncCatalog(ctx, "work", nil)
	if err != nil || st.State != syncer.StateSucceeded {
		t.Fatalf("SyncCatalog work = (%+v, %v)", st, err)
	}

	targets := listCatalogTargets(t, catStore, "work")

	var hasFile, hasFolder, hasInvoiceSym, hasTotalMethod, hasBillingConcept, hasEvidence bool
	for _, tgt := range targets {
		if strings.Contains(tgt.ID.Path, "escape-link") || strings.Contains(tgt.ID.Path, "node_modules") ||
			strings.Contains(tgt.ID.Path, ".git") || tgt.Repository == "acme/evil" {
			t.Fatalf("unsafe or ignored entry indexed: %+v", tgt)
		}
		switch tgt.ID.Kind {
		case contextmap.KindFile:
			if tgt.ID.Path == "pkg/billing.go" {
				hasFile = true
			}
		case contextmap.KindFolder:
			if tgt.ID.Path == "pkg" {
				hasFolder = true
			}
		case contextmap.KindSymbol:
			if tgt.ID.Ref == "Invoice" {
				hasInvoiceSym = true
			}
			if tgt.ID.Ref == "Total" {
				hasTotalMethod = true
			}
		case contextmap.KindConcept:
			if strings.EqualFold(tgt.Title, "Billing") {
				hasBillingConcept = true
			}
		case contextmap.KindEvidence:
			if tgt.ID.Ref == commitSHA+"/billing-tests" && tgt.Title == "Billing unit tests pass" {
				hasEvidence = true
			}
		}
	}
	if !hasFile || !hasFolder || !hasInvoiceSym || !hasTotalMethod || !hasBillingConcept || !hasEvidence {
		t.Fatalf("missing expected targets: file=%v folder=%v invoice=%v total=%v concept=%v evidence=%v",
			hasFile, hasFolder, hasInvoiceSym, hasTotalMethod, hasBillingConcept, hasEvidence)
	}

	// Verify concept support links were persisted into forge-context.
	fwd, err := ctxStore.ForwardLinks(ctx, contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:billing"}, contextstore.LinkQuery{})
	if err != nil || len(fwd) != 2 {
		t.Fatalf("concept ForwardLinks = (%d, %v), want 2", len(fwd), err)
	}

	// Delete pkg/helper.go and re-sync checkouts + symbols; verify stale targets disappear.
	if err := os.Remove(filepath.Join(chkDir, "pkg/helper.go")); err != nil {
		t.Fatalf("remove helper.go: %v", err)
	}
	if _, err := coord.SyncCatalog(ctx, "work", []string{"checkouts", "symbols"}); err != nil {
		t.Fatalf("re-sync after file delete: %v", err)
	}
	targets = listCatalogTargets(t, catStore, "work")
	for _, tgt := range targets {
		if tgt.ID.Path == "pkg/helper.go" || tgt.ID.Ref == "FormatTotal" {
			t.Fatalf("deleted file/symbol still in catalog: %+v", tgt.ID)
		}
	}
}

func TestReactorEventRoutingDedupIsolationAndPoller(t *testing.T) {
	ctx := context.Background()
	eng, catStore, _ := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "gh-cat"); err != nil {
		t.Fatalf("CreateCatalog gh-cat: %v", err)
	}
	if err := eng.CreateCatalog(ctx, "fj-cat"); err != nil {
		t.Fatalf("CreateCatalog fj-cat: %v", err)
	}

	if got := adapters.SourcesForEvent("forge.issue.opened"); len(got) != 1 || got[0] != "issues" {
		t.Fatalf("SourcesForEvent(issue) = %v", got)
	}
	if got := adapters.SourcesForEvent("forge.pull_request.opened"); len(got) != 1 || got[0] != "changes" {
		t.Fatalf("SourcesForEvent(pull_request) = %v", got)
	}
	if got := adapters.SourcesForEvent("unknown.event"); len(got) != 0 {
		t.Fatalf("SourcesForEvent(unknown) = %v, want empty", got)
	}

	fakeRepos := &fakeReposServer{
		repos: []*repositoriespb.Repository{
			{Source: &repositoriespb.SourceInfo{Id: "gh", Kind: "github"}, Path: "acme/web"},
			{Source: &repositoriespb.SourceInfo{Id: "fj", Kind: "forgejo"}, Path: "local/ops"},
		},
	}
	fakeIssues := &fakeIssuesServer{
		issues: []*issuespb.Issue{
			{Source: &issuespb.SourceInfo{Id: "gh", Kind: "github"}, Repository: "acme/web", Number: 1, Title: "GH one"},
			{Source: &issuespb.SourceInfo{Id: "fj", Kind: "forgejo"}, Repository: "local/ops", Number: 2, Title: "FJ two"},
		},
	}
	fakeReactor := &fakeReactorServer{
		events: []*reactorpb.Event{
			{Id: "ev-2", Type: "forge.branch.updated", Connection: "fj", Repository: "local/ops"},
			{Id: "ev-1", Type: "forge.issue.opened", Connection: "gh", Repository: "acme/web"},
		},
	}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		repositoriespb.RegisterRepositoriesServiceServer(s, fakeRepos)
		issuespb.RegisterIssuesServiceServer(s, fakeIssues)
		reactorpb.RegisterReactorServiceServer(s, fakeReactor)
	})
	tok := forgeauth.StaticToken(testUpstreamToken)
	scopes := map[string]adapters.CatalogScope{
		"gh-cat": {Connections: []string{"gh"}},
		"fj-cat": {Connections: []string{"fj"}},
	}
	repoAdapter := adapters.NewRepositories(adapters.RepositoriesConfig{
		Client: repositoriespb.NewRepositoriesServiceClient(conn), Token: tok, CatalogScopes: scopes,
	})
	issueAdapter := adapters.NewIssues(adapters.IssuesConfig{
		Client: issuespb.NewIssuesServiceClient(conn), Token: tok, CatalogScopes: scopes,
	})
	coord, err := syncer.New(syncer.Config{
		Engine:   eng,
		Adapters: []syncer.Adapter{repoAdapter, issueAdapter},
	})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}

	handler := adapters.NewReactorHandler(adapters.ReactorConfig{
		Coordinator:   coord,
		Engine:        eng,
		CatalogScopes: scopes,
	})

	// Deliver JSON issue event for gh; only gh-cat should sync issues, fj-cat untouched.
	rawJSON, _ := json.Marshal(reactor.Event{
		ID:         "ev-json-1",
		Type:       "forge.issue.updated",
		Connection: "gh",
		Repository: "acme/web",
	})
	synced, err := handler.HandleJSON(ctx, rawJSON)
	if err != nil || synced != 1 {
		t.Fatalf("HandleJSON = (%d, %v), want (1, nil)", synced, err)
	}
	if fakeRepos.calls.Load() != 0 {
		t.Fatalf("issue event unexpectedly synced repositories (%d calls)", fakeRepos.calls.Load())
	}
	ghTargets := listCatalogTargets(t, catStore, "gh-cat")
	fjTargets := listCatalogTargets(t, catStore, "fj-cat")
	if len(ghTargets) != 1 || len(fjTargets) != 0 {
		t.Fatalf("isolation failed: gh=%d fj=%d", len(ghTargets), len(fjTargets))
	}

	// Duplicate event ID must be ignored.
	synced, err = handler.HandleJSON(ctx, rawJSON)
	if err != nil || synced != 0 {
		t.Fatalf("duplicate HandleJSON = (%d, %v), want (0, nil)", synced, err)
	}

	// Poller processes ev-1 (gh issue) and ev-2 (fj branch -> repositories) and deduplicates on second poll.
	poller := adapters.NewReactorPoller(adapters.ReactorPollerConfig{
		Client:  reactorpb.NewReactorServiceClient(conn),
		Token:   tok,
		Handler: handler,
	})
	n, err := poller.PollOnce(ctx)
	if err != nil || n != 2 {
		t.Fatalf("PollOnce(1) = (%d, %v), want (2, nil)", n, err)
	}
	fjTargets = listCatalogTargets(t, catStore, "fj-cat")
	if len(fjTargets) != 1 || fjTargets[0].ID.Kind != contextmap.KindRepository {
		t.Fatalf("fj-cat after branch event = %+v, want 1 repository target", fjTargets)
	}
	n, err = poller.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PollOnce(2) = (%d, %v), want (0, nil)", n, err)
	}
}

func TestUnconfiguredAdaptersSkipCleanly(t *testing.T) {
	ctx := context.Background()
	for _, adapter := range []syncer.Adapter{
		adapters.NewRepositories(adapters.RepositoriesConfig{}),
		adapters.NewIssues(adapters.IssuesConfig{}),
		adapters.NewChanges(adapters.ChangesConfig{}),
		adapters.NewPipelines(adapters.PipelinesConfig{}),
		adapters.NewCheckouts(adapters.CheckoutsConfig{}),
		adapters.NewSymbols(adapters.SymbolsConfig{}),
		adapters.NewConcepts(adapters.ConceptsConfig{}),
		adapters.NewEvidence(adapters.EvidenceConfig{}),
	} {
		res, err := adapter.Sync(ctx, "main", "")
		if err != nil || len(res.Targets) != 0 {
			t.Fatalf("unconfigured %s.Sync = (%+v, %v), want empty nil", adapter.Name(), res, err)
		}
	}
}

func writeFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}
