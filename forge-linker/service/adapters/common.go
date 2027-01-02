// Package adapters implements optional forge source sync adapters, reactor event
// routing, and bounded on-demand exact-ref lookup for forge-linker/service.
package adapters

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	sourceRepositories = "repositories"
	sourceIssues       = "issues"
	sourceChanges      = "changes"
	sourceCheckouts    = "checkouts"
	sourceSymbols      = "symbols"
	sourceConcepts     = "concepts"
	sourceEvidence     = "evidence"
	sourcePipelines    = "pipelines"
	sourceOnDemand     = "ondemand"
)

// Adapter bounds preventing unbounded upstream walks or memory spikes.
const (
	DefaultMaxRepos        = 500
	DefaultMaxRefsPerRepo  = 500
	DefaultMaxItemsPerRepo = 2000
	DefaultMaxCheckouts    = 64
	DefaultMaxFiles        = 5000
	DefaultMaxFileBytes    = 1 << 20
	DefaultMaxSymbolParses = 2
)

// RepoRef identifies one repository on a forge connection.
type RepoRef struct {
	Connection string
	Forge      string
	Repository string
}

// CatalogScope restricts which connections and repositories sync into one catalog.
// Empty slices allow all visible connections or repositories.
type CatalogScope struct {
	Connections  []string
	Repositories []string
}

// Matches reports whether (connection, repository) belongs to this catalog scope.
func (s CatalogScope) Matches(connection, repository string) bool {
	if len(s.Connections) > 0 && !slices.Contains(s.Connections, connection) {
		return false
	}
	if len(s.Repositories) > 0 && !matchesAnyRepo(repository, s.Repositories) {
		return false
	}
	return true
}

func matchesAnyRepo(repo string, allowed []string) bool {
	for _, candidate := range allowed {
		if strings.EqualFold(repo, candidate) {
			return true
		}
	}
	return false
}

// RepoLister enumerates repositories visible within a catalog scope.
type RepoLister interface {
	ListRepoRefs(ctx context.Context, scope CatalogScope) ([]RepoRef, error)
}

// StaticRepoLister supplies a fixed list of repositories when forge-repositories is not configured.
type StaticRepoLister []RepoRef

// ListRepoRefs filters the static list by scope.
func (s StaticRepoLister) ListRepoRefs(_ context.Context, scope CatalogScope) ([]RepoRef, error) {
	var out []RepoRef
	for _, item := range s {
		if scope.Matches(item.Connection, item.Repository) {
			out = append(out, item)
		}
	}
	return out, nil
}

// RepoKey builds the stable forge-context NodeID.Repository key for a connection and repo path.
func RepoKey(connection, repoPath string) string {
	if connection == "" {
		return repoPath
	}
	return connection + "/" + repoPath
}

// AuthCtx attaches Authorization: Bearer metadata when creds is non-nil.
func AuthCtx(ctx context.Context, creds forgeauth.Credentials) (context.Context, error) {
	if creds == nil {
		return ctx, nil
	}
	token, err := creds.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("read service bearer token: %w", err)
	}
	if token == "" {
		return ctx, nil
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), nil
}

// CheckoutRoot maps checkout directory paths reported by forge-checkouts to the
// local read-only mount point inside forge-linker-service.
type CheckoutRoot struct {
	Local    string
	Reported string
}

// ResolvePath safely maps a checkout's reported path into Local, rejecting traversal.
func (r CheckoutRoot) ResolvePath(reported string) (string, error) {
	if r.Local == "" || reported == "" {
		return "", errors.New("checkout root or path is empty")
	}
	localClean := filepath.Clean(r.Local)
	base := localClean
	if r.Reported != "" {
		base = filepath.Clean(r.Reported)
	}
	rel, err := filepath.Rel(base, filepath.Clean(reported))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("checkout path escapes configured root")
	}
	resolved := filepath.Join(localClean, rel)
	checkRel, err := filepath.Rel(localClean, resolved)
	if err != nil || strings.HasPrefix(checkRel, ".."+string(filepath.Separator)) || checkRel == ".." {
		return "", errors.New("resolved checkout path escapes root")
	}
	return resolved, nil
}

func scopeForCatalog(scopes map[string]CatalogScope, catalog string) CatalogScope {
	if scopes == nil {
		return CatalogScope{}
	}
	return scopes[catalog]
}

func clampPositive(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}

// isUnavailableRepoFeature reports gRPC errors indicating a repository lacks an
// optional feature (such as disabled issues or Forgejo without Actions) so one
// repository does not fail an entire catalog sync.
func isUnavailableRepoFeature(err error) bool {
	code := status.Code(err)
	return code == codes.NotFound || code == codes.Unimplemented || code == codes.PermissionDenied
}

func syncPerRepo(
	ctx context.Context,
	token forgeauth.Credentials,
	repos RepoLister,
	scopes map[string]CatalogScope,
	catalog, source string,
	fetch func(callCtx context.Context, repo RepoRef, scope CatalogScope) ([]linker.Target, error),
) (syncer.SyncResult, error) {
	callCtx, err := AuthCtx(ctx, token)
	if err != nil {
		return syncer.SyncResult{}, err
	}
	scope := scopeForCatalog(scopes, catalog)
	list, err := repos.ListRepoRefs(ctx, scope)
	if err != nil {
		return syncer.SyncResult{}, err
	}
	var targets []linker.Target
	for _, repo := range list {
		if ctx.Err() != nil {
			return syncer.SyncResult{}, ctx.Err()
		}
		items, fetchErr := fetch(callCtx, repo, scope)
		if fetchErr != nil {
			return syncer.SyncResult{}, fetchErr
		}
		targets = append(targets, items...)
	}
	return syncer.SyncResult{
		Targets: targets,
		Cursor:  source + ":" + strconv.Itoa(len(targets)),
	}, nil
}

func syncPerCheckout(
	ctx context.Context,
	lister CheckoutLister,
	scopes map[string]CatalogScope,
	catalog, source string,
	scan func(ctx context.Context, chk CheckoutInfo) ([]linker.Target, error),
) (syncer.SyncResult, error) {
	scope := scopeForCatalog(scopes, catalog)
	checkouts, err := lister.ListCheckouts(ctx, scope)
	if err != nil {
		return syncer.SyncResult{}, err
	}
	var targets []linker.Target
	for _, chk := range checkouts {
		if ctx.Err() != nil {
			return syncer.SyncResult{}, ctx.Err()
		}
		items, scanErr := scan(ctx, chk)
		if scanErr != nil {
			return syncer.SyncResult{}, scanErr
		}
		targets = append(targets, items...)
	}
	return syncer.SyncResult{
		Targets: targets,
		Cursor:  source + ":" + strconv.Itoa(len(targets)),
	}, nil
}
