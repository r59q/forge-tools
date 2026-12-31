package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/hostspecs"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
)

// GetHostInfo reports hardware resources available to agents on this host.
func (s *Server) GetHostInfo(ctx context.Context, _ *pb.GetHostInfoRequest) (*pb.GetHostInfoResponse, error) {
	return call(ctx, s, func(context.Context, *agent.Manager) (*pb.GetHostInfoResponse, error) {
		specs := hostspecs.Probe()
		return &pb.GetHostInfoResponse{
			Specs: &pb.HostSpecs{
				CpuCores:          specs.CPUCores,
				RamBytes:          specs.RAMBytes,
				RamAvailableBytes: specs.RAMAvailableBytes,
				GpuAvailable:      specs.GPUAvailable,
				GpuName:           specs.GPUName,
			},
		}, nil
	})
}
