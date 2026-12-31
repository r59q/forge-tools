package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/climanager"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
)

func cliCall[T any](ctx context.Context, s *Server, fn func(context.Context, *climanager.Manager) (*T, error)) (*T, error) {
	return call(ctx, s, func(ctx context.Context, _ *agent.Manager) (*T, error) {
		if !credential.IsOperator(ctx) {
			return nil, credential.ErrDenied
		}
		if s.config.CLI == nil {
			return nil, climanager.ErrUnsupported
		}
		return fn(ctx, s.config.CLI)
	})
}

func cliProto(item climanager.ClientCLI) *pb.ClientCLI {
	return &pb.ClientCLI{
		Client:         item.Client,
		Version:        item.Version,
		BundledVersion: item.BundledVersion,
		Managed:        item.Managed,
		Updating:       item.Updating,
		CanUpdate:      item.CanUpdate,
		Error:          item.Error,
	}
}

// ListClientCLIs reports installed versions and runtime update status for configured CLIs.
func (s *Server) ListClientCLIs(ctx context.Context, _ *pb.ListClientCLIsRequest) (*pb.ListClientCLIsResponse, error) {
	return cliCall(ctx, s, func(ctx context.Context, m *climanager.Manager) (*pb.ListClientCLIsResponse, error) {
		items := m.List(ctx)
		resp := &pb.ListClientCLIsResponse{Clients: make([]*pb.ClientCLI, 0, len(items))}
		for _, item := range items {
			resp.Clients = append(resp.Clients, cliProto(item))
		}
		return resp, ctx.Err()
	})
}

// UpdateClientCLI starts an asynchronous update for the named agent CLI.
func (s *Server) UpdateClientCLI(ctx context.Context, req *pb.UpdateClientCLIRequest) (*pb.UpdateClientCLIResponse, error) {
	return cliCall(ctx, s, func(ctx context.Context, m *climanager.Manager) (*pb.UpdateClientCLIResponse, error) {
		item, err := m.StartUpdate(ctx, req.GetClient())
		if err != nil {
			return nil, err
		}
		return &pb.UpdateClientCLIResponse{Cli: cliProto(item)}, nil
	})
}

// ResetClientCLI reverts the named agent CLI back to its image-bundled binary.
func (s *Server) ResetClientCLI(ctx context.Context, req *pb.ResetClientCLIRequest) (*pb.ResetClientCLIResponse, error) {
	return cliCall(ctx, s, func(ctx context.Context, m *climanager.Manager) (*pb.ResetClientCLIResponse, error) {
		item, err := m.Reset(ctx, req.GetClient())
		if err != nil {
			return nil, err
		}
		return &pb.ResetClientCLIResponse{Cli: cliProto(item)}, nil
	})
}
