// Package sandbox implements stage.SandboxStage for forge-flows by coordinating
// forge-environments compute sandboxes with credential-free repository staging.
//
// Each flow run receives a dedicated, process-isolated compute sandbox prepared
// at the exact triggered revision. Provider implementations and credentials stay
// outside forge-flows: callers supply an environments.Broker configured with
// their chosen vendor providers and a credential-free RevisionSource (such as
// CheckoutsSource backed by forge-checkouts and forge-connector).
package sandbox

import (
	"context"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	// DefaultTTL is the default lifetime for on-demand sandboxes when a
	// blueprint node leaves SandboxConfig.TTLMinutes at zero.
	DefaultTTL = time.Hour
	// DefaultPollInterval is the default delay between readiness inspections.
	DefaultPollInterval = 500 * time.Millisecond
	// DefaultReadyTimeout bounds how long Prepare waits for a sandbox to become
	// running and report a supported isolation boundary.
	DefaultReadyTimeout = 2 * time.Minute
	// DefaultCleanupTimeout bounds partial-failure resource deletion when
	// Prepare fails or its caller context is cancelled.
	DefaultCleanupTimeout = 30 * time.Second
	// DefaultWorkDirRoot is the default base directory inside each sandbox for
	// run-specific workspaces. Relative paths resolve under the sandbox's
	// default working directory.
	DefaultWorkDirRoot = "forge-flows/runs"
	// DefaultMaxBundleBytes caps Git bundle transfers to match
	// forge-environments' staged workload file limit.
	DefaultMaxBundleBytes = environments.MaxWorkloadFileBytes
)

// Non-secret metadata labels attached to provisioned sandboxes and returned in
// stage.SandboxRef.Labels. The forge-flows/ prefix avoids provider-reserved
// namespaces such as forge-tools/ and daytona.io/.
const (
	// LabelRunID identifies the owning flow run ID.
	LabelRunID = "forge-flows/run-id"
	// LabelBlueprintID identifies the blueprint being executed.
	LabelBlueprintID = "forge-flows/blueprint-id"
	// LabelNodeID identifies the sandbox stage node ID.
	LabelNodeID = "forge-flows/node-id"
	// LabelIsolation records the verified process isolation boundary ("container" or "vm").
	LabelIsolation = "forge-flows/isolation"
	// LabelRepository records the checked-out owner/name repository path.
	LabelRepository = "forge-flows/repository"
	// LabelRevision records the verified full commit SHA checked out in the sandbox.
	LabelRevision = "forge-flows/revision"
)

var (
	// ErrInvalid reports malformed options, stage requests, trigger details or
	// release arguments.
	ErrInvalid = errors.New("sandbox: invalid argument")
	// ErrProvisionFailed reports a failure creating the sandbox or preparing
	// its workspace.
	ErrProvisionFailed = errors.New("sandbox: provisioning failed")
	// ErrNotReady reports that a provisioned sandbox did not reach a running,
	// usable state before the readiness timeout or became inactive or expired.
	ErrNotReady = errors.New("sandbox: not ready")
	// ErrMissingIsolation reports that the environment provider did not prove a
	// supported process isolation boundary (for example, host-local execution or
	// an undeclared/non-isolated class).
	ErrMissingIsolation = errors.New("sandbox: missing process isolation")
	// ErrRevisionMismatch reports that the requested revision could not be
	// resolved or the checked-out workspace HEAD did not match the exact
	// triggered commit.
	ErrRevisionMismatch = errors.New("sandbox: revision mismatch")
	// ErrBundleTooLarge reports that the packaged Git bundle exceeds the
	// configured or forge-environments transfer limit.
	ErrBundleTooLarge = errors.New("sandbox: git bundle exceeds size limit")
	// ErrOwnershipMismatch reports an attempt to release a sandbox handle that
	// belongs to a different run or was not provisioned by this run.
	ErrOwnershipMismatch = errors.New("sandbox: handle ownership mismatch")
)

// IsolationLevel classifies the process isolation boundary verified on a
// provisioned sandbox.
type IsolationLevel string

const (
	// IsolationAny accepts either container-level (namespace/sandbox runtime)
	// or VM-level process isolation, while rejecting unisolated or undeclared
	// environments.
	IsolationAny IsolationLevel = ""
	// IsolationContainer identifies Linux namespace / container sandbox
	// isolation (such as Daytona's default Sysbox container class).
	IsolationContainer IsolationLevel = "container"
	// IsolationVM identifies virtual-machine or microVM process isolation
	// (such as Daytona's linux-vm class).
	IsolationVM IsolationLevel = "vm"
)

// EnvironmentBroker is the narrow forge-environments broker contract used to
// create, inspect, prepare and release isolated sandboxes.
// *environments.Broker satisfies this interface directly.
type EnvironmentBroker interface {
	Create(ctx context.Context, in environments.CreateInput) (environments.Resource, error)
	Get(ctx context.Context, id string) (environments.Resource, error)
	Inspect(ctx context.Context, id string) (environments.Inspection, error)
	RunWorkload(ctx context.Context, id string, in environments.WorkloadInput) (environments.WorkloadResult, error)
	Delete(ctx context.Context, id string) error
}

var _ EnvironmentBroker = (*environments.Broker)(nil)

// RevisionRequest identifies the trusted repository and exact commit to package
// as a credential-free Git bundle for transfer into a sandbox.
type RevisionRequest struct {
	// Connection is the logical forge-connector connection ID, when connected.
	Connection string
	// Repository is the owner/name repository path.
	Repository string
	// Branch is the verified branch associated with the trigger, if known.
	Branch string
	// Commit is the exact full Git commit SHA (40 or 64 lowercase hex chars).
	Commit string
	// MaxBytes caps the returned Git bundle size.
	MaxBytes int
}

// RevisionBundle carries a credential-free Git bundle and the verified commit
// SHA it contains.
type RevisionBundle struct {
	// Commit is the verified full Git commit SHA contained in Bundle.
	Commit string
	// Ref is the bundle ref name pointing to Commit (for example "refs/forge-flows/target").
	Ref string
	// Bundle holds the raw Git bundle bytes to transfer into the sandbox.
	Bundle []byte
}

// RevisionSource packages a trusted repository commit into a credential-free
// Git bundle without exposing forge credentials to the sandbox or forge-flows.
type RevisionSource interface {
	FetchBundle(ctx context.Context, req RevisionRequest) (RevisionBundle, error)
}

// Options configures a Provisioner. Zero-valued durations and limits use
// package defaults.
type Options struct {
	// Broker manages rented compute resources with process isolation. Required.
	Broker EnvironmentBroker
	// Revisions packages trusted repository commits for nodes with
	// SandboxConfig.Checkout enabled.
	Revisions RevisionSource
	// DefaultVendor selects the forge-environments vendor when
	// SandboxConfig.Vendor is empty.
	DefaultVendor string
	// RequiredIsolation sets the minimum process isolation boundary accepted
	// during readiness inspection. IsolationAny (the zero value) accepts
	// container or VM isolation and rejects missing or host-local isolation.
	RequiredIsolation IsolationLevel
	// WorkDirRoot sets the base directory inside each sandbox for run-specific
	// workspaces. Empty uses DefaultWorkDirRoot.
	WorkDirRoot string
	// DefaultTTL sets the on-demand expiration duration when
	// SandboxConfig.TTLMinutes is zero. Zero uses DefaultTTL; negative values
	// leave on-demand sandboxes without an automatic deadline.
	DefaultTTL time.Duration
	// PollInterval sets the wait between readiness inspections. Zero uses DefaultPollInterval.
	PollInterval time.Duration
	// ReadyTimeout bounds how long Prepare waits for readiness. Zero uses DefaultReadyTimeout.
	ReadyTimeout time.Duration
	// CleanupTimeout bounds partial-failure resource deletion. Zero uses DefaultCleanupTimeout.
	CleanupTimeout time.Duration
	// MaxBundleBytes caps Git bundle transfer size. Zero uses DefaultMaxBundleBytes
	// and values above environments.MaxWorkloadFileBytes fail New with ErrInvalid.
	MaxBundleBytes int
	// Now returns the current UTC time for deterministic tests.
	Now func() time.Time
	// Wait pauses between readiness polls for deterministic tests.
	Wait func(ctx context.Context, d time.Duration) error
}
