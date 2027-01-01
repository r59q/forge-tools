package contextstore_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
)

func openTestFileStore(t *testing.T) (*contextstore.SQLiteStore, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "context.db")
	store, err := contextstore.OpenSQLite(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return store, dbPath
}

func TestOpenSQLiteFilePermissionsAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "context.db")

	store, err := contextstore.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat(%q): %v", dbPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db permissions = %o, want 0600", perm)
	}

	issue := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/app", Ref: "42"},
		Label: "Fix linker backlinks",
	}
	if err := store.UpsertNodes(ctx, []contextmap.Node{issue}); err != nil {
		t.Fatalf("UpsertNodes: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := contextstore.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen OpenSQLite: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	got, found, err := reopened.Node(ctx, issue.ID)
	if err != nil || !found || got != issue {
		t.Fatalf("Node after reopen = (%+v, %t, %v), want (%+v, true, nil)", got, found, err, issue)
	}
}

func TestNewSQLiteSharedDBPreservesOwnershipAndTables(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "shared.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.ExecContext(ctx, `CREATE TABLE caller_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatalf("create caller table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO caller_meta (k, v) VALUES ('owner', 'linker')`); err != nil {
		t.Fatalf("insert caller row: %v", err)
	}

	store, err := contextstore.NewSQLite(ctx, db)
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	concept := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "billing"},
		Label: "Billing",
	}
	if err := store.UpsertNodes(ctx, []contextmap.Node{concept}); err != nil {
		t.Fatalf("UpsertNodes: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close on shared store: %v", err)
	}

	// Shared *sql.DB must still be open and caller's table untouched.
	var val string
	if err := db.QueryRowContext(ctx, `SELECT v FROM caller_meta WHERE k = 'owner'`).Scan(&val); err != nil {
		t.Fatalf("query caller table after store.Close: %v", err)
	}
	if val != "linker" {
		t.Fatalf("caller_meta value = %q, want %q", val, "linker")
	}
}

func TestReplaceOutgoingLinksAtomicAndBacklinksWithExcerpts(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestFileStore(t)

	repo := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindRepository, Repository: "acme/app"}, Label: "App"}
	doc := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindFile, Repository: "acme/app", Path: "docs/arch.md"}, Label: "Architecture"}
	issue := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "acme/app", Ref: "42"}, Label: "Add auto-linker"}
	sym := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: "acme/app", Path: "engine.go", Ref: "Link"}, Label: "Link"}
	concept := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:linking"}, Label: "Linking"}

	// Record a non-reference link from doc -> concept (changes) to verify kind-scoped replacement preserves it.
	if err := store.ReplaceOutgoingLinks(
		ctx, doc, contextmap.LinkChanges,
		[]contextmap.Node{concept},
		[]contextmap.Link{{Kind: contextmap.LinkChanges, From: doc.ID, To: concept.ID}},
	); err != nil {
		t.Fatalf("seed non-reference link: %v", err)
	}

	occ1 := contextmap.Occurrence{
		ByteStart: 4, ByteEnd: 7, StartLine: 1, StartColumn: 4, EndLine: 1, EndColumn: 7,
		Excerpt: "See #42 for the auto-linker spec.",
	}
	occ2 := contextmap.Occurrence{
		ByteStart: 45, ByteEnd: 49, StartLine: 2, StartColumn: 8, EndLine: 2, EndColumn: 12,
		Excerpt: "Entrypoint Link handles inline targets.",
	}
	if err := store.ReplaceOutgoingLinks(
		ctx, doc, contextmap.LinkReferences,
		[]contextmap.Node{issue, sym},
		[]contextmap.Link{
			{Kind: contextmap.LinkReferences, From: doc.ID, To: issue.ID, Occurrence: occ1},
			{Kind: contextmap.LinkReferences, From: doc.ID, To: sym.ID, Occurrence: occ2},
		},
	); err != nil {
		t.Fatalf("ReplaceOutgoingLinks first: %v", err)
	}

	backlinks, err := store.Backlinks(ctx, issue.ID, contextstore.LinkQuery{})
	if err != nil {
		t.Fatalf("Backlinks(issue): %v", err)
	}
	if len(backlinks) != 1 || backlinks[0].From != doc || backlinks[0].To != issue || backlinks[0].Link.Occurrence != occ1 {
		t.Fatalf("unexpected backlinks for issue: %+v", backlinks)
	}

	// Failed atomic replacement must leave prior links intact.
	badLink := contextmap.Link{Kind: contextmap.LinkReferences, From: repo.ID, To: issue.ID}
	if err := store.ReplaceOutgoingLinks(ctx, doc, contextmap.LinkReferences, nil, []contextmap.Link{badLink}); !errors.Is(err, contextstore.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on mismatched source, got %v", err)
	}
	fwd, err := store.ForwardLinks(ctx, doc.ID, contextstore.LinkQuery{Kind: contextmap.LinkReferences})
	if err != nil || len(fwd) != 2 {
		t.Fatalf("ForwardLinks after failed replace = (%d, %v), want 2", len(fwd), err)
	}

	// Re-index doc so it now only references concept (removing issue and sym backlinks, keeping LinkChanges).
	occ3 := contextmap.Occurrence{
		ByteStart: 0, ByteEnd: 7, StartLine: 1, StartColumn: 0, EndLine: 1, EndColumn: 7,
		Excerpt: "Linking overview.",
	}
	if err := store.ReplaceOutgoingLinks(
		ctx, doc, contextmap.LinkReferences,
		[]contextmap.Node{{ID: concept.ID}}, // Empty label must preserve "Linking".
		[]contextmap.Link{{Kind: contextmap.LinkReferences, From: doc.ID, To: concept.ID, Occurrence: occ3}},
	); err != nil {
		t.Fatalf("ReplaceOutgoingLinks second: %v", err)
	}

	issueBacklinks, err := store.Backlinks(ctx, issue.ID, contextstore.LinkQuery{})
	if err != nil || len(issueBacklinks) != 0 {
		t.Fatalf("stale backlinks remained for issue: %+v (err=%v)", issueBacklinks, err)
	}
	allFwd, err := store.ForwardLinks(ctx, doc.ID, contextstore.LinkQuery{})
	if err != nil || len(allFwd) != 2 {
		t.Fatalf("ForwardLinks(all) = (%+v, %v), want LinkChanges + LinkReferences", allFwd, err)
	}
	if allFwd[1].To.Label != "Linking" || allFwd[1].Link.Occurrence != occ3 {
		t.Fatalf("preserved label or occurrence mismatch: %+v", allFwd[1])
	}

	// Deleting doc removes its backlinks cleanly.
	if err := store.DeleteNode(ctx, doc.ID); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	conceptBacklinks, err := store.Backlinks(ctx, concept.ID, contextstore.LinkQuery{})
	if err != nil || len(conceptBacklinks) != 0 {
		t.Fatalf("backlinks after DeleteNode = (%+v, %v), want empty", conceptBacklinks, err)
	}
}

func TestDirectAndExpandedViewBounds(t *testing.T) {
	ctx := context.Background()
	store, err := contextstore.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite(:memory:): %v", err)
	}
	defer func() { _ = store.Close() }()

	// Chain: n0 -> n1 -> n2 -> n3, plus incoming nIn -> n0 and isolated node.
	node := func(name string) contextmap.Node {
		return contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindConcept, Concept: name}, Label: name}
	}
	nIn, n0, n1, n2, n3, iso := node("in"), node("n0"), node("n1"), node("n2"), node("n3"), node("iso")
	if err := store.UpsertNodes(ctx, []contextmap.Node{iso}); err != nil {
		t.Fatalf("UpsertNodes(iso): %v", err)
	}
	for _, edge := range [][2]contextmap.Node{{nIn, n0}, {n0, n1}, {n1, n2}, {n2, n3}} {
		if err := store.ReplaceOutgoingLinks(
			ctx, edge[0], contextmap.LinkReferences,
			[]contextmap.Node{edge[1]},
			[]contextmap.Link{{Kind: contextmap.LinkReferences, From: edge[0].ID, To: edge[1].ID}},
		); err != nil {
			t.Fatalf("seed edge %s->%s: %v", edge[0].Label, edge[1].Label, err)
		}
	}

	// Missing focus.
	if _, found, err := store.DirectView(ctx, node("missing").ID, contextstore.ViewOptions{}); err != nil || found {
		t.Fatalf("DirectView(missing) = (%t, %v), want (false, nil)", found, err)
	}

	// Isolated focus.
	isoView, found, err := store.ExpandedView(ctx, iso.ID, contextstore.ViewOptions{})
	if err != nil || !found || len(isoView.Nodes) != 1 || len(isoView.Links) != 0 || isoView.Truncated {
		t.Fatalf("ExpandedView(iso) = (%+v, %t, %v)", isoView, found, err)
	}

	// DirectView from n0 includes n0, nIn, n1 and marks Truncated because n1 links to n2.
	direct, found, err := store.DirectView(ctx, n0.ID, contextstore.ViewOptions{})
	if err != nil || !found {
		t.Fatalf("DirectView(n0): found=%t err=%v", found, err)
	}
	if direct.Focus != n0.ID || len(direct.Nodes) != 3 || len(direct.Links) != 2 || !direct.Truncated {
		t.Fatalf("DirectView(n0) = %+v, want 3 nodes, 2 links, truncated=true", direct)
	}

	// ExpandedView with MaxDepth=2 reaches n0, nIn, n1, n2 and truncates before n3.
	depthBounded, found, err := store.ExpandedView(ctx, n0.ID, contextstore.ViewOptions{MaxDepth: 2})
	if err != nil || !found || len(depthBounded.Nodes) != 4 || len(depthBounded.Links) != 3 || !depthBounded.Truncated {
		t.Fatalf("ExpandedView(depth=2) = %+v, want 4 nodes, 3 links, truncated=true", depthBounded)
	}

	// ExpandedView with MaxDepth=4 reaches entire component with Truncated=false.
	full, found, err := store.ExpandedView(ctx, n0.ID, contextstore.ViewOptions{MaxDepth: 4})
	if err != nil || !found || len(full.Nodes) != 5 || len(full.Links) != 4 || full.Truncated {
		t.Fatalf("ExpandedView(depth=4) = %+v, want 5 nodes, 4 links, truncated=false", full)
	}

	// MaxNodes bound prevents dangling links and sets Truncated=true.
	nodeBounded, found, err := store.ExpandedView(ctx, n0.ID, contextstore.ViewOptions{MaxDepth: 4, MaxNodes: 2})
	if err != nil || !found || len(nodeBounded.Nodes) != 2 || len(nodeBounded.Links) != 1 || !nodeBounded.Truncated {
		t.Fatalf("ExpandedView(maxNodes=2) = %+v, want 2 nodes, 1 link, truncated=true", nodeBounded)
	}

	// MaxLinks bound sets Truncated=true.
	linkBounded, found, err := store.ExpandedView(ctx, n0.ID, contextstore.ViewOptions{MaxDepth: 4, MaxLinks: 2})
	if err != nil || !found || len(linkBounded.Links) != 2 || !linkBounded.Truncated {
		t.Fatalf("ExpandedView(maxLinks=2) = %+v, want 2 links, truncated=true", linkBounded)
	}
}

func TestSQLiteStoreConcurrentReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestFileStore(t)

	target := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "hub"},
		Label: "Hub",
	}
	if err := store.UpsertNodes(ctx, []contextmap.Node{target}); err != nil {
		t.Fatalf("UpsertNodes: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	for writerIdx := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			src := contextmap.Node{
				ID:    contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "acme/app", Ref: fmt.Sprintf("%d", id+1)},
				Label: fmt.Sprintf("Issue %d", id+1),
			}
			for round := range 10 {
				occ := contextmap.Occurrence{
					ByteStart: 0, ByteEnd: 3, StartLine: 1, StartColumn: 0, EndLine: 1, EndColumn: 3,
					Excerpt: fmt.Sprintf("Hub mention %d-%d", id, round),
				}
				err := store.ReplaceOutgoingLinks(
					ctx, src, contextmap.LinkReferences,
					[]contextmap.Node{target},
					[]contextmap.Link{{Kind: contextmap.LinkReferences, From: src.ID, To: target.ID, Occurrence: occ}},
				)
				if err != nil {
					errCh <- err
					return
				}
			}
		}(writerIdx)
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 15 {
				if _, err := store.Backlinks(ctx, target.ID, contextstore.LinkQuery{}); err != nil {
					errCh <- err
					return
				}
				if _, _, err := store.DirectView(ctx, target.ID, contextstore.ViewOptions{}); err != nil {
					errCh <- err
					return
				}
				if _, _, err := store.ExpandedView(ctx, target.ID, contextstore.ViewOptions{MaxDepth: 2}); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent store error: %v", err)
	}

	backlinks, err := store.Backlinks(ctx, target.ID, contextstore.LinkQuery{})
	if err != nil {
		t.Fatalf("final Backlinks: %v", err)
	}
	if len(backlinks) != 4 {
		t.Fatalf("final Backlinks count = %d, want 4", len(backlinks))
	}
}
