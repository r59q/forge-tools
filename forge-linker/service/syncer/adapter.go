// Package syncer coordinates manual and periodic target catalog synchronization
// across pluggable forge source adapters with bounded concurrency.
package syncer

import (
	"context"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

// Sync lifecycle states reported in CatalogStatus and SourceStatus.
const (
	StateIdle      = "idle"
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
)

// Default coordinator limits.
const (
	DefaultMaxConcurrent = 2
	DefaultSyncTimeout   = 5 * time.Minute
)

// Coordinator errors. Match with errors.Is.
var (
	// ErrInvalid reports an incomplete or invalid coordinator configuration.
	ErrInvalid = errors.New("syncer: invalid configuration")
	// ErrBusy reports a catalog sync that is already in progress.
	ErrBusy = errors.New("syncer: catalog sync already running")
	// ErrUnknownSource reports a requested source adapter name that is not registered.
	ErrUnknownSource = errors.New("syncer: unknown sync source")
)

// SyncResult holds targets and the updated incremental cursor produced by one adapter run.
type SyncResult struct {
	Targets []linker.Target
	Cursor  string
}

// Adapter fetches linkable targets from one upstream source for a named catalog.
type Adapter interface {
	// Name returns the unique source identifier (for example, "repositories" or "issues").
	Name() string
	// Sync fetches targets for catalog starting from prevCursor (empty on initial sync).
	Sync(ctx context.Context, catalog, prevCursor string) (SyncResult, error)
}

// SourceStatus records the latest sync state and cursor for one source adapter on a catalog.
type SourceStatus struct {
	Source       string
	State        string
	Targets      int
	Cursor       string
	LastSyncedAt time.Time
	LastError    string
}

// CatalogStatus summarizes sync state across all sources for one catalog.
type CatalogStatus struct {
	Catalog     string
	State       string
	StartedAt   time.Time
	CompletedAt time.Time
	LastError   string
	Sources     []SourceStatus
}
