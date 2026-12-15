package daytona

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

// Labels the provider sets on every sandbox. Spec labels must not use the
// reserved prefixes.
const (
	LabelResourceID = "forge-tools/resource-id"
	LabelName       = "forge-tools/name"
	namePrefix      = "forge-"
)

func reservedLabelPrefixes() []string {
	return []string{"forge-tools/", "daytona.io/", "daytona/"}
}

// Provider rents on-demand Daytona sandboxes, runs remote workloads inside
// them and exposes temporary signed browser preview endpoints. It implements
// environments.Provider, environments.WorkloadRunner and
// environments.DemoProvider.
type Provider struct {
	client *Client
	now    func() time.Time
}

var (
	_ environments.Provider       = (*Provider)(nil)
	_ environments.WorkloadRunner = (*Provider)(nil)
	_ environments.DemoProvider   = (*Provider)(nil)
)

// New validates cfg and returns a Provider. Missing or insecure
// configuration fails with ErrConfig, so the vendor is never registered.
func New(cfg Config) (*Provider, error) {
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}

	return &Provider{
		client: client,
		now:    client.cfg.now,
	}, nil
}

// Client returns the provider's authenticated vendor connection for remote
// work and preview access.
func (p *Provider) Client() *Client {
	return p.client
}

// Capabilities reports on-demand lifecycle, remote workload and temporary demo
// support. Stable resources fail with environments.ErrUnsupported.
func (p *Provider) Capabilities() environments.Capabilities {
	return environments.Capabilities{
		OnDemand: true,
		Inspect:  true,
		Stop:     true,
		Restart:  true,
		Delete:   true,
		Workload: true,
		Demo:     true,
	}
}

// Create creates a sandbox named after the broker resource and waits until
// it is started. On failure it returns the sandbox ID, or the name when the
// vendor may have created it unseen, so the broker can still delete it.
func (p *Provider) Create(ctx context.Context, req environments.ProvisionRequest) (environments.Instance, error) {
	body, err := p.sandboxRequest(req)
	if err != nil {
		return environments.Instance{}, err
	}

	sb, err := p.client.CreateSandbox(ctx, body)
	if err != nil {
		return environments.Instance{Handle: recoveryHandle(body.Name, err)}, fmt.Errorf("daytona: create: %w", err)
	}
	if sb.ID == "" {
		return environments.Instance{Handle: body.Name}, fmt.Errorf("%w: daytona create returned no sandbox id", environments.ErrProvider)
	}

	inst := environments.Instance{Handle: sb.ID}
	if !isStarted(sb.State) {
		if _, err = p.waitFor(ctx, sb.ID, isStarted); err != nil {
			return inst, fmt.Errorf("daytona: wait for start: %w", err)
		}
	}

	inst.State = environments.StateRunning
	return inst, nil
}

// recoveryHandle returns name unless the vendor clearly rejected the create.
func recoveryHandle(name string, err error) string {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return name
	}

	rejected := apiErr.Status >= 400 && apiErr.Status < 500
	ambiguous := apiErr.Status == http.StatusRequestTimeout || apiErr.Status == http.StatusConflict
	if rejected && !ambiguous {
		return ""
	}

	return name
}

func (p *Provider) sandboxRequest(req environments.ProvisionRequest) (SandboxRequest, error) {
	if req.Segment != environments.SegmentOnDemand {
		return SandboxRequest{}, fmt.Errorf("%w: daytona supports only %s", environments.ErrUnsupported, environments.SegmentOnDemand)
	}
	if req.ResourceID == "" {
		return SandboxRequest{}, fmt.Errorf("%w: missing resource id", environments.ErrInvalid)
	}
	if req.Spec.Profile != "" {
		return SandboxRequest{}, fmt.Errorf("%w: daytona sizes come from the snapshot, not a profile", environments.ErrUnsupported)
	}

	labels, err := sandboxLabels(req)
	if err != nil {
		return SandboxRequest{}, err
	}

	cfg := p.client.cfg
	return SandboxRequest{
		Name:               namePrefix + req.ResourceID,
		Snapshot:           firstNonEmpty(req.Spec.Image, cfg.snapshot),
		Target:             firstNonEmpty(req.Spec.Region, cfg.target),
		Labels:             labels,
		Public:             false,
		AutoStopInterval:   cloneInt(cfg.autoStop),
		AutoDeleteInterval: -1,
	}, nil
}

func sandboxLabels(req environments.ProvisionRequest) (map[string]string, error) {
	for key := range req.Spec.Labels {
		if hasReservedPrefix(key) {
			return nil, fmt.Errorf("%w: label %q uses a reserved prefix", environments.ErrInvalid, key)
		}
	}

	labels := maps.Clone(req.Spec.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	labels[LabelResourceID] = req.ResourceID
	if req.Spec.Name != "" {
		labels[LabelName] = req.Spec.Name
	}

	return labels, nil
}

func hasReservedPrefix(key string) bool {
	lower := strings.ToLower(key)
	for _, prefix := range reservedLabelPrefixes() {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}

	return false
}

// Inspect reports the live sandbox state. Details never include the env.
func (p *Provider) Inspect(ctx context.Context, handle string) (environments.ProviderInspection, error) {
	sb, err := p.client.GetSandbox(ctx, handle)
	if err != nil {
		return environments.ProviderInspection{}, fmt.Errorf("daytona: inspect: %w", err)
	}

	return environments.ProviderInspection{
		State:      brokerState(sb.State),
		ObservedAt: p.now(),
		Details:    p.details(sb),
	}, nil
}

func (p *Provider) details(sb Sandbox) map[string]string {
	out := map[string]string{
		"vendor":      Vendor,
		"sandbox_id":  sb.ID,
		"state":       sb.State,
		"recoverable": strconv.FormatBool(sb.Recoverable),
	}

	optional := map[string]string{
		"sandbox_name":  sb.Name,
		"desired_state": sb.DesiredState,
		"class":         sb.Class,
		"target":        sb.Target,
	}
	if sb.ErrorReason != "" {
		optional["error_reason"] = p.client.message([]byte(sb.ErrorReason))
	}
	for k, v := range optional {
		if v != "" {
			out[k] = v
		}
	}

	return out
}

// Stop stops a started sandbox and waits until it is stopped. A sandbox that
// is already stopped, archived or paused succeeds without a vendor call.
func (p *Provider) Stop(ctx context.Context, handle string) error {
	sb, err := p.settle(ctx, handle)
	if err != nil {
		return fmt.Errorf("daytona: stop: %w", err)
	}
	if isStopped(sb.State) {
		return nil
	}
	if isFailed(sb.State) {
		return fmt.Errorf("daytona: stop: %w", p.failure(sb))
	}

	if err = p.client.StopSandbox(ctx, handle); err != nil {
		return fmt.Errorf("daytona: stop: %w", err)
	}
	if _, err = p.waitFor(ctx, handle, isStopped); err != nil {
		return fmt.Errorf("daytona: wait for stop: %w", err)
	}

	return nil
}

// Restart stops the sandbox if needed, starts it and waits until it is
// started. Daytona has no in-place restart, so processes do not survive.
func (p *Provider) Restart(ctx context.Context, handle string) (environments.Instance, error) {
	if err := p.Stop(ctx, handle); err != nil {
		return environments.Instance{}, fmt.Errorf("daytona: restart: %w", err)
	}
	if err := p.client.StartSandbox(ctx, handle); err != nil {
		return environments.Instance{}, fmt.Errorf("daytona: restart: start: %w", err)
	}
	if _, err := p.waitFor(ctx, handle, isStarted); err != nil {
		return environments.Instance{}, fmt.Errorf("daytona: restart: wait for start: %w", err)
	}

	return environments.Instance{Handle: handle, State: environments.StateRunning}, nil
}

// Delete destroys the sandbox and waits until Daytona no longer finds it.
// A sandbox that is already gone fails with an error wrapping
// environments.ErrNotFound, which the broker treats as removed.
func (p *Provider) Delete(ctx context.Context, handle string) error {
	if err := p.requestDelete(ctx, handle); err != nil {
		return fmt.Errorf("daytona: delete: %w", err)
	}

	never := func(string) bool { return false }
	_, err := p.waitFor(ctx, handle, never)
	if errors.Is(err, environments.ErrNotFound) {
		return nil
	}

	return fmt.Errorf("daytona: wait for delete: %w", err)
}

// requestDelete retries once after a busy sandbox settles.
func (p *Provider) requestDelete(ctx context.Context, handle string) error {
	err := p.client.DeleteSandbox(ctx, handle)
	if !errors.Is(err, environments.ErrConflict) {
		return err
	}

	if _, err = p.settle(ctx, handle); err != nil {
		return err
	}

	return p.client.DeleteSandbox(ctx, handle)
}

// Resolve returns a started sandbox for remote work and preview access.
// Stopped or busy sandboxes fail with environments.ErrInactive.
func (p *Provider) Resolve(ctx context.Context, handle string) (Sandbox, error) {
	sb, err := p.client.GetSandbox(ctx, handle)
	if err != nil {
		return Sandbox{}, fmt.Errorf("daytona: resolve: %w", err)
	}
	if !isStarted(sb.State) {
		return Sandbox{}, fmt.Errorf("%w: daytona sandbox is %s", environments.ErrInactive, sb.State)
	}

	return sb, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}
