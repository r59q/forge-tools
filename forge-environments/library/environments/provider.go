package environments

import (
	"context"
	"time"
)

// Capabilities declares which environment segments and operations a provider supports.
type Capabilities struct {
	Stable   bool
	OnDemand bool
	Inspect  bool
	Stop     bool
	Restart  bool
	Delete   bool
	Workload bool
	Demo     bool
}

// SupportsSegment reports whether the provider supports creating resources in segment.
func (c Capabilities) SupportsSegment(segment Segment) bool {
	switch segment {
	case SegmentStable:
		return c.Stable
	case SegmentOnDemand:
		return c.OnDemand
	default:
		return false
	}
}

// ProvisionRequest carries broker-validated inputs to Provider.Create.
type ProvisionRequest struct {
	ResourceID string
	Segment    Segment
	Spec       Spec
}

// Instance describes a provider-managed VM or hardware instance.
// On partial creation failures, providers should still populate Handle so the
// broker retains it for cleanup.
type Instance struct {
	Handle  string
	Address string
	State   State
}

// ProviderInspection reports live provider-side status for a resource handle.
type ProviderInspection struct {
	State      State
	Address    string
	ObservedAt time.Time
	Details    map[string]string
}

// DemoRequest carries broker-validated inputs to DemoProvider.OpenDemo.
type DemoRequest struct {
	DemoID    string
	Port      int
	Protocol  string
	Name      string
	ExpiresAt *time.Time
}

// DemoAllocation describes a provider-side temporary demo endpoint.
// On partial failures, providers should still populate Handle so the broker
// retains it for cleanup.
type DemoAllocation struct {
	Handle string
	URL    string
}

// Provider manages rented VM or hardware lifecycle operations for one vendor.
type Provider interface {
	Capabilities() Capabilities
	Create(context.Context, ProvisionRequest) (Instance, error)
	Inspect(context.Context, string) (ProviderInspection, error)
	Stop(context.Context, string) error
	Restart(context.Context, string) (Instance, error)
	Delete(context.Context, string) error
}

// WorkloadRunner is implemented by providers that can run workloads on a running resource.
type WorkloadRunner interface {
	RunWorkload(context.Context, string, WorkloadInput) (WorkloadResult, error)
}

// DemoProvider is implemented by providers that can expose and close temporary demo endpoints.
type DemoProvider interface {
	OpenDemo(context.Context, string, DemoRequest) (DemoAllocation, error)
	CloseDemo(context.Context, string, string) error
}
