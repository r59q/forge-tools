package sandbox

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type activeLease struct {
	runID  string
	nodeID string
	ref    stage.SandboxRef
}

// Provisioner implements stage.SandboxStage by provisioning isolated compute
// resources through forge-environments and preparing the exact triggered
// revision in a run-specific workspace without exposing forge credentials.
//
// Provisioner is safe for concurrent use across independent flow runs.
type Provisioner struct {
	broker            EnvironmentBroker
	revisions         RevisionSource
	defaultVendor     string
	requiredIsolation IsolationLevel
	workDirRoot       string
	defaultTTL        time.Duration
	pollInterval      time.Duration
	readyTimeout      time.Duration
	cleanupTimeout    time.Duration
	maxBundleBytes    int
	nowFn             func() time.Time
	waitFn            func(context.Context, time.Duration) error

	mu     sync.Mutex
	leases map[string]activeLease
}

var _ stage.SandboxStage = (*Provisioner)(nil)

// New validates opts and returns a Provisioner ready to serve stage.SandboxStage.
func New(opts Options) (*Provisioner, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}

	workDirRoot := opts.WorkDirRoot
	if workDirRoot == "" {
		workDirRoot = DefaultWorkDirRoot
	}

	defaultTTL := opts.DefaultTTL
	if defaultTTL == 0 {
		defaultTTL = DefaultTTL
	}

	maxBundle := opts.MaxBundleBytes
	if maxBundle == 0 {
		maxBundle = DefaultMaxBundleBytes
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	waitFn := opts.Wait
	if waitFn == nil {
		waitFn = defaultWait
	}

	return &Provisioner{
		broker:            opts.Broker,
		revisions:         opts.Revisions,
		defaultVendor:     opts.DefaultVendor,
		requiredIsolation: opts.RequiredIsolation,
		workDirRoot:       path.Clean(workDirRoot),
		defaultTTL:        defaultTTL,
		pollInterval:      defaultDuration(opts.PollInterval, DefaultPollInterval),
		readyTimeout:      defaultDuration(opts.ReadyTimeout, DefaultReadyTimeout),
		cleanupTimeout:    defaultDuration(opts.CleanupTimeout, DefaultCleanupTimeout),
		maxBundleBytes:    maxBundle,
		nowFn:             nowFn,
		waitFn:            waitFn,
		leases:            make(map[string]activeLease),
	}, nil
}

// Prepare provisions a run-specific, process-isolated sandbox, waits for
// readiness, verifies the isolation boundary and prepares the exact triggered
// revision when Checkout is enabled.
//
// On any failure after resource creation, Prepare deletes only the partially
// created sandbox and returns a zero SandboxRef. On success, the sandbox stays
// valid until the caller invokes Release.
func (p *Provisioner) Prepare(ctx context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
	v, err := p.validateRequest(req)
	if err != nil {
		return stage.SandboxRef{}, err
	}
	if err := ctx.Err(); err != nil {
		return stage.SandboxRef{}, err
	}

	createIn := buildCreateInput(req, v)
	res, err := p.broker.Create(ctx, createIn)
	if err != nil {
		return stage.SandboxRef{}, fmt.Errorf("%w: create %s sandbox: %w", ErrProvisionFailed, v.vendor, err)
	}
	if res.ID == "" {
		return stage.SandboxRef{}, fmt.Errorf("%w: broker returned empty resource id", ErrProvisionFailed)
	}

	level, err := p.waitForReadyAndIsolation(ctx, res.ID)
	if err != nil {
		return stage.SandboxRef{}, p.cleanupPartial(ctx, res.ID, err)
	}

	targetDir := p.runWorkDir(req.Run.ID, req.NodeID, res.ID)
	workDir, verifiedCommit, err := p.prepareWorkspace(ctx, res.ID, targetDir, v)
	if err != nil {
		return stage.SandboxRef{}, p.cleanupPartial(ctx, res.ID, err)
	}

	ref := buildSandboxRef(req, res, workDir, verifiedCommit, level)
	if err := ref.Validate(); err != nil {
		return stage.SandboxRef{}, p.cleanupPartial(ctx, res.ID, fmt.Errorf("%w: %w", ErrProvisionFailed, err))
	}

	p.mu.Lock()
	p.leases[ref.ID] = activeLease{
		runID:  req.Run.ID,
		nodeID: req.NodeID,
		ref:    cloneSandboxRef(ref),
	}
	p.mu.Unlock()

	return ref, nil
}

// Release tears down the sandbox identified by ref after verifying that it
// belongs to run.ID. Release is idempotent once the sandbox has been deleted
// and never deletes unrelated broker resources or sandboxes owned by other runs.
func (p *Provisioner) Release(ctx context.Context, run stage.Run, ref stage.SandboxRef) error {
	if err := run.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := ref.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	alreadyGone, err := p.verifyReleaseOwnership(ctx, run.ID, ref.ID)
	if err != nil {
		return err
	}
	if alreadyGone {
		return nil
	}

	if err := p.broker.Delete(ctx, ref.ID); err != nil && !errors.Is(err, environments.ErrNotFound) {
		return fmt.Errorf("sandbox: release %s: %w", ref.ID, err)
	}

	p.mu.Lock()
	delete(p.leases, ref.ID)
	p.mu.Unlock()

	return nil
}

// Active returns a cloned SandboxRef for an unreleased sandbox tracked by this
// Provisioner.
func (p *Provisioner) Active(id string) (stage.SandboxRef, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	lease, ok := p.leases[id]
	if !ok {
		return stage.SandboxRef{}, false
	}

	return cloneSandboxRef(lease.ref), true
}

// ActiveCount returns the number of currently unreleased sandboxes tracked by
// this Provisioner.
func (p *Provisioner) ActiveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.leases)
}

func (p *Provisioner) verifyReleaseOwnership(ctx context.Context, runID, resourceID string) (alreadyGone bool, err error) {
	p.mu.Lock()
	lease, tracked := p.leases[resourceID]
	p.mu.Unlock()

	if tracked {
		if lease.runID != runID {
			return false, fmt.Errorf("%w: sandbox %s belongs to run %q, not %q", ErrOwnershipMismatch, resourceID, lease.runID, runID)
		}
		return false, nil
	}

	res, err := p.broker.Get(ctx, resourceID)
	if errors.Is(err, environments.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("sandbox: verify ownership of %s: %w", resourceID, err)
	}

	owner := res.Spec.Labels[LabelRunID]
	if owner == "" || owner != runID {
		return false, fmt.Errorf("%w: sandbox %s is owned by %q, not run %q", ErrOwnershipMismatch, resourceID, owner, runID)
	}

	return false, nil
}

func (p *Provisioner) cleanupPartial(ctx context.Context, resourceID string, cause error) error {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.cleanupTimeout)
	defer cancel()

	if err := p.broker.Delete(cleanCtx, resourceID); err != nil && !errors.Is(err, environments.ErrNotFound) {
		return errors.Join(cause, fmt.Errorf("sandbox: partial-failure cleanup %s: %w", resourceID, err))
	}

	return cause
}

func (p *Provisioner) runWorkDir(runID, nodeID, resourceID string) string {
	shortID := resourceID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}

	leaf := fmt.Sprintf("%s-%s-%s", sanitizeSlug(runID), sanitizeSlug(nodeID), sanitizeSlug(shortID))
	return path.Join(p.workDirRoot, leaf)
}

func (p *Provisioner) now() time.Time {
	return p.nowFn().UTC()
}

func (p *Provisioner) wait(ctx context.Context, d time.Duration) error {
	return p.waitFn(ctx, d)
}

func buildCreateInput(req stage.SandboxRequest, v validatedRequest) environments.CreateInput {
	labels := maps.Clone(req.Config.Labels)
	if labels == nil {
		labels = make(map[string]string, 5)
	}
	labels[LabelRunID] = req.Run.ID
	labels[LabelBlueprintID] = req.Run.BlueprintID
	labels[LabelNodeID] = req.NodeID
	labels[LabelRepository] = v.repository
	if v.commit != "" {
		labels[LabelRevision] = v.commit
	}

	return environments.CreateInput{
		Vendor:  v.vendor,
		Segment: v.segment,
		Spec: environments.Spec{
			Name:    fmt.Sprintf("flow-%s-%s", sanitizeSlug(req.Run.ID), sanitizeSlug(req.NodeID)),
			Image:   req.Config.Image,
			Profile: req.Config.Profile,
			Region:  req.Config.Region,
			Labels:  labels,
		},
		ExpiresAt: cloneTimePtr(v.expiresAt),
	}
}

func buildSandboxRef(
	req stage.SandboxRequest,
	res environments.Resource,
	workDir string,
	verifiedCommit string,
	level IsolationLevel,
) stage.SandboxRef {
	labels := maps.Clone(req.Config.Labels)
	if labels == nil {
		labels = make(map[string]string, 4)
	}
	labels[LabelRunID] = req.Run.ID
	labels[LabelBlueprintID] = req.Run.BlueprintID
	labels[LabelNodeID] = req.NodeID
	labels[LabelIsolation] = string(level)

	return stage.SandboxRef{
		ID:         res.ID,
		Vendor:     res.Vendor,
		Segment:    string(res.Segment),
		WorkDir:    workDir,
		Repository: req.Trigger.Repository,
		BaseBranch: req.Trigger.Branch,
		BaseCommit: verifiedCommit,
		ExpiresAt:  cloneTimePtr(res.ExpiresAt),
		Labels:     labels,
	}
}

func cloneSandboxRef(ref stage.SandboxRef) stage.SandboxRef {
	ref.ExpiresAt = cloneTimePtr(ref.ExpiresAt)
	ref.Labels = maps.Clone(ref.Labels)
	return ref
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}

	cp := t.UTC()
	return &cp
}

func defaultDuration(v, fallback time.Duration) time.Duration {
	if v == 0 {
		return fallback
	}

	return v
}
