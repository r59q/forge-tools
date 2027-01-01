package syncer_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

type stubAdapter struct {
	name string
	fn   func(ctx context.Context, catalog, prevCursor string) (syncer.SyncResult, error)
}

func (s stubAdapter) Name() string { return s.name }

func (s stubAdapter) Sync(ctx context.Context, catalog, prevCursor string) (syncer.SyncResult, error) {
	return s.fn(ctx, catalog, prevCursor)
}

func TestCoordinatorStandaloneManualCursorAndPeriodicRefresh(t *testing.T) {
	ctx := context.Background()
	mem := linker.NewMemoryStore()
	eng := linker.NewEngine(linker.EngineOptions{Store: mem})
	if err := eng.CreateCatalog(ctx, "default"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	// Standalone coordinator with no adapters succeeds cleanly.
	standalone, err := syncer.New(syncer.Config{Engine: eng})
	if err != nil {
		t.Fatalf("New standalone: %v", err)
	}
	st, err := standalone.SyncCatalog(ctx, "default", nil)
	if err != nil || st.State != syncer.StateSucceeded || len(st.Sources) != 0 {
		t.Fatalf("standalone SyncCatalog = (%+v, %v)", st, err)
	}

	// Adapter with cursor progression and stale target cleanup.
	var runs atomic.Int32
	var lastPrevCursor atomic.Value
	adapter := stubAdapter{
		name: "issues",
		fn: func(_ context.Context, _ string, prevCursor string) (syncer.SyncResult, error) {
			lastPrevCursor.Store(prevCursor)
			n := runs.Add(1)
			if n == 1 {
				return syncer.SyncResult{
					Cursor: "cur-1",
					Targets: []linker.Target{{
						ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/app", Ref: "1"},
						Title:      "Issue 1",
						Repository: "acme/app",
					}},
				}, nil
			}
			return syncer.SyncResult{
				Cursor: "cur-2",
				Targets: []linker.Target{{
					ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/app", Ref: "2"},
					Title:      "Issue 2",
					Repository: "acme/app",
				}},
			}, nil
		},
	}

	coord, err := syncer.New(syncer.Config{
		Engine:          eng,
		Adapters:        []syncer.Adapter{adapter},
		MaxConcurrent:   2,
		RefreshInterval: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New with adapter: %v", err)
	}

	first, err := coord.SyncCatalog(ctx, "default", nil)
	if err != nil || first.State != syncer.StateSucceeded || len(first.Sources) != 1 || first.Sources[0].Cursor != "cur-1" {
		t.Fatalf("first sync = (%+v, %v)", first, err)
	}
	if prev := lastPrevCursor.Load().(string); prev != "" {
		t.Fatalf("first prevCursor = %q, want empty", prev)
	}

	second, err := coord.SyncCatalog(ctx, "default", []string{"issues"})
	if err != nil || second.Sources[0].Cursor != "cur-2" {
		t.Fatalf("second sync = (%+v, %v)", second, err)
	}
	if prev := lastPrevCursor.Load().(string); prev != "cur-1" {
		t.Fatalf("second prevCursor = %q, want cur-1", prev)
	}

	// Verify issue #1 was replaced by issue #2.
	res, err := eng.Link(ctx, linker.Request{Text: "#1 and #2", Scope: linker.Scope{Catalogs: []string{"default"}}})
	if err != nil || len(res.Annotations) != 1 || res.Annotations[0].Target.ID.Ref != "2" {
		t.Fatalf("expected only #2 after replace sync, got %+v (err=%v)", res, err)
	}

	// Unknown source returns ErrUnknownSource.
	if _, err := coord.SyncCatalog(ctx, "default", []string{"missing"}); !errors.Is(err, syncer.ErrUnknownSource) {
		t.Fatalf("unknown source err = %v, want ErrUnknownSource", err)
	}

	// Periodic refresh runs in background and stops cleanly.
	before := runs.Load()
	bgCtx, cancel := context.WithCancel(ctx)
	coord.Start(bgCtx)
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() <= before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	coord.Stop()
	if runs.Load() <= before {
		t.Fatalf("periodic refresh did not trigger (runs=%d)", runs.Load())
	}
}

func TestCoordinatorConcurrencyBusyAndFailureSanitization(t *testing.T) {
	ctx := context.Background()
	mem := linker.NewMemoryStore()
	eng := linker.NewEngine(linker.EngineOptions{Store: mem})
	if err := eng.CreateCatalog(ctx, "c1"); err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	blocking := stubAdapter{
		name: "slow",
		fn: func(_ context.Context, _, _ string) (syncer.SyncResult, error) {
			close(entered)
			<-release
			return syncer.SyncResult{}, errors.New("secret upstream error details")
		},
	}

	coord, err := syncer.New(syncer.Config{
		Engine:        eng,
		Adapters:      []syncer.Adapter{blocking},
		MaxConcurrent: 2,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	done := make(chan syncer.CatalogStatus, 1)
	go func() {
		st, _ := coord.SyncCatalog(ctx, "c1", nil)
		done <- st
	}()

	<-entered
	if _, err := coord.SyncCatalog(ctx, "c1", nil); !errors.Is(err, syncer.ErrBusy) {
		t.Fatalf("overlapping sync on same catalog err = %v, want ErrBusy", err)
	}

	close(release)
	st := <-done
	if st.State != syncer.StateFailed || len(st.Sources) != 1 || st.Sources[0].LastError != "source sync failed" {
		t.Fatalf("expected sanitized failure status, got %+v", st)
	}
}
