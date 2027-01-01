package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/library/sqlite"
)

func testCatalogTargets() []linker.Target {
	const repoKey = "gh/r59q/forge-tools"
	return []linker.Target{
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repoKey, Ref: "42"},
			Title:      "Forge-linker epic",
			Aliases:    []string{"linker epic"},
			WebURL:     "https://github.com/r59q/forge-tools/issues/42",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
			Source:     "issues",
			Metadata:   map[string]string{"state": "open"},
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindFile, Repository: repoKey, Path: "forge-context/library/contextmap/node.go"},
			Title:      "node.go",
			Connection: "github",
			Repository: "r59q/forge-tools",
			Source:     "checkouts",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: repoKey, Path: "forge-context/library/contextmap/node.go", Ref: "NodeID"},
			Title:      "NodeID",
			Connection: "github",
			Repository: "r59q/forge-tools",
			Source:     "symbols",
		},
		{
			ID:      contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:backlinks"},
			Title:   "Backlinks",
			Aliases: []string{"Obsidian backlinks"},
			Source:  "concepts",
		},
	}
}

func TestInlineMemoryAndSQLiteCatalogEquivalence(t *testing.T) {
	ctx := context.Background()
	targets := testCatalogTargets()

	memStore := linker.NewMemoryStore()
	memEngine := linker.NewEngine(linker.EngineOptions{Store: memStore})
	if err := memEngine.CreateCatalog(ctx, "main"); err != nil {
		t.Fatalf("mem CreateCatalog: %v", err)
	}
	if err := memEngine.UpsertTargets(ctx, "main", targets); err != nil {
		t.Fatalf("mem UpsertTargets: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	sqlStore, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = sqlStore.Close() }()

	sqlEngine := linker.NewEngine(linker.EngineOptions{Store: sqlStore})
	if err := sqlEngine.CreateCatalog(ctx, "main"); err != nil {
		t.Fatalf("sqlite CreateCatalog: %v", err)
	}
	if err := sqlEngine.UpsertTargets(ctx, "main", targets); err != nil {
		t.Fatalf("sqlite UpsertTargets: %v", err)
	}

	req := linker.Request{
		Text: "See #42, `NodeID`, forge-context/library/contextmap/node.go:10-20, Obsidian backlinks, and [[Missing]].",
		Scope: linker.Scope{
			Catalogs: []string{"main"},
		},
		DestinationMode: linker.DestinationWebURL,
	}

	inlineRes, err := sqlEngine.LinkInline(ctx, req, targets)
	if err != nil {
		t.Fatalf("LinkInline: %v", err)
	}
	memRes, err := memEngine.Link(ctx, req)
	if err != nil {
		t.Fatalf("MemoryStore Link: %v", err)
	}
	sqlRes, err := sqlEngine.Link(ctx, req)
	if err != nil {
		t.Fatalf("SQLite Link: %v", err)
	}

	if !reflect.DeepEqual(inlineRes, memRes) {
		t.Fatalf("inline vs memory mismatch:\ninline: %+v\nmemory: %+v", inlineRes, memRes)
	}
	if !reflect.DeepEqual(inlineRes, sqlRes) {
		t.Fatalf("inline vs sqlite mismatch:\ninline: %+v\nsqlite: %+v", inlineRes, sqlRes)
	}
}

func TestSQLiteCatalogLifecycleIsolationLimitsAndSharedDB(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "shared.db")

	// Verify standalone permissions and reopen persistence.
	standalone, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	info, err := os.Stat(dbPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("db perms = (%o, %v), want 0600", info.Mode().Perm(), err)
	}
	if err := standalone.CreateCatalog(ctx, "alpha"); err != nil {
		t.Fatalf("CreateCatalog alpha: %v", err)
	}
	if err := standalone.CreateCatalog(ctx, "alpha"); !errors.Is(err, linker.ErrExists) {
		t.Fatalf("duplicate CreateCatalog = %v, want ErrExists", err)
	}
	if err := standalone.SetCatalogMarker(ctx, "alpha", "rev-1"); err != nil {
		t.Fatalf("SetCatalogMarker: %v", err)
	}
	if err := standalone.Close(); err != nil {
		t.Fatalf("Close standalone: %v", err)
	}

	// Open shared *sql.DB with BOTH sqlite.New and contextstore.NewSQLite.
	sharedDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open shared: %v", err)
	}
	defer func() { _ = sharedDB.Close() }()

	catStore, err := sqlite.New(ctx, sharedDB)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	ctxStore, err := contextstore.NewSQLite(ctx, sharedDB)
	if err != nil {
		t.Fatalf("contextstore.NewSQLite: %v", err)
	}

	catInfo, err := catStore.GetCatalog(ctx, "alpha")
	if err != nil || catInfo.Marker != "rev-1" {
		t.Fatalf("persisted catalog info = (%+v, %v), want marker rev-1", catInfo, err)
	}

	eng := linker.NewEngine(linker.EngineOptions{
		Store:        catStore,
		ContextStore: ctxStore,
		Limits:       linker.Limits{MaxCatalogTargets: 2},
	})
	targets := testCatalogTargets()
	// Limit enforcement: 4 targets into MaxCatalogTargets=2 fails with ErrCatalogFull.
	if err := eng.UpsertTargets(ctx, "alpha", targets); !errors.Is(err, linker.ErrCatalogFull) {
		t.Fatalf("expected ErrCatalogFull, got %v", err)
	}

	// Upsert 2 targets, replace source "issues" with 1 target, verify stale removal.
	if err := eng.UpsertTargets(ctx, "alpha", targets[:2]); err != nil {
		t.Fatalf("UpsertTargets 2: %v", err)
	}
	if err := eng.ReplaceSourceTargets(ctx, "alpha", "issues", nil); err != nil {
		t.Fatalf("ReplaceSourceTargets empty: %v", err)
	}
	catInfo, err = eng.GetCatalog(ctx, "alpha")
	if err != nil || catInfo.Targets != 1 {
		t.Fatalf("after ReplaceSourceTargets count = (%d, %v), want 1", catInfo.Targets, err)
	}

	// Multi-catalog isolation: beta catalog cannot see alpha targets.
	if err := eng.CreateCatalog(ctx, "beta"); err != nil {
		t.Fatalf("CreateCatalog beta: %v", err)
	}
	if err := eng.UpsertTargets(ctx, "beta", []linker.Target{targets[0]}); err != nil {
		t.Fatalf("UpsertTargets beta: %v", err)
	}

	src := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindFile, Repository: "gh/r59q/forge-tools", Path: "README.md"},
		Label: "README",
	}
	res, err := eng.Link(ctx, linker.Request{
		Text:      "See #42 and forge-context/library/contextmap/node.go.",
		Scope:     linker.Scope{Catalogs: []string{"beta"}},
		Source:    &src,
		WriteBack: true,
	})
	if err != nil {
		t.Fatalf("Link beta: %v", err)
	}
	if len(res.Annotations) != 1 || res.Annotations[0].Target.ID != targets[0].ID {
		t.Fatalf("expected only beta #42 linked, got %+v", res.Annotations)
	}

	// Verify write-back succeeded on the shared *sql.DB.
	backlinks, err := ctxStore.Backlinks(ctx, targets[0].ID, contextstore.LinkQuery{})
	if err != nil || len(backlinks) != 1 || backlinks[0].From.ID != src.ID {
		t.Fatalf("shared DB backlinks = (%+v, %v)", backlinks, err)
	}

	// Closing shared stores leaves sharedDB open.
	if err := catStore.Close(); err != nil {
		t.Fatalf("close shared catStore: %v", err)
	}
	if err := ctxStore.Close(); err != nil {
		t.Fatalf("close shared ctxStore: %v", err)
	}
	if err := sharedDB.PingContext(ctx); err != nil {
		t.Fatalf("sharedDB closed unexpectedly: %v", err)
	}
}

func TestSQLiteCatalogConcurrentReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	eng := linker.NewEngine(linker.EngineOptions{Store: store})
	if err := eng.CreateCatalog(ctx, "live"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	for writerIdx := range 3 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for round := range 8 {
				target := linker.Target{
					ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/app", Ref: fmt.Sprintf("%d", id*10+round+1)},
					Title:      fmt.Sprintf("Issue %d-%d", id, round),
					Connection: "gh",
					Repository: "acme/app",
					Source:     fmt.Sprintf("writer-%d", id),
				}
				if err := eng.UpsertTargets(ctx, "live", []linker.Target{target}); err != nil {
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
			for range 12 {
				if _, err := eng.Link(ctx, linker.Request{
					Text:  "Check #1 and #11.",
					Scope: linker.Scope{Catalogs: []string{"live"}},
				}); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent catalog error: %v", err)
	}
}
