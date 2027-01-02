package adapters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"github.com/r59q/forge-tools/forge-symbols/library/symbols"
)

// SymbolsConfig configures the bounded Tree-sitter symbol adapter.
type SymbolsConfig struct {
	Checkouts           CheckoutLister
	CatalogScopes       map[string]CatalogScope
	MaxParses           int
	MaxFilesPerCheckout int
	Limits              symbols.Limits
}

// SymbolsAdapter extracts code symbol definitions from readable checkouts using
// forge-symbols with bounded concurrency and per-parse memory limits.
type SymbolsAdapter struct {
	cfg      SymbolsConfig
	analyzer *symbols.Analyzer
	slots    chan struct{}
}

var _ syncer.Adapter = (*SymbolsAdapter)(nil)

// NewSymbols creates a SymbolsAdapter with bounded Tree-sitter concurrency.
func NewSymbols(cfg SymbolsConfig) *SymbolsAdapter {
	cfg.MaxParses = clampPositive(cfg.MaxParses, DefaultMaxSymbolParses)
	cfg.MaxFilesPerCheckout = clampPositive(cfg.MaxFilesPerCheckout, DefaultMaxFiles)
	return &SymbolsAdapter{
		cfg:      cfg,
		analyzer: symbols.New(cfg.Limits),
		slots:    make(chan struct{}, cfg.MaxParses),
	}
}

// Close releases the underlying Tree-sitter WASM runtime.
func (a *SymbolsAdapter) Close(ctx context.Context) error {
	if a == nil || a.analyzer == nil {
		return nil
	}
	return a.analyzer.Close(ctx)
}

// Name returns "symbols".
func (a *SymbolsAdapter) Name() string { return sourceSymbols }

// Sync analyzes supported source files in readable checkouts and emits KindSymbol targets.
func (a *SymbolsAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Checkouts == nil {
		return syncer.SyncResult{}, nil
	}
	return syncPerCheckout(ctx, a.cfg.Checkouts, a.cfg.CatalogScopes, catalog, a.Name(), a.scanCheckout)
}

func (a *SymbolsAdapter) scanCheckout(ctx context.Context, chk CheckoutInfo) ([]linker.Target, error) {
	var filePaths []string
	err := walkSafeCheckoutFiles(ctx, chk.LocalDir, a.cfg.MaxFilesPerCheckout, func(relPath string, isDir bool) error {
		if !isDir {
			filePaths = append(filePaths, relPath)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		targets []linker.Target
	)
	for _, relPath := range filePaths {
		if ctx.Err() != nil {
			break
		}
		select {
		case a.slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		}

		wg.Add(1)
		go func(rel string) {
			defer func() {
				<-a.slots
				wg.Done()
			}()
			found := a.parseFile(ctx, chk, rel)
			if len(found) == 0 {
				return
			}
			mu.Lock()
			targets = append(targets, found...)
			mu.Unlock()
		}(relPath)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return targets, nil
}

func (a *SymbolsAdapter) parseFile(ctx context.Context, chk CheckoutInfo, relPath string) []linker.Target {
	if _, supported := symbols.DetectLanguage(relPath); !supported {
		return nil
	}
	fullPath := filepath.Join(chk.LocalDir, filepath.FromSlash(relPath))
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return nil
	}
	maxBytes := a.cfg.Limits.FileBytes
	if maxBytes <= 0 {
		maxBytes = symbols.DefaultLimits().FileBytes
	}
	if info.Size() > int64(maxBytes) {
		return nil
	}

	//nolint:gosec // fullPath is bounded under chk.LocalDir by walkSafeCheckoutFiles.
	content, err := os.ReadFile(fullPath)
	if err != nil {
		return nil
	}
	analysis, err := a.analyzer.Analyze(ctx, symbols.File{Path: relPath, Content: content})
	if err != nil {
		// Skip unsupported languages, oversized files, or per-file parse bounds cleanly.
		if errors.Is(err, symbols.ErrUnsupported) || errors.Is(err, symbols.ErrTooLarge) ||
			errors.Is(err, symbols.ErrTimeout) || errors.Is(err, symbols.ErrMemory) {
			return nil
		}
		return nil
	}

	repoKey := RepoKey(chk.Connection, chk.Repository)
	out := make([]linker.Target, 0, len(analysis.Definitions))
	for _, def := range analysis.Definitions {
		if def.Name == "" {
			continue
		}
		var aliases []string
		if def.Container != "" {
			aliases = append(aliases, def.Container+"."+def.Name)
		}
		lines := contextmap.LineRange{Start: def.Range.StartLine, End: def.Range.EndLine}
		if lines.Start < 1 || lines.End < lines.Start {
			lines = contextmap.LineRange{}
		}
		id := contextmap.NodeID{
			Kind:       contextmap.KindSymbol,
			Repository: repoKey,
			Path:       relPath,
			Lines:      lines,
			Ref:        def.Name,
		}
		if id.Validate() != nil {
			continue
		}
		meta := map[string]string{
			"symbolKind": def.Kind,
			"language":   analysis.Language,
		}
		if def.Container != "" {
			meta["container"] = def.Container
		}
		out = append(out, linker.Target{
			ID:         id,
			Title:      formatSymbolTitle(def),
			Aliases:    aliases,
			Connection: chk.Connection,
			Repository: chk.Repository,
			Checkout:   chk.ID,
			Source:     sourceSymbols,
			Metadata:   meta,
		})
	}
	return out
}

func formatSymbolTitle(def symbols.Definition) string {
	if def.Container != "" {
		return fmt.Sprintf("%s.%s", def.Container, def.Name)
	}
	return def.Name
}
