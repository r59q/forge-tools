package api

import (
	"context"
	"errors"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
)

// Machines serves operator management and worker exchange over REST and gRPC.
type Machines struct {
	pb.UnimplementedMachineServiceServer
	registry       *machines.Registry
	chat, operator forgeauth.Credentials
	timeout        time.Duration
}

// NewMachines binds the machine registry to the deployment's operator authority.
func NewMachines(registry *machines.Registry, chat, operator forgeauth.Credentials, timeout time.Duration) *Machines {
	return &Machines{registry: registry, chat: chat, operator: operator, timeout: timeout}
}

func operatorCall[T any](ctx context.Context, s *Machines, fn func(context.Context, *machines.Registry) (*T, error)) (*T, error) {
	// Match the setup boundary even when the chat and operator tokens coincide.
	if s.operator == nil || servicekit.Authorize(ctx, s.chat) == nil {
		return nil, servicekit.Status(codes.Unauthenticated)
	}
	return servicekit.Call(ctx, servicekit.RPC[*machines.Registry]{
		Token:   s.operator,
		Timeout: s.timeout,
		Client:  func(context.Context) (*machines.Registry, error) { return s.registry, nil },
		Code:    machineCode,
	}, fn)
}

func machineCode(err error) codes.Code {
	switch {
	case errors.Is(err, machines.ErrName), errors.Is(err, machines.ErrScope):
		return codes.InvalidArgument
	case errors.Is(err, machines.ErrCheckout):
		return codes.Unavailable
	case errors.Is(err, machines.ErrUnavailable):
		return codes.FailedPrecondition
	case errors.Is(err, machines.ErrCredential):
		return codes.Unauthenticated
	default:
		return servicekit.ForgeCode(err)
	}
}

// CreateMachine names a machine and returns its initial enrollment.
func (s *Machines) CreateMachine(ctx context.Context, req *pb.CreateMachineRequest) (*pb.CreateMachineResponse, error) {
	return operatorCall(ctx, s, func(ctx context.Context, r *machines.Registry) (*pb.CreateMachineResponse, error) {
		e, err := r.Create(ctx, req.GetName(), req.GetConnectionIds()...)
		return &pb.CreateMachineResponse{Enrollment: e}, err
	})
}

// ListMachines returns machine identities and their observed states.
func (s *Machines) ListMachines(ctx context.Context, _ *pb.ListMachinesRequest) (*pb.ListMachinesResponse, error) {
	return operatorCall(ctx, s, func(ctx context.Context, r *machines.Registry) (*pb.ListMachinesResponse, error) {
		items, err := r.List(ctx)
		return &pb.ListMachinesResponse{Machines: items}, err
	})
}

// RetryMachineEnrollment issues a fresh code for an eligible machine.
func (s *Machines) RetryMachineEnrollment(
	ctx context.Context, req *pb.RetryMachineEnrollmentRequest,
) (*pb.RetryMachineEnrollmentResponse, error) {
	return operatorCall(ctx, s, func(ctx context.Context, r *machines.Registry) (*pb.RetryMachineEnrollmentResponse, error) {
		e, err := r.Retry(ctx, req.GetMachineId())
		return &pb.RetryMachineEnrollmentResponse{Enrollment: e}, err
	})
}

// RevokeMachine permanently retires the machine identity.
func (s *Machines) RevokeMachine(ctx context.Context, req *pb.RevokeMachineRequest) (*pb.RevokeMachineResponse, error) {
	return operatorCall(ctx, s, func(ctx context.Context, r *machines.Registry) (*pb.RevokeMachineResponse, error) {
		return &pb.RevokeMachineResponse{}, r.Revoke(ctx, req.GetMachineId())
	})
}

// ExchangeMachineEnrollment accepts the one-time code as the worker's only proof.
func (s *Machines) ExchangeMachineEnrollment(
	ctx context.Context, req *pb.ExchangeMachineEnrollmentRequest,
) (*pb.ExchangeMachineEnrollmentResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	identity, err := s.registry.ExchangeFor(ctx, req.GetEnrollmentCode(), req.GetMachineId())
	if err != nil {
		return nil, servicekit.Status(machineCode(err))
	}
	return identity, nil
}

// ListChatMachines returns chat destinations without exposing enrollment authority.
func (s *Machines) ListChatMachines(ctx context.Context, _ *pb.ListChatMachinesRequest) (*pb.ListChatMachinesResponse, error) {
	if servicekit.Authorize(ctx, s.chat) != nil && (s.operator == nil || servicekit.Authorize(ctx, s.operator) != nil) {
		return nil, servicekit.Status(codes.Unauthenticated)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	items, err := s.registry.List(ctx)
	if err != nil {
		return nil, servicekit.Status(machineCode(err))
	}
	targets := []*pb.Machine{{MachineId: machines.DefaultID, Name: "Configured Agents", State: "configured"}}
	for _, item := range items {
		if item.State == "connected" || item.State == "offline" {
			targets = append(targets, item)
		}
	}
	return &pb.ListChatMachinesResponse{Machines: targets}, nil
}
