package adapters_test

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-actions/service/actionspb"
	"github.com/r59q/forge-tools/forge-changes/service/changespb"
	"github.com/r59q/forge-tools/forge-code/service/codepb"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/adapters"
	"github.com/r59q/forge-tools/forge-linker/service/api"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type fakeChangesServer struct {
	changespb.UnimplementedChangesServiceServer
	mu       sync.Mutex
	changes  []*changespb.ChangeRequest
	getCalls atomic.Int32
}

func (f *fakeChangesServer) ListChanges(
	ctx context.Context,
	req *changespb.ListChangesRequest,
) (*changespb.ListChangesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*changespb.ChangeRequest
	for _, ch := range f.changes {
		if req.GetSource() != "" && ch.GetRef().GetSource() != req.GetSource() {
			continue
		}
		if strings.EqualFold(ch.GetRef().GetRepository(), req.GetRepository()) {
			out = append(out, ch)
		}
	}
	return &changespb.ListChangesResponse{Changes: out}, nil
}

func (f *fakeChangesServer) GetChange(
	ctx context.Context,
	req *changespb.GetChangeRequest,
) (*changespb.GetChangeResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.getCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ch := range f.changes {
		if req.GetSource() != "" && ch.GetRef().GetSource() != req.GetSource() {
			continue
		}
		if strings.EqualFold(ch.GetRef().GetRepository(), req.GetRepository()) && ch.GetRef().GetNumber() == req.GetNumber() {
			return &changespb.GetChangeResponse{Change: ch}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "change not found")
}

type fakeCodeServer struct {
	codepb.UnimplementedCodeServiceServer
	mu           sync.Mutex
	commits      map[string]*codepb.Commit
	getCalls     atomic.Int32
	historyCalls atomic.Int32
}

func (f *fakeCodeServer) GetCommit(
	ctx context.Context,
	req *codepb.GetCommitRequest,
) (*codepb.GetCommitResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.getCalls.Add(1)
	rev := req.GetRevision()
	if len(rev) != 40 && len(rev) != 64 {
		return nil, status.Error(codes.InvalidArgument, "short sha rejected")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	commit, ok := f.commits[req.GetSource()+"/"+req.GetRepository()+"@"+rev]
	if !ok {
		return nil, status.Error(codes.NotFound, "commit not found")
	}
	return &codepb.GetCommitResponse{Commit: commit}, nil
}

func (f *fakeCodeServer) ListHistory(
	_ context.Context,
	_ *codepb.ListHistoryRequest,
) (*codepb.ListHistoryResponse, error) {
	f.historyCalls.Add(1)
	return nil, status.Error(codes.FailedPrecondition, "bulk commit history walk forbidden")
}

type fakeActionsServer struct {
	actionspb.UnimplementedActionsServiceServer
	mu           sync.Mutex
	pipelines    []*actionspb.Pipeline
	listPages    []int32
	getCalls     atomic.Int32
	activeGets   atomic.Int32
	peakGets     atomic.Int32
	getDelay     time.Duration
	blockForever atomic.Bool
}

func (f *fakeActionsServer) ListPipelines(
	ctx context.Context,
	req *actionspb.ListPipelinesRequest,
) (*actionspb.ListPipelinesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.listPages = append(f.listPages, req.GetPage())
	var out []*actionspb.Pipeline
	for _, p := range f.pipelines {
		if p.GetRef().GetSource() == req.GetSource() && strings.EqualFold(p.GetRef().GetRepository(), req.GetRepository()) {
			out = append(out, p)
		}
	}
	f.mu.Unlock()
	return &actionspb.ListPipelinesResponse{Pipelines: out, NextPage: 2}, nil
}

func (f *fakeActionsServer) GetPipeline(
	ctx context.Context,
	req *actionspb.GetPipelineRequest,
) (*actionspb.GetPipelineResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	f.getCalls.Add(1)
	active := f.activeGets.Add(1)
	defer f.activeGets.Add(-1)
	for {
		prev := f.peakGets.Load()
		if active <= prev || f.peakGets.CompareAndSwap(prev, active) {
			break
		}
	}

	if f.blockForever.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.getDelay > 0 {
		select {
		case <-time.After(f.getDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pipelines {
		if p.GetRef().GetSource() == req.GetSource() &&
			strings.EqualFold(p.GetRef().GetRepository(), req.GetRepository()) &&
			p.GetRef().GetId() == req.GetId() {
			return &actionspb.GetPipelineResponse{Pipeline: p}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "pipeline not found")
}

func TestChangesAndIssuesGitHubPRDedupeAndGitLabMR(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "forge"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	fakeIssues := &fakeIssuesServer{
		issues: []*issuespb.Issue{
			{
				Source:     &issuespb.SourceInfo{Id: "gh", Kind: "github"},
				Repository: "org/app",
				Number:     42,
				Title:      "PR 42 echoed as issue",
				WebUrl:     "https://github.com/org/app/issues/42",
			},
			{
				Source:     &issuespb.SourceInfo{Id: "gh", Kind: "github"},
				Repository: "org/app",
				Number:     7,
				Title:      "Real issue 7",
				WebUrl:     "https://github.com/org/app/issues/7",
			},
			{
				Source:     &issuespb.SourceInfo{Id: "gl", Kind: "gitlab"},
				Repository: "team/api",
				Number:     15,
				Title:      "GitLab issue 15",
				WebUrl:     "https://gitlab.example/team/api/-/issues/15",
			},
		},
	}
	fakeChanges := &fakeChangesServer{
		changes: []*changespb.ChangeRequest{
			{
				Ref:    &changespb.ChangeRef{Source: "gh", Repository: "org/app", Number: 42},
				Kind:   "github",
				Title:  "Actual PR 42",
				State:  "open",
				WebUrl: "https://github.com/org/app/pull/42",
			},
			{
				Ref:    &changespb.ChangeRef{Source: "gl", Repository: "team/api", Number: 15},
				Kind:   "gitlab",
				Title:  "GitLab MR 15",
				State:  "merged",
				WebUrl: "https://gitlab.example/team/api/-/merge_requests/15",
			},
		},
	}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		issuespb.RegisterIssuesServiceServer(s, fakeIssues)
		changespb.RegisterChangesServiceServer(s, fakeChanges)
	})
	tok := forgeauth.StaticToken(testUpstreamToken)
	repos := adapters.StaticRepoLister{
		{Connection: "gh", Forge: "github", Repository: "org/app"},
		{Connection: "gl", Forge: "gitlab", Repository: "team/api"},
	}
	coord, err := syncer.New(syncer.Config{
		Engine: eng,
		Adapters: []syncer.Adapter{
			adapters.NewIssues(adapters.IssuesConfig{Client: issuespb.NewIssuesServiceClient(conn), Token: tok, Repos: repos}),
			adapters.NewChanges(adapters.ChangesConfig{Client: changespb.NewChangesServiceClient(conn), Token: tok, Repos: repos}),
		},
	})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}
	if _, err := coord.SyncCatalog(ctx, "forge", nil); err != nil {
		t.Fatalf("SyncCatalog: %v", err)
	}

	// GitHub: #42 must deduplicate to KindChange (not ambiguous) while #7 resolves to KindIssue.
	ghRes, err := eng.Link(ctx, linker.Request{
		Text:            "See #42 and #7.",
		DestinationMode: linker.DestinationWebURL,
		Scope:           linker.Scope{Catalogs: []string{"forge"}, Repositories: []string{"org/app"}},
	})
	if err != nil {
		t.Fatalf("Link GitHub: %v", err)
	}
	if !strings.Contains(ghRes.Rendered, "[#42](https://github.com/org/app/pull/42)") ||
		!strings.Contains(ghRes.Rendered, "[#7](https://github.com/org/app/issues/7)") {
		t.Fatalf("unexpected GitHub rendered output: %s", ghRes.Rendered)
	}

	// GitLab: #15 resolves to issue while !15 resolves to MR in the same repo.
	glRes, err := eng.Link(ctx, linker.Request{
		Text:            "Track #15 fixed by !15.",
		DestinationMode: linker.DestinationWebURL,
		Scope:           linker.Scope{Catalogs: []string{"forge"}, Repositories: []string{"team/api"}},
	})
	if err != nil {
		t.Fatalf("Link GitLab: %v", err)
	}
	if !strings.Contains(glRes.Rendered, "[#15](https://gitlab.example/team/api/-/issues/15)") ||
		!strings.Contains(glRes.Rendered, "[!15](https://gitlab.example/team/api/-/merge_requests/15)") {
		t.Fatalf("unexpected GitLab rendered output: %s", glRes.Rendered)
	}
}

func TestPipelinesRecentCacheNeverWalksHistory(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "ci"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	fakeActions := &fakeActionsServer{
		pipelines: []*actionspb.Pipeline{
			{
				Ref:    &actionspb.Ref{Source: "gh", Repository: "org/app", Id: "901"},
				Name:   "CI Build",
				WebUrl: "https://github.com/org/app/actions/runs/901",
				Status: &actionspb.Status{Phase: "finished", Result: "success"},
			},
			{
				Ref:    &actionspb.Ref{Source: "gh", Repository: "org/app", Id: "902"},
				Name:   "Deploy",
				WebUrl: "https://github.com/org/app/actions/runs/902",
			},
			{
				Ref:    &actionspb.Ref{Source: "gh", Repository: "org/app", Id: "903"},
				Name:   "Third",
				WebUrl: "https://github.com/org/app/actions/runs/903",
			},
		},
	}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		actionspb.RegisterActionsServiceServer(s, fakeActions)
	})
	adapter := adapters.NewPipelines(adapters.PipelinesConfig{
		Client:           actionspb.NewActionsServiceClient(conn),
		Token:            forgeauth.StaticToken(testUpstreamToken),
		Repos:            adapters.StaticRepoLister{{Connection: "gh", Forge: "github", Repository: "org/app"}},
		MaxRecentPerRepo: 2,
	})
	coord, err := syncer.New(syncer.Config{Engine: eng, Adapters: []syncer.Adapter{adapter}})
	if err != nil {
		t.Fatalf("syncer.New: %v", err)
	}
	st, err := coord.SyncCatalog(ctx, "ci", nil)
	if err != nil || st.State != syncer.StateSucceeded {
		t.Fatalf("SyncCatalog ci = (%+v, %v)", st, err)
	}

	// Rate-limit safety: even though fakeActions returns NextPage=2, only Page 1 may be requested.
	if len(fakeActions.listPages) != 1 || fakeActions.listPages[0] != 1 {
		t.Fatalf("ListPipelines pages = %v, want [1]", fakeActions.listPages)
	}
	if st.Sources[0].Targets != 2 {
		t.Fatalf("cached recent pipelines = %d, want capped at 2", st.Sources[0].Targets)
	}

	res, err := eng.Link(ctx, linker.Request{
		Text:            "Check pipeline #901.",
		DestinationMode: linker.DestinationWebURL,
		Scope:           linker.Scope{Catalogs: []string{"ci"}},
	})
	if err != nil || !strings.Contains(res.Rendered, "[pipeline #901](https://github.com/org/app/actions/runs/901)") {
		t.Fatalf("Link recent pipeline = (%+v, %v)", res, err)
	}
}

func TestOnDemandCommitShortAndFullSHACachingAndRateLimitSafety(t *testing.T) {
	ctx := context.Background()
	eng, catStore, _ := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "dev"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	// Create a real local git repository fixture for short SHA resolution.
	repoDir := t.TempDir()
	shortFullSHA := initGitFixtureCommit(t, repoDir, "Add local commit fixture")
	short7 := shortFullSHA[:7]

	const remoteFullSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const missingFullSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	fakeCode := &fakeCodeServer{
		commits: map[string]*codepb.Commit{
			"gh/org/app@" + remoteFullSHA: {
				Id:      remoteFullSHA,
				Message: "Remote full commit\n\nDetails.",
			},
		},
	}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		codepb.RegisterCodeServiceServer(s, fakeCode)
	})

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	resolver := adapters.NewOnDemandResolver(adapters.OnDemandConfig{
		Engine:      eng,
		Code:        codepb.NewCodeServiceClient(conn),
		CodeToken:   forgeauth.StaticToken(testUpstreamToken),
		Checkouts:   adapters.StaticCheckouts{{ID: "chk-local", Connection: "gh", Repository: "org/app", LocalDir: repoDir}},
		Repos:       adapters.StaticRepoLister{{Connection: "gh", Forge: "github", Repository: "org/app"}},
		PositiveTTL: 5 * time.Minute,
		NegativeTTL: 1 * time.Minute,
		Now:         nowFn,
	})

	scope := linker.Scope{Catalogs: []string{"dev"}, PrimaryRepository: "org/app"}
	unresolved := []linker.UnresolvedRef{
		{RefKind: "commit", RawRef: short7},
		{RefKind: "commit", RawRef: remoteFullSHA},
		{RefKind: "commit", RawRef: missingFullSHA},
	}
	resolved, err := resolver.ResolveUnresolved(ctx, scope, unresolved)
	if err != nil {
		t.Fatalf("ResolveUnresolved(1): %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("resolved commits = %d, want 2 (%+v)", len(resolved), resolved)
	}
	if fakeCode.historyCalls.Load() != 0 {
		t.Fatalf("ListHistory was called %d times, want 0", fakeCode.historyCalls.Load())
	}
	callsAfterFirst := fakeCode.getCalls.Load()
	if callsAfterFirst != 2 { // remoteFullSHA + missingFullSHA
		t.Fatalf("GetCommit calls = %d, want 2", callsAfterFirst)
	}

	// Second call must hit both positive and negative caches with zero additional GetCommit RPCs.
	resolved2, err := resolver.ResolveUnresolved(ctx, scope, unresolved)
	if err != nil || len(resolved2) != 2 {
		t.Fatalf("ResolveUnresolved(2) = (%d, %v), want 2", len(resolved2), err)
	}
	if fakeCode.getCalls.Load() != callsAfterFirst {
		t.Fatalf("cache miss: GetCommit calls grew from %d to %d", callsAfterFirst, fakeCode.getCalls.Load())
	}

	// Verify both commits were cached into the SQLite catalog.
	stored := listCatalogTargets(t, catStore, "dev")
	if len(stored) != 2 {
		t.Fatalf("stored catalog targets = %d, want 2", len(stored))
	}

	// Advance clock past NegativeTTL (1m) and re-query missingFullSHA; it must retry once.
	clockMu.Lock()
	now = now.Add(2 * time.Minute)
	clockMu.Unlock()
	if _, err := resolver.ResolveUnresolved(ctx, scope, []linker.UnresolvedRef{{RefKind: "commit", RawRef: missingFullSHA}}); err != nil {
		t.Fatalf("ResolveUnresolved after negative TTL: %v", err)
	}
	if fakeCode.getCalls.Load() != callsAfterFirst+1 {
		t.Fatalf("expected negative cache expiry retry: calls = %d, want %d", fakeCode.getCalls.Load(), callsAfterFirst+1)
	}
}

func TestOnDemandEndToEndAPIWithWriteBackAndCatalogCaching(t *testing.T) {
	ctx := context.Background()
	eng, catStore, ctxStore := openTestStores(t)
	if err := eng.CreateCatalog(ctx, "main"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	const sha = "1234567890abcdef1234567890abcdef12345678"
	fakeCode := &fakeCodeServer{
		commits: map[string]*codepb.Commit{
			"gh/org/app@" + sha: {Id: sha, Message: "Fix parser bug"},
		},
	}
	fakeActions := &fakeActionsServer{
		pipelines: []*actionspb.Pipeline{
			{
				Ref:    &actionspb.Ref{Source: "gh", Repository: "org/app", Id: "555"},
				Name:   "Nightly CI",
				WebUrl: "https://github.com/org/app/actions/runs/555",
			},
		},
	}
	fakeIssues := &fakeIssuesServer{}
	fakeChanges := &fakeChangesServer{
		changes: []*changespb.ChangeRequest{
			{
				Ref:    &changespb.ChangeRef{Source: "gh", Repository: "org/app", Number: 88},
				Kind:   "github",
				Title:  "On-demand PR 88",
				WebUrl: "https://github.com/org/app/pull/88",
			},
			{
				Ref:    &changespb.ChangeRef{Source: "gl", Repository: "team/api", Number: 99},
				Kind:   "gitlab",
				Title:  "On-demand MR 99",
				WebUrl: "https://gitlab.example/team/api/-/merge_requests/99",
			},
		},
	}

	upConn := startFakeGRPC(t, func(s *grpc.Server) {
		codepb.RegisterCodeServiceServer(s, fakeCode)
		actionspb.RegisterActionsServiceServer(s, fakeActions)
		issuespb.RegisterIssuesServiceServer(s, fakeIssues)
		changespb.RegisterChangesServiceServer(s, fakeChanges)
	})
	tok := forgeauth.StaticToken(testUpstreamToken)
	repos := adapters.StaticRepoLister{
		{Connection: "gh", Forge: "github", Repository: "org/app"},
		{Connection: "gl", Forge: "gitlab", Repository: "team/api"},
	}
	resolver := adapters.NewOnDemandResolver(adapters.OnDemandConfig{
		Engine:       eng,
		Code:         codepb.NewCodeServiceClient(upConn),
		CodeToken:    tok,
		Actions:      actionspb.NewActionsServiceClient(upConn),
		ActionsToken: tok,
		Issues:       issuespb.NewIssuesServiceClient(upConn),
		IssuesToken:  tok,
		Changes:      changespb.NewChangesServiceClient(upConn),
		ChangesToken: tok,
		Repos:        repos,
	})

	apiSrv, err := api.New(api.Config{
		Engine:       eng,
		Store:        catStore,
		ContextStore: ctxStore,
		OnDemand:     resolver,
		Token:        forgeauth.StaticToken("linker-secret"),
		Timeout:      10 * time.Second,
	})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	linkerConn := startFakeGRPC(t, func(s *grpc.Server) {
		pb.RegisterLinkerServiceServer(s, apiSrv)
	})
	client := pb.NewLinkerServiceClient(linkerConn)
	callCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer linker-secret"))

	srcNode := &pb.Node{
		Id:    &pb.NodeID{Kind: "file", Repository: "gh/org/app", Path: "CHANGELOG.md"},
		Label: "Changelog",
	}
	resp, err := client.Link(callCtx, &pb.LinkRequest{
		Options: &pb.LinkOptions{
			Text:                "Shipped " + sha + " in pipeline #555 via #88 and team/api!99.",
			DestinationMode:     "web_url",
			AllowOnDemandLookup: true,
			WriteBack:           true,
			Source:              srcNode,
			Scope:               &pb.Scope{Catalogs: []string{"main"}, PrimaryRepository: "org/app"},
		},
	})
	if err != nil {
		t.Fatalf("Link with on-demand: %v", err)
	}
	if len(resp.GetUnresolvedRefs()) != 0 {
		t.Fatalf("unexpected unresolved refs: %+v", resp.GetUnresolvedRefs())
	}
	rendered := resp.GetRendered()
	for _, want := range []string{
		"[" + sha + "](forge://commit/gh%2Forg%2Fapp/" + sha + ")",
		"[pipeline #555](https://github.com/org/app/actions/runs/555)",
		"[#88](https://github.com/org/app/pull/88)",
		"[team/api!99](https://gitlab.example/team/api/-/merge_requests/99)",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered missing %q:\n%s", want, rendered)
		}
	}

	// Verify write-back persisted all 4 resolved links.
	fwd, err := client.GetForwardLinks(callCtx, &pb.GetForwardLinksRequest{Node: srcNode.GetId()})
	if err != nil || len(fwd.GetLinks()) != 4 {
		t.Fatalf("GetForwardLinks = (%d, %v), want 4", len(fwd.GetLinks()), err)
	}

	// Follow-up request WITHOUT AllowOnDemandLookup must resolve purely from cached catalog.
	codeBefore := fakeCode.getCalls.Load()
	actionsBefore := fakeActions.getCalls.Load()
	resp2, err := client.Link(callCtx, &pb.LinkRequest{
		Options: &pb.LinkOptions{
			Text:                "Re-check " + sha + " and pipeline #555.",
			AllowOnDemandLookup: false,
			Scope:               &pb.Scope{Catalogs: []string{"main"}, PrimaryRepository: "org/app"},
		},
	})
	if err != nil || len(resp2.GetAnnotations()) != 2 || len(resp2.GetUnresolvedRefs()) != 0 {
		t.Fatalf("cached Link = (%+v, %v)", resp2, err)
	}
	if fakeCode.getCalls.Load() != codeBefore || fakeActions.getCalls.Load() != actionsBefore {
		t.Fatalf("follow-up hit upstream despite catalog cache")
	}

	// LinkInline with AllowOnDemandLookup also works without touching catalogs.
	inlineResp, err := client.LinkInline(callCtx, &pb.LinkInlineRequest{
		Options: &pb.LinkOptions{
			Text:                "Inline pipeline #555.",
			AllowOnDemandLookup: true,
			Scope:               &pb.Scope{PrimaryRepository: "org/app"},
		},
	})
	if err != nil || len(inlineResp.GetAnnotations()) != 1 {
		t.Fatalf("LinkInline on-demand = (%+v, %v)", inlineResp, err)
	}
}

func TestOnDemandConcurrencyTimeoutAndGracefulDegradation(t *testing.T) {
	ctx := context.Background()

	// 1. Concurrency cap: 8 unique refs with MaxConcurrent=2 must never exceed peak 2.
	slowActions := &fakeActionsServer{getDelay: 35 * time.Millisecond}
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		actionspb.RegisterActionsServiceServer(s, slowActions)
	})
	resolver := adapters.NewOnDemandResolver(adapters.OnDemandConfig{
		Actions:       actionspb.NewActionsServiceClient(conn),
		ActionsToken:  forgeauth.StaticToken(testUpstreamToken),
		Repos:         adapters.StaticRepoLister{{Connection: "gh", Forge: "github", Repository: "org/app"}},
		MaxConcurrent: 2,
		LookupTimeout: 2 * time.Second,
	})
	refs := make([]linker.UnresolvedRef, 8)
	for i := range refs {
		refs[i] = linker.UnresolvedRef{RefKind: "pipeline", RawRef: string(rune('1'+i)) + "00"}
	}
	if _, err := resolver.ResolveUnresolved(ctx, linker.Scope{PrimaryRepository: "org/app"}, refs); err != nil {
		t.Fatalf("ResolveUnresolved concurrency test: %v", err)
	}
	if peak := slowActions.peakGets.Load(); peak > 2 || peak == 0 {
		t.Fatalf("peak concurrent GetPipeline = %d, want in [1, 2]", peak)
	}

	// 2. Timeout bound: hung upstream aborts within LookupTimeout and does NOT negative-cache timeout.
	hungActions := &fakeActionsServer{
		pipelines: []*actionspb.Pipeline{
			{Ref: &actionspb.Ref{Source: "gh", Repository: "org/app", Id: "777"}, Name: "Recovered"},
		},
	}
	hungActions.blockForever.Store(true)
	hungConn := startFakeGRPC(t, func(s *grpc.Server) {
		actionspb.RegisterActionsServiceServer(s, hungActions)
	})
	timeoutResolver := adapters.NewOnDemandResolver(adapters.OnDemandConfig{
		Actions:       actionspb.NewActionsServiceClient(hungConn),
		ActionsToken:  forgeauth.StaticToken(testUpstreamToken),
		Repos:         adapters.StaticRepoLister{{Connection: "gh", Forge: "github", Repository: "org/app"}},
		LookupTimeout: 60 * time.Millisecond,
	})
	start := time.Now()
	got, err := timeoutResolver.ResolveUnresolved(ctx, linker.Scope{PrimaryRepository: "org/app"}, []linker.UnresolvedRef{
		{RefKind: "pipeline", RawRef: "777"},
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("hung lookup = (%+v, %v), want empty", got, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("hung lookup took %v, exceeded timeout bound", elapsed)
	}

	// Unblock upstream; because timeout wasn't negative-cached, retry must succeed!
	hungActions.blockForever.Store(false)
	got, err = timeoutResolver.ResolveUnresolved(ctx, linker.Scope{PrimaryRepository: "org/app"}, []linker.UnresolvedRef{
		{RefKind: "pipeline", RawRef: "777"},
	})
	if err != nil || len(got) != 1 || got[0].Title != "Recovered" {
		t.Fatalf("retry after timeout = (%+v, %v), want Recovered", got, err)
	}

	// Unconfigured upstreams degrade gracefully without errors.
	emptyResolver := adapters.NewOnDemandResolver(adapters.OnDemandConfig{})
	got, err = emptyResolver.ResolveUnresolved(ctx, linker.Scope{}, []linker.UnresolvedRef{
		{RefKind: "commit", RawRef: "1234567890abcdef1234567890abcdef12345678"},
		{RefKind: "pipeline", RawRef: "123"},
		{RefKind: "change", RawRef: "!9"},
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("empty resolver = (%+v, %v), want empty nil", got, err)
	}
}

type unimplementedActionsServer struct {
	actionspb.UnimplementedActionsServiceServer
}

func (unimplementedActionsServer) ListPipelines(
	ctx context.Context,
	_ *actionspb.ListPipelinesRequest,
) (*actionspb.ListPipelinesResponse, error) {
	if err := requireAuth(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.NotFound, "actions disabled on repo")
}

func TestPipelinesSkipsUnavailableRepoActions(t *testing.T) {
	ctx := context.Background()
	conn := startFakeGRPC(t, func(s *grpc.Server) {
		actionspb.RegisterActionsServiceServer(s, unimplementedActionsServer{})
	})
	adapter := adapters.NewPipelines(adapters.PipelinesConfig{
		Client: actionspb.NewActionsServiceClient(conn),
		Token:  forgeauth.StaticToken(testUpstreamToken),
		Repos:  adapters.StaticRepoLister{{Connection: "fj", Forge: "forgejo", Repository: "org/no-actions"}},
	})
	res, err := adapter.Sync(ctx, "main", "")
	if err != nil || len(res.Targets) != 0 {
		t.Fatalf("Sync on repo without actions = (%+v, %v), want empty nil", res, err)
	}
}

func initGitFixtureCommit(t *testing.T, dir, msg string) string {
	t.Helper()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.com")
	writeFixtureFile(t, dir, "README.md", "hello\n")
	runGit("add", "README.md")
	runGit("commit", "-m", msg)
	return runGit("rev-parse", "HEAD")
}
