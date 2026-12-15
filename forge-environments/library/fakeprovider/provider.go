// Package fakeprovider supplies an in-memory environments provider for tests
// and local examples without real vendor calls.
package fakeprovider

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

// Call records one routed provider invocation for test assertions.
type Call struct {
	Action     string
	ResourceID string
	Handle     string
	DemoHandle string
	Segment    environments.Segment
}

// Config configures a fake Provider. All fields are optional.
type Config struct {
	Name          string
	Capabilities  *environments.Capabilities
	Now           func() time.Time
	OnCreate      func(context.Context, environments.ProvisionRequest) (environments.Instance, error)
	OnInspect     func(context.Context, string) (environments.ProviderInspection, error)
	OnStop        func(context.Context, string) error
	OnRestart     func(context.Context, string) (environments.Instance, error)
	OnDelete      func(context.Context, string) error
	OnRunWorkload func(context.Context, string, environments.WorkloadInput) (environments.WorkloadResult, error)
	OnOpenDemo    func(context.Context, string, environments.DemoRequest) (environments.DemoAllocation, error)
	OnCloseDemo   func(context.Context, string, string) error
}

type fakeInstance struct {
	resourceID string
	segment    environments.Segment
	handle     string
	address    string
	state      environments.State
	demos      map[string]environments.DemoAllocation
}

// Provider is a thread-safe in-memory implementation of environments.Provider,
// environments.WorkloadRunner and environments.DemoProvider.
type Provider struct {
	name string
	caps environments.Capabilities
	now  func() time.Time
	cfg  Config

	mu        sync.Mutex
	seq       int
	demoSeq   int
	procSeq   int
	instances map[string]*fakeInstance
	calls     []Call
}

// AllCapabilities returns a Capabilities value with every segment and action enabled.
func AllCapabilities() environments.Capabilities {
	return environments.Capabilities{
		Stable:   true,
		OnDemand: true,
		Inspect:  true,
		Stop:     true,
		Restart:  true,
		Delete:   true,
		Workload: true,
		Demo:     true,
	}
}

// New constructs a fake Provider from cfg.
func New(cfg Config) *Provider {
	name := cfg.Name
	if name == "" {
		name = "fake"
	}

	caps := AllCapabilities()
	if cfg.Capabilities != nil {
		caps = *cfg.Capabilities
	}

	now := cfg.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}

	return &Provider{
		name:      name,
		caps:      caps,
		now:       now,
		cfg:       cfg,
		instances: map[string]*fakeInstance{},
	}
}

// Capabilities returns the provider's declared capabilities.
func (p *Provider) Capabilities() environments.Capabilities {
	return p.caps
}

// Create allocates an in-memory instance unless OnCreate is set.
func (p *Provider) Create(ctx context.Context, req environments.ProvisionRequest) (environments.Instance, error) {
	p.record(Call{Action: "create", ResourceID: req.ResourceID, Segment: req.Segment})
	if err := ctx.Err(); err != nil {
		return environments.Instance{}, err
	}
	if p.cfg.OnCreate != nil {
		return p.cfg.OnCreate(ctx, req)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	handle := fmt.Sprintf("%s-vm-%d", p.name, p.seq)
	address := fmt.Sprintf("10.0.0.%d", p.seq)
	p.instances[handle] = &fakeInstance{
		resourceID: req.ResourceID,
		segment:    req.Segment,
		handle:     handle,
		address:    address,
		state:      environments.StateRunning,
		demos:      map[string]environments.DemoAllocation{},
	}

	return environments.Instance{
		Handle:  handle,
		Address: address,
		State:   environments.StateRunning,
	}, nil
}

// Inspect returns the tracked in-memory instance state unless OnInspect is set.
func (p *Provider) Inspect(ctx context.Context, handle string) (environments.ProviderInspection, error) {
	p.record(Call{Action: "inspect", Handle: handle})
	if err := ctx.Err(); err != nil {
		return environments.ProviderInspection{}, err
	}
	if p.cfg.OnInspect != nil {
		return p.cfg.OnInspect(ctx, handle)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	inst, ok := p.instances[handle]
	if !ok {
		return environments.ProviderInspection{}, environments.ErrNotFound
	}

	return environments.ProviderInspection{
		State:      inst.state,
		Address:    inst.address,
		ObservedAt: p.now().UTC(),
		Details: map[string]string{
			"vendor":      p.name,
			"resource_id": inst.resourceID,
			"segment":     string(inst.segment),
		},
	}, nil
}

// Stop marks the in-memory instance stopped unless OnStop is set.
func (p *Provider) Stop(ctx context.Context, handle string) error {
	p.record(Call{Action: "stop", Handle: handle})
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.cfg.OnStop != nil {
		return p.cfg.OnStop(ctx, handle)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	inst, ok := p.instances[handle]
	if !ok {
		return environments.ErrNotFound
	}

	inst.state = environments.StateStopped
	return nil
}

// Restart marks the in-memory instance running unless OnRestart is set.
func (p *Provider) Restart(ctx context.Context, handle string) (environments.Instance, error) {
	p.record(Call{Action: "restart", Handle: handle})
	if err := ctx.Err(); err != nil {
		return environments.Instance{}, err
	}
	if p.cfg.OnRestart != nil {
		return p.cfg.OnRestart(ctx, handle)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	inst, ok := p.instances[handle]
	if !ok {
		return environments.Instance{}, environments.ErrNotFound
	}

	inst.state = environments.StateRunning
	return environments.Instance{
		Handle:  inst.handle,
		Address: inst.address,
		State:   inst.state,
	}, nil
}

// Delete removes the in-memory instance unless OnDelete is set.
func (p *Provider) Delete(ctx context.Context, handle string) error {
	p.record(Call{Action: "delete", Handle: handle})
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.cfg.OnDelete != nil {
		return p.cfg.OnDelete(ctx, handle)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.instances[handle]; !ok {
		return environments.ErrNotFound
	}

	delete(p.instances, handle)
	return nil
}

// RunWorkload runs a simulated command against an in-memory running instance unless OnRunWorkload is set.
func (p *Provider) RunWorkload(ctx context.Context, handle string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
	p.record(Call{Action: "workload", Handle: handle})
	if err := ctx.Err(); err != nil {
		return environments.WorkloadResult{}, err
	}
	if p.cfg.OnRunWorkload != nil {
		return p.cfg.OnRunWorkload(ctx, handle, in)
	}

	p.mu.Lock()
	inst, ok := p.instances[handle]
	running := ok && inst.state == environments.StateRunning
	var procID string
	if running && in.Background {
		p.procSeq++
		procID = fmt.Sprintf("%s-proc-%d", p.name, p.procSeq)
	}
	p.mu.Unlock()
	if !ok {
		return environments.WorkloadResult{}, environments.ErrNotFound
	}
	if !running {
		return environments.WorkloadResult{}, environments.ErrInactive
	}

	now := p.now().UTC()
	if in.Background {
		return environments.WorkloadResult{
			Background: true,
			ProcessID:  procID,
			StartedAt:  now,
		}, nil
	}

	var out bytes.Buffer
	out.WriteString(strings.Join(in.Command, " "))
	if len(in.Stdin) > 0 {
		out.WriteByte('\n')
		out.Write(in.Stdin)
	}

	return environments.WorkloadResult{
		ExitCode:   0,
		Stdout:     out.Bytes(),
		StartedAt:  now,
		FinishedAt: now,
	}, nil
}

// OpenDemo allocates an in-memory temporary demo endpoint unless OnOpenDemo is set.
func (p *Provider) OpenDemo(ctx context.Context, handle string, req environments.DemoRequest) (environments.DemoAllocation, error) {
	p.record(Call{Action: "open_demo", Handle: handle})
	if err := ctx.Err(); err != nil {
		return environments.DemoAllocation{}, err
	}
	if p.cfg.OnOpenDemo != nil {
		return p.cfg.OnOpenDemo(ctx, handle, req)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	inst, ok := p.instances[handle]
	if !ok {
		return environments.DemoAllocation{}, environments.ErrNotFound
	}
	if inst.state != environments.StateRunning {
		return environments.DemoAllocation{}, environments.ErrInactive
	}

	p.demoSeq++
	demoHandle := fmt.Sprintf("%s-demo-%d", p.name, p.demoSeq)
	alloc := environments.DemoAllocation{
		Handle:    demoHandle,
		URL:       fmt.Sprintf("%s://%s:%d/%s", req.Protocol, inst.address, req.Port, demoHandle),
		ExpiresAt: req.ExpiresAt,
		Access:    environments.DemoAccessBearerLink,
		Details: map[string]string{
			"vendor": p.name,
			"scope":  "port",
		},
	}
	inst.demos[demoHandle] = alloc

	return alloc, nil
}

// CloseDemo removes an in-memory temporary demo endpoint unless OnCloseDemo is set.
func (p *Provider) CloseDemo(ctx context.Context, handle, demoHandle string) error {
	p.record(Call{Action: "close_demo", Handle: handle, DemoHandle: demoHandle})
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.cfg.OnCloseDemo != nil {
		return p.cfg.OnCloseDemo(ctx, handle, demoHandle)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	inst, ok := p.instances[handle]
	if !ok {
		return environments.ErrNotFound
	}
	if _, exists := inst.demos[demoHandle]; !exists {
		return environments.ErrNotFound
	}

	delete(inst.demos, demoHandle)
	return nil
}

// Calls returns a snapshot of all calls received by this provider.
func (p *Provider) Calls() []Call {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]Call, len(p.calls))
	copy(out, p.calls)
	return out
}

// InstanceCount returns the number of currently tracked instances.
func (p *Provider) InstanceCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.instances)
}

// HasInstance reports whether handle exists in the fake provider.
func (p *Provider) HasInstance(handle string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	_, ok := p.instances[handle]
	return ok
}

// DemoCount returns the number of active demos on handle.
func (p *Provider) DemoCount(handle string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	inst, ok := p.instances[handle]
	if !ok {
		return 0
	}

	return len(inst.demos)
}

// HasDemo reports whether demoHandle exists on handle.
func (p *Provider) HasDemo(handle, demoHandle string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	inst, ok := p.instances[handle]
	if !ok {
		return false
	}

	_, exists := inst.demos[demoHandle]
	return exists
}

func (p *Provider) record(c Call) {
	p.mu.Lock()
	p.calls = append(p.calls, c)
	p.mu.Unlock()
}
