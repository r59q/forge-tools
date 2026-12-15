package environments

import (
	"context"
	"fmt"
	"log/slog"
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
// retains it for cleanup. Formatting or logging it redacts Handle and URL.
type DemoAllocation struct {
	Handle    string
	URL       string
	ExpiresAt *time.Time
	Access    DemoAccess
	Details   map[string]string
}

// String formats allocation metadata without the sensitive handle or URL.
func (a DemoAllocation) String() string {
	return fmt.Sprintf(
		"DemoAllocation{Handle:%q URL:%q Access:%q ExpiresAt:%s}",
		redactIfSet(a.Handle), redactIfSet(a.URL), a.Access, formatTimePtr(a.ExpiresAt),
	)
}

// GoString formats allocation metadata without the sensitive handle or URL.
func (a DemoAllocation) GoString() string { return a.String() }

// Format writes the redacted representation for every fmt verb.
func (a DemoAllocation) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(a.String())) }

// LogValue returns structured log attributes with Handle and URL redacted.
func (a DemoAllocation) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("handle", redactIfSet(a.Handle)),
		slog.String("url", redactIfSet(a.URL)),
	}
	if a.Access != "" {
		attrs = append(attrs, slog.String("access", string(a.Access)))
	}
	if a.ExpiresAt != nil {
		attrs = append(attrs, slog.Time("expires_at", *a.ExpiresAt))
	}

	return slog.GroupValue(attrs...)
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
