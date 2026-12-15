// Package environments manages rented compute resources across pluggable vendors.
//
// The broker owns resource identity, lifecycle state, concurrency safety and
// expiration policy, while providers own VM or hardware operations. Rented
// compute resources managed by this package are distinct from native forge
// repository environments.
package environments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"
)

const redactedValue = "[REDACTED]"

var (
	// ErrInvalid means an argument, deadline or configuration value is malformed.
	ErrInvalid = errors.New("environments: invalid argument")
	// ErrNotFound means a resource or demo endpoint does not exist.
	ErrNotFound = errors.New("environments: not found")
	// ErrUnknownVendor means no provider is registered for the requested vendor.
	ErrUnknownVendor = errors.New("environments: unknown vendor")
	// ErrUnsupported means the selected provider does not support the requested segment or action.
	ErrUnsupported = errors.New("environments: unsupported capability")
	// ErrInvalidTransition means an action is not allowed in the resource's current state.
	ErrInvalidTransition = errors.New("environments: invalid state transition")
	// ErrConflict means another operation is in progress or metadata invariants were violated.
	ErrConflict = errors.New("environments: conflicting operation")
	// ErrExpired means an on-demand resource has reached or passed its expiration deadline.
	ErrExpired = errors.New("environments: resource expired")
	// ErrInactive means a resource is not running and cannot accept workloads or demos.
	ErrInactive = errors.New("environments: resource inactive")
	// ErrProvider means a provider returned an invalid result.
	ErrProvider = errors.New("environments: provider failure")
)

// Segment classifies the lifecycle management policy of a rented resource.
type Segment string

const (
	// SegmentStable identifies explicitly managed resources that cannot expire.
	SegmentStable Segment = "stable"
	// SegmentOnDemand identifies resources that accept an optional absolute expiration.
	SegmentOnDemand Segment = "on_demand"
)

// State describes the broker-tracked lifecycle state of a rented resource.
type State string

const (
	// StateCreating marks a resource whose creation is in progress.
	StateCreating State = "creating"
	// StateRunning marks an active resource ready for workloads and demos.
	StateRunning State = "running"
	// StateStopping marks a resource currently being stopped.
	StateStopping State = "stopping"
	// StateStopped marks an inactive resource that can be inspected, restarted or deleted.
	StateStopped State = "stopped"
	// StateRestarting marks a resource currently being restarted.
	StateRestarting State = "restarting"
	// StateDeleting marks a resource whose cleanup is in progress.
	StateDeleting State = "deleting"
	// StateFailed marks a resource whose operation failed or was interrupted; any provider handle is preserved for cleanup.
	StateFailed State = "failed"
)

// Spec describes the requested compute shape for a rented VM or hardware resource.
type Spec struct {
	Name    string            `json:"name,omitempty"`
	Image   string            `json:"image,omitempty"`
	Profile string            `json:"profile,omitempty"`
	Region  string            `json:"region,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// Resource describes a broker-managed rented VM or hardware resource.
// It is distinct from native forge repository environments.
type Resource struct {
	ID        string     `json:"id"`
	Vendor    string     `json:"vendor"`
	Segment   Segment    `json:"segment"`
	State     State      `json:"state"`
	Spec      Spec       `json:"spec"`
	Address   string     `json:"address,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// ExpiredAt reports whether an on-demand resource has reached or passed now.
// Stable resources and on-demand resources without a deadline never expire.
func (r Resource) ExpiredAt(now time.Time) bool {
	if r.Segment != SegmentOnDemand || r.ExpiresAt == nil {
		return false
	}

	return !now.Before(*r.ExpiresAt)
}

// CreateInput requests a new rented resource from a registered vendor.
// ExpiresAt is optional for SegmentOnDemand and forbidden for SegmentStable.
type CreateInput struct {
	Vendor    string
	Segment   Segment
	Spec      Spec
	ExpiresAt *time.Time
}

// Inspection combines broker metadata with live observations from the provider.
type Inspection struct {
	Resource      Resource
	ProviderState State
	Address       string
	ObservedAt    time.Time
	Details       map[string]string
	Expired       bool
	Demos         []DemoEndpoint
}

const (
	// MaxWorkloadOutputBytes caps each workload output stream (stdout and stderr) at 1 MiB.
	MaxWorkloadOutputBytes = 1 << 20
	// MaxWorkloadFiles caps the number of files staged in one workload request.
	MaxWorkloadFiles = 256
	// MaxWorkloadFileBytes caps total staged file content in one workload request at 16 MiB.
	MaxWorkloadFileBytes = 16 << 20
)

// WorkloadInput describes a command, optional staged files and payload to run on
// a running resource. Files are staged relative to WorkDir (or the resource's
// default working directory when WorkDir is empty) before Command runs. When
// Background is true, the command starts and continues running after RunWorkload
// returns; Timeout then bounds startup rather than process lifetime.
type WorkloadInput struct {
	Command    []string
	WorkDir    string
	Env        map[string]string
	Stdin      []byte
	Files      map[string][]byte
	Timeout    time.Duration
	Background bool
}

// WorkloadResult reports the outcome of a workload executed on a running resource.
// Stdout and Stderr are each bounded to MaxWorkloadOutputBytes, with
// StdoutTruncated and StderrTruncated reporting omitted bytes. When Background
// is true, the command continues running in the resource and ProcessID holds the
// provider's opaque handle for it.
type WorkloadResult struct {
	ResourceID      string
	ExitCode        int
	Stdout          []byte
	Stderr          []byte
	StdoutTruncated bool
	StderrTruncated bool
	Background      bool
	ProcessID       string
	StartedAt       time.Time
	FinishedAt      time.Time
}

// DemoInput requests a temporary demo endpoint targeting a port on a running resource.
// Protocol defaults to "http". ExpiresAt is optional and must be in the future.
type DemoInput struct {
	Port      int
	Protocol  string
	Name      string
	ExpiresAt *time.Time
}

// DemoAccess describes who can open a temporary demo endpoint.
type DemoAccess string

const (
	// DemoAccessBearerLink means anyone holding the temporary URL can open it
	// in a browser without provider or forge credentials until it expires or is closed.
	DemoAccessBearerLink DemoAccess = "bearer_link"
)

// DemoEndpoint describes an active temporary demo endpoint on a running resource.
// Formatting or logging it redacts URL so bearer access links stay out of logs.
type DemoEndpoint struct {
	ID         string            `json:"id"`
	ResourceID string            `json:"resource_id"`
	URL        string            `json:"url"`
	Port       int               `json:"port"`
	Protocol   string            `json:"protocol"`
	Name       string            `json:"name,omitempty"`
	Access     DemoAccess        `json:"access,omitempty"`
	Details    map[string]string `json:"details,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
}

// ExpiredAt reports whether the demo endpoint has reached or passed now.
func (d DemoEndpoint) ExpiredAt(now time.Time) bool {
	return d.ExpiresAt != nil && !now.Before(*d.ExpiresAt)
}

// String formats metadata without the sensitive demo URL.
func (d DemoEndpoint) String() string {
	return fmt.Sprintf(
		"DemoEndpoint{ID:%q ResourceID:%q URL:%q Port:%d Protocol:%q Name:%q Access:%q CreatedAt:%s ExpiresAt:%s}",
		d.ID, d.ResourceID, redactIfSet(d.URL), d.Port, d.Protocol, d.Name, d.Access,
		formatTime(d.CreatedAt), formatTimePtr(d.ExpiresAt),
	)
}

// GoString formats metadata without the sensitive demo URL.
func (d DemoEndpoint) GoString() string { return d.String() }

// Format writes the redacted representation for every fmt verb.
func (d DemoEndpoint) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(d.String())) }

// LogValue returns structured log attributes with URL redacted.
func (d DemoEndpoint) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("id", d.ID),
		slog.String("resource_id", d.ResourceID),
		slog.String("url", redactIfSet(d.URL)),
		slog.Int("port", d.Port),
		slog.String("protocol", d.Protocol),
	}
	if d.Name != "" {
		attrs = append(attrs, slog.String("name", d.Name))
	}
	if d.Access != "" {
		attrs = append(attrs, slog.String("access", string(d.Access)))
	}
	if !d.CreatedAt.IsZero() {
		attrs = append(attrs, slog.Time("created_at", d.CreatedAt))
	}
	if d.ExpiresAt != nil {
		attrs = append(attrs, slog.Time("expires_at", *d.ExpiresAt))
	}

	return slog.GroupValue(attrs...)
}

// DemoRecord persists a temporary demo endpoint together with its provider cleanup handle.
// Formatting or logging it redacts ProviderHandle and Endpoint.URL.
type DemoRecord struct {
	Endpoint       DemoEndpoint `json:"endpoint"`
	ProviderHandle string       `json:"provider_handle,omitempty"`
	Failed         bool         `json:"failed,omitempty"`
}

// String formats metadata without the sensitive provider handle or demo URL.
func (d DemoRecord) String() string {
	return fmt.Sprintf("DemoRecord{Endpoint:%s ProviderHandle:%q Failed:%t}", d.Endpoint.String(), redactIfSet(d.ProviderHandle), d.Failed)
}

// GoString formats metadata without the sensitive provider handle or demo URL.
func (d DemoRecord) GoString() string { return d.String() }

// Format writes the redacted representation for every fmt verb.
func (d DemoRecord) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(d.String())) }

// LogValue returns structured log attributes with ProviderHandle and Endpoint.URL redacted.
func (d DemoRecord) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("endpoint", d.Endpoint),
		slog.String("provider_handle", redactIfSet(d.ProviderHandle)),
		slog.Bool("failed", d.Failed),
	)
}

// Record persists broker resource metadata alongside provider handles needed for lifecycle and cleanup.
type Record struct {
	Resource       Resource              `json:"resource"`
	ProviderHandle string                `json:"provider_handle,omitempty"`
	Demos          map[string]DemoRecord `json:"demos,omitempty"`
}

// Snapshot is a complete metadata snapshot keyed by broker resource ID.
type Snapshot struct {
	Resources map[string]Record `json:"resources"`
}

// Store persists isolated snapshots. Update must commit successful callbacks
// atomically, leave failed callbacks unchanged and serialize concurrent access.
type Store interface {
	Read(context.Context) (Snapshot, error)
	Update(context.Context, func(*Snapshot) error) error
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}

	cp := t.UTC()
	return &cp
}

func cloneSpec(s Spec) Spec {
	s.Labels = maps.Clone(s.Labels)
	return s
}

func cloneResource(r Resource) Resource {
	r.Spec = cloneSpec(r.Spec)
	r.ExpiresAt = cloneTimePtr(r.ExpiresAt)
	return r
}

func cloneDemoEndpoint(d DemoEndpoint) DemoEndpoint {
	d.ExpiresAt = cloneTimePtr(d.ExpiresAt)
	d.Details = cloneDetails(d.Details)
	return d
}

func redactIfSet(v string) string {
	if v == "" {
		return ""
	}

	return redactedValue
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339)
}

func formatTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}

	return formatTime(*t)
}

func cloneDemoRecord(d DemoRecord) DemoRecord {
	d.Endpoint = cloneDemoEndpoint(d.Endpoint)
	return d
}

func cloneRecord(r Record) Record {
	r.Resource = cloneResource(r.Resource)
	if r.Demos != nil {
		demos := make(map[string]DemoRecord, len(r.Demos))
		for id, d := range r.Demos {
			demos[id] = cloneDemoRecord(d)
		}
		r.Demos = demos
	}

	return r
}

func cloneSnapshot(s Snapshot) Snapshot {
	if s.Resources == nil {
		return Snapshot{}
	}

	resources := make(map[string]Record, len(s.Resources))
	for id, r := range s.Resources {
		resources[id] = cloneRecord(r)
	}

	return Snapshot{Resources: resources}
}
