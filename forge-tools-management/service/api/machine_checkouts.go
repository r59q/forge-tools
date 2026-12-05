package api

import (
	"context"

	pb "github.com/r59q/forge-tools/forge-tools-management/service/managementpb"
)

// ProvisionMachineCheckout returns a fresh proxy token for this machine.
func (s *Server) ProvisionMachineCheckout(
	ctx context.Context,
	r *pb.ProvisionMachineCheckoutRequest,
) (*pb.ProvisionMachineCheckoutResponse, error) {
	return call(s, ctx, func(ctx context.Context) (*pb.ProvisionMachineCheckoutResponse, error) {
		access, err := s.client.ProvisionMachineCheckout(ctx, r.GetMachineId(), r.GetConnectionIds())
		return &pb.ProvisionMachineCheckoutResponse{ProxyUrl: access.ProxyURL, Token: string(access.Token)}, err
	})
}

// WithdrawMachineCheckout revokes the named machine's proxy token.
func (s *Server) WithdrawMachineCheckout(
	ctx context.Context,
	r *pb.WithdrawMachineCheckoutRequest,
) (*pb.WithdrawMachineCheckoutResponse, error) {
	return call(s, ctx, func(ctx context.Context) (*pb.WithdrawMachineCheckoutResponse, error) {
		return &pb.WithdrawMachineCheckoutResponse{}, s.client.WithdrawMachineCheckout(ctx, r.GetMachineId())
	})
}
