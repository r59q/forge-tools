package api

import (
	"bytes"
	"context"
	"maps"
	"math"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// maxWorkloadOutput caps each workload output stream returned in a response.
	maxWorkloadOutput = 1 << 20
	maxTCPPort        = 65535
)

// ListResources lists all tracked rented resources in creation order.
func (s *Server) ListResources(ctx context.Context, _ *pb.ListResourcesRequest) (*pb.ListResourcesResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.ListResourcesResponse, error) {
		list, err := b.List(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]*pb.Resource, 0, len(list))
		for _, res := range list {
			out = append(out, protoResource(res))
		}

		return &pb.ListResourcesResponse{Resources: out}, nil
	})
}

// CreateResource provisions a new stable or on-demand rented resource.
func (s *Server) CreateResource(ctx context.Context, r *pb.CreateResourceRequest) (*pb.CreateResourceResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.CreateResourceResponse, error) {
		segment, err := parseSegment(r.GetSegment())
		if err != nil {
			return nil, err
		}

		expiresAt, err := parseOptionalTime(r.GetExpiresAt())
		if err != nil {
			return nil, err
		}

		res, err := b.Create(ctx, environments.CreateInput{
			Vendor:    r.GetVendor(),
			Segment:   segment,
			Spec:      parseSpec(r.GetSpec()),
			ExpiresAt: expiresAt,
		})
		if err != nil {
			return nil, err
		}

		return &pb.CreateResourceResponse{Resource: protoResource(res)}, nil
	})
}

// GetResource inspects a rented resource and returns broker metadata with live
// vendor observations and active demos.
func (s *Server) GetResource(ctx context.Context, r *pb.GetResourceRequest) (*pb.GetResourceResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.GetResourceResponse, error) {
		insp, err := b.Inspect(ctx, r.GetId())
		if err != nil {
			return nil, err
		}

		return &pb.GetResourceResponse{
			Resource:      protoResource(insp.Resource),
			ProviderState: string(insp.ProviderState),
			Address:       insp.Address,
			ObservedAt:    timestampPtr(insp.ObservedAt),
			Details:       maps.Clone(insp.Details),
			Expired:       insp.Expired,
			Demos:         protoDemos(insp.Demos),
		}, nil
	})
}

// StopResource stops a running rented resource and closes its tracked demos.
func (s *Server) StopResource(ctx context.Context, r *pb.StopResourceRequest) (*pb.StopResourceResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.StopResourceResponse, error) {
		res, err := b.Stop(ctx, r.GetId())
		if err != nil {
			return nil, err
		}

		return &pb.StopResourceResponse{Resource: protoResource(res)}, nil
	})
}

// RestartResource restarts a running or stopped unexpired rented resource.
func (s *Server) RestartResource(ctx context.Context, r *pb.RestartResourceRequest) (*pb.RestartResourceResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.RestartResourceResponse, error) {
		res, err := b.Restart(ctx, r.GetId())
		if err != nil {
			return nil, err
		}

		return &pb.RestartResourceResponse{Resource: protoResource(res)}, nil
	})
}

// DeleteResource deletes a rented resource and any tracked demos.
func (s *Server) DeleteResource(ctx context.Context, r *pb.DeleteResourceRequest) (*pb.DeleteResourceResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.DeleteResourceResponse, error) {
		if err := b.Delete(ctx, r.GetId()); err != nil {
			return nil, err
		}

		return &pb.DeleteResourceResponse{}, nil
	})
}

// RunWorkload runs a command on an active, unexpired rented resource.
func (s *Server) RunWorkload(ctx context.Context, r *pb.RunWorkloadRequest) (*pb.RunWorkloadResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.RunWorkloadResponse, error) {
		timeout, err := parseDuration(r.GetTimeout())
		if err != nil {
			return nil, err
		}

		res, err := b.RunWorkload(ctx, r.GetId(), environments.WorkloadInput{
			Command:    r.GetCommand(),
			WorkDir:    r.GetWorkDir(),
			Env:        maps.Clone(r.GetEnv()),
			Stdin:      r.GetStdin(),
			Files:      cloneFiles(r.GetFiles()),
			Timeout:    timeout,
			Background: r.GetBackground(),
		})
		if err != nil {
			return nil, err
		}

		stdout, stdoutTrunc := boundOutput(res.Stdout)
		stderr, stderrTrunc := boundOutput(res.Stderr)

		return &pb.RunWorkloadResponse{
			ExitCode:        clampInt32(res.ExitCode),
			Stdout:          stdout,
			Stderr:          stderr,
			StdoutTruncated: res.StdoutTruncated || stdoutTrunc,
			StderrTruncated: res.StderrTruncated || stderrTrunc,
			Background:      res.Background,
			ProcessId:       res.ProcessID,
			StartedAt:       timestampPtr(res.StartedAt),
			FinishedAt:      timestampPtr(res.FinishedAt),
		}, nil
	})
}

// CreateDemo opens a temporary demo endpoint on an active, unexpired resource.
func (s *Server) CreateDemo(ctx context.Context, r *pb.CreateDemoRequest) (*pb.CreateDemoResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.CreateDemoResponse, error) {
		port := r.GetPort()
		if port == 0 || port > maxTCPPort {
			return nil, environments.ErrInvalid
		}

		expiresAt, err := parseOptionalTime(r.GetExpiresAt())
		if err != nil {
			return nil, err
		}

		demo, err := b.RequestDemo(ctx, r.GetId(), environments.DemoInput{
			Port:      int(port),
			Protocol:  r.GetProtocol(),
			Name:      r.GetName(),
			ExpiresAt: expiresAt,
		})
		if err != nil {
			return nil, err
		}

		return &pb.CreateDemoResponse{Demo: protoDemo(demo)}, nil
	})
}

// DeleteDemo closes a temporary demo endpoint on a rented resource.
func (s *Server) DeleteDemo(ctx context.Context, r *pb.DeleteDemoRequest) (*pb.DeleteDemoResponse, error) {
	return callBroker(s, ctx, func(ctx context.Context, b *environments.Broker) (*pb.DeleteDemoResponse, error) {
		if err := b.CloseDemo(ctx, r.GetId(), r.GetDemoId()); err != nil {
			return nil, err
		}

		return &pb.DeleteDemoResponse{}, nil
	})
}

func parseSegment(s pb.Segment) (environments.Segment, error) {
	switch s {
	case pb.Segment_SEGMENT_STABLE:
		return environments.SegmentStable, nil
	case pb.Segment_SEGMENT_ON_DEMAND:
		return environments.SegmentOnDemand, nil
	default:
		return "", environments.ErrInvalid
	}
}

func protoSegment(s environments.Segment) pb.Segment {
	switch s {
	case environments.SegmentStable:
		return pb.Segment_SEGMENT_STABLE
	case environments.SegmentOnDemand:
		return pb.Segment_SEGMENT_ON_DEMAND
	default:
		return pb.Segment_SEGMENT_UNSPECIFIED
	}
}

func parseSpec(s *pb.ResourceSpec) environments.Spec {
	if s == nil {
		return environments.Spec{}
	}

	return environments.Spec{
		Name:    s.GetName(),
		Image:   s.GetImage(),
		Profile: s.GetProfile(),
		Region:  s.GetRegion(),
		Labels:  maps.Clone(s.GetLabels()),
	}
}

func protoSpec(s environments.Spec) *pb.ResourceSpec {
	if s.Name == "" && s.Image == "" && s.Profile == "" && s.Region == "" && len(s.Labels) == 0 {
		return nil
	}

	return &pb.ResourceSpec{
		Name:    s.Name,
		Image:   s.Image,
		Profile: s.Profile,
		Region:  s.Region,
		Labels:  maps.Clone(s.Labels),
	}
}

func protoResource(r environments.Resource) *pb.Resource {
	return &pb.Resource{
		Id:        r.ID,
		Vendor:    r.Vendor,
		Segment:   protoSegment(r.Segment),
		Spec:      protoSpec(r.Spec),
		State:     string(r.State),
		Address:   r.Address,
		CreatedAt: timestampPtr(r.CreatedAt),
		UpdatedAt: timestampPtr(r.UpdatedAt),
		ExpiresAt: optionalTimestamp(r.ExpiresAt),
	}
}

func protoDemo(d environments.DemoEndpoint) *pb.Demo {
	return &pb.Demo{
		Id:         d.ID,
		ResourceId: d.ResourceID,
		Url:        d.URL,
		Port:       safeUint32(d.Port),
		Protocol:   d.Protocol,
		Name:       d.Name,
		Access:     string(d.Access),
		Details:    maps.Clone(d.Details),
		CreatedAt:  timestampPtr(d.CreatedAt),
		ExpiresAt:  optionalTimestamp(d.ExpiresAt),
	}
}

func cloneFiles(in map[string][]byte) map[string][]byte {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string][]byte, len(in))
	for name, content := range in {
		out[name] = bytes.Clone(content)
	}

	return out
}

func protoDemos(demos []environments.DemoEndpoint) []*pb.Demo {
	if len(demos) == 0 {
		return nil
	}

	out := make([]*pb.Demo, 0, len(demos))
	for _, d := range demos {
		out = append(out, protoDemo(d))
	}

	return out
}

func parseOptionalTime(ts *timestamppb.Timestamp) (*time.Time, error) {
	if ts == nil {
		return nil, nil
	}
	if err := ts.CheckValid(); err != nil {
		return nil, environments.ErrInvalid
	}

	t := ts.AsTime().UTC()

	return &t, nil
}

func parseDuration(d *durationpb.Duration) (time.Duration, error) {
	if d == nil {
		return 0, nil
	}
	if err := d.CheckValid(); err != nil {
		return 0, environments.ErrInvalid
	}

	v := d.AsDuration()
	if v < 0 {
		return 0, environments.ErrInvalid
	}

	return v, nil
}

func boundOutput(b []byte) ([]byte, bool) {
	if len(b) <= maxWorkloadOutput {
		return b, false
	}

	return b[:maxWorkloadOutput], true
}

func timestampPtr(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}

	return timestamppb.New(t)
}

func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}

	return timestampPtr(*t)
}

func clampInt32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < math.MinInt32 {
		return math.MinInt32
	}

	return int32(n)
}

func safeUint32(n int) uint32 {
	if n <= 0 {
		return 0
	}
	if n > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(n)
}
