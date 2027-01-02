package adapters

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/r59q/forge-tools/forge-checkouts/service/checkoutspb"
	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
)

// CheckoutInfo describes one readable working copy on local disk.
type CheckoutInfo struct {
	ID         string
	Connection string
	Repository string
	LocalDir   string
}

// CheckoutLister enumerates readable checkouts matching a catalog scope.
type CheckoutLister interface {
	ListCheckouts(ctx context.Context, scope CatalogScope) ([]CheckoutInfo, error)
}

// StaticCheckouts supplies fixed checkout directories (useful for local fixtures and tests).
type StaticCheckouts []CheckoutInfo

// ListCheckouts filters static checkouts by scope.
func (s StaticCheckouts) ListCheckouts(_ context.Context, scope CatalogScope) ([]CheckoutInfo, error) {
	var out []CheckoutInfo
	for _, chk := range s {
		if scope.Matches(chk.Connection, chk.Repository) {
			out = append(out, chk)
		}
	}
	return out, nil
}

// RemoteCheckouts lists ready and retained checkouts from forge-checkouts and resolves
// their mounted read-only directories through CheckoutRoot.
type RemoteCheckouts struct {
	Client      checkoutspb.CheckoutsServiceClient
	Token       forgeauth.Credentials
	Root        CheckoutRoot
	MaxCheckout int
}

// ListCheckouts queries forge-checkouts and maps each readable checkout into Root.Local.
func (r *RemoteCheckouts) ListCheckouts(ctx context.Context, scope CatalogScope) ([]CheckoutInfo, error) {
	if r == nil || r.Client == nil || r.Root.Local == "" {
		return nil, nil
	}
	callCtx, err := AuthCtx(ctx, r.Token)
	if err != nil {
		return nil, err
	}
	resp, err := r.Client.ListCheckouts(callCtx, &checkoutspb.ListCheckoutsRequest{})
	if err != nil {
		return nil, fmt.Errorf("list checkouts: %w", err)
	}
	maxCount := clampPositive(r.MaxCheckout, DefaultMaxCheckouts)
	var out []CheckoutInfo
	for _, chk := range resp.GetCheckouts() {
		if chk.GetState() != "ready" && chk.GetState() != "retained" {
			continue
		}
		repo := chk.GetRepository()
		conn := repo.GetSource()
		repoPath := repo.GetPath()
		if repoPath == "" {
			repoPath = filepath.Base(repo.GetLocalPath())
		}
		if repoPath == "" || !scope.Matches(conn, repoPath) {
			continue
		}
		localDir, resolveErr := r.Root.ResolvePath(chk.GetLocation())
		if resolveErr != nil {
			continue
		}
		out = append(out, CheckoutInfo{
			ID:         chk.GetId(),
			Connection: conn,
			Repository: repoPath,
			LocalDir:   localDir,
		})
		if len(out) >= maxCount {
			break
		}
	}
	return out, nil
}

// CheckoutsConfig configures the checkout file and folder adapter.
type CheckoutsConfig struct {
	Checkouts           CheckoutLister
	CatalogScopes       map[string]CatalogScope
	MaxFilesPerCheckout int
}

// CheckoutsAdapter indexes folders and files from readable checkouts.
type CheckoutsAdapter struct {
	cfg CheckoutsConfig
}

var _ syncer.Adapter = (*CheckoutsAdapter)(nil)

// NewCheckouts creates a CheckoutsAdapter.
func NewCheckouts(cfg CheckoutsConfig) *CheckoutsAdapter {
	cfg.MaxFilesPerCheckout = clampPositive(cfg.MaxFilesPerCheckout, DefaultMaxFiles)
	return &CheckoutsAdapter{cfg: cfg}
}

// Name returns "checkouts".
func (a *CheckoutsAdapter) Name() string { return sourceCheckouts }

// Sync walks readable checkouts in catalog scope and emits KindFolder and KindFile targets.
func (a *CheckoutsAdapter) Sync(ctx context.Context, catalog, _ string) (syncer.SyncResult, error) {
	if a == nil || a.cfg.Checkouts == nil {
		return syncer.SyncResult{}, nil
	}
	return syncPerCheckout(
		ctx, a.cfg.Checkouts, a.cfg.CatalogScopes, catalog, a.Name(),
		func(ctx context.Context, chk CheckoutInfo) ([]linker.Target, error) {
			return walkCheckoutEntries(ctx, chk, a.cfg.MaxFilesPerCheckout)
		},
	)
}

func walkCheckoutEntries(ctx context.Context, chk CheckoutInfo, maxEntries int) ([]linker.Target, error) {
	repoKey := RepoKey(chk.Connection, chk.Repository)
	var out []linker.Target

	err := walkSafeCheckoutFiles(ctx, chk.LocalDir, maxEntries, func(relPath string, isDir bool) error {
		kind := contextmap.KindFile
		if isDir {
			kind = contextmap.KindFolder
		}
		out = append(out, linker.Target{
			ID:         contextmap.NodeID{Kind: kind, Repository: repoKey, Path: relPath},
			Title:      filepath.Base(relPath),
			Connection: chk.Connection,
			Repository: chk.Repository,
			Checkout:   chk.ID,
			Source:     sourceCheckouts,
		})
		return nil
	})
	return out, err
}

func walkSafeCheckoutFiles(
	ctx context.Context,
	rootDir string,
	maxEntries int,
	visit func(relPath string, isDir bool) error,
) error {
	info, err := os.Stat(rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat checkout dir: %w", err)
	}
	if !info.IsDir() {
		return nil
	}

	count := 0
	return filepath.WalkDir(rootDir, func(absPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if absPath == rootDir {
			return nil
		}
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() && isSkippedDir(name) {
			return filepath.SkipDir
		}
		if count >= maxEntries {
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(rootDir, absPath)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		count++
		return visit(slashRel, entry.IsDir())
	})
}

func isSkippedDir(name string) bool {
	return name == ".git" || name == ".evidence" || name == "node_modules" || name == ".next" || name == "vendor"
}
