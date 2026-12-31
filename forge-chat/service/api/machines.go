package api

import (
	"context"
	"errors"
	"sync"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/internal/gatewayauth"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
)

// Machines serves operator management and worker exchange over REST and gRPC.
type Machines struct {
	pb.UnimplementedMachineServiceServer
	registry                *machines.Registry
	chat, operator, gateway forgeauth.Credentials
	machineSpecs            func(context.Context, string) *pb.MachineSpecs
	timeout                 time.Duration
}

// NewMachines binds the machine registry to the deployment's operator authority.
func NewMachines(
	registry *machines.Registry, chat, operator forgeauth.Credentials, timeout time.Duration, opts ...Option,
) *Machines {
	cfg := applyOptions(opts)
	return &Machines{
		registry: registry, chat: chat, operator: operator, gateway: cfg.gateway,
		machineSpecs: cfg.machineSpecs, timeout: timeout,
	}
}

func (s *Machines) authorizeOperator(ctx context.Context) error {
	md := incomingMetadata(ctx)
	// Match the setup boundary even when the chat and operator tokens coincide.
	if gatewayauth.AuthorizeBearer(ctx, md, s.chat) {
		return servicekit.Status(codes.Unauthenticated)
	}
	if gatewayauth.AuthorizeBearer(ctx, md, s.operator) {
		return nil
	}
	if id, ok := gatewayauth.Authenticate(ctx, md, s.gateway); ok {
		if id.Role != gatewayauth.RoleAdmin {
			return servicekit.Status(codes.PermissionDenied)
		}
		return nil
	}
	return servicekit.Status(codes.Unauthenticated)
}

func (s *Machines) authorizeDirectory(ctx context.Context) error {
	md := incomingMetadata(ctx)
	if gatewayauth.AuthorizeBearer(ctx, md, s.chat) || gatewayauth.AuthorizeBearer(ctx, md, s.operator) {
		return nil
	}
	if _, ok := gatewayauth.Authenticate(ctx, md, s.gateway); ok {
		return nil
	}
	return servicekit.Status(codes.Unauthenticated)
}

func operatorCall[T any](ctx context.Context, s *Machines, fn func(context.Context, *machines.Registry) (*T, error)) (*T, error) {
	return callWithTimeout(ctx, s.timeout, s.authorizeOperator, machineCode, func(ctx context.Context) (*T, error) {
		return fn(ctx, s.registry)
	})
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
		if err == nil {
			s.attachSpecs(ctx, items)
		}
		return &pb.ListMachinesResponse{Machines: items}, err
	})
}

// EnableDefaultMachine registers the deployment's built-in server as an active machine.
func (s *Machines) EnableDefaultMachine(
	ctx context.Context, req *pb.EnableDefaultMachineRequest,
) (*pb.EnableDefaultMachineResponse, error) {
	return operatorCall(ctx, s, func(ctx context.Context, r *machines.Registry) (*pb.EnableDefaultMachineResponse, error) {
		machine, err := r.EnableDefault(ctx, req.GetName())
		return &pb.EnableDefaultMachineResponse{Machine: machine}, err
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
	return callWithTimeout(ctx, s.timeout, s.authorizeDirectory, machineCode, func(ctx context.Context) (*pb.ListChatMachinesResponse, error) {
		items, err := s.registry.List(ctx)
		if err != nil {
			return nil, err
		}
		var targets []*pb.Machine
		for _, item := range items {
			if item.State == "configured" || item.State == "connected" || item.State == "offline" {
				targets = append(targets, item)
			}
		}
		s.attachSpecs(ctx, targets)
		return &pb.ListChatMachinesResponse{Machines: targets}, nil
	})
}

func (s *Machines) attachSpecs(ctx context.Context, items []*pb.Machine) {
	if s.machineSpecs == nil || len(items) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, item := range items {
		if item.State != "configured" && item.State != "connected" {
			continue
		}
		wg.Go(func() {
			item.Specs = s.machineSpecs(ctx, item.MachineId)
		})
	}
	wg.Wait()
}
