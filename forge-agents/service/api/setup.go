package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
)

// setup runs an authenticated call against the same runtime as the manager.
func setup[T any](ctx context.Context, s *Server, fn func(context.Context, *credential.Runtime) (*T, error)) (*T, error) {
	return call(ctx, s, func(ctx context.Context, m *agent.Manager) (*T, error) {
		if m.Credentials() == nil {
			return nil, credential.ErrUnsupported
		}
		return fn(ctx, m.Credentials())
	})
}

// ListClients returns public readiness and supported setup methods.
func (s *Server) ListClients(ctx context.Context, req *pb.ListClientsRequest) (*pb.ListClientsResponse, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.ListClientsResponse, error) {
		statuses, err := r.ListScope(ctx, credential.Source(req.GetSource()))
		if err != nil {
			return nil, err
		}
		list := &pb.ListClientsResponse{}
		for _, c := range statuses {
			status := &pb.ClientStatus{
				Client: c.Client, Source: string(c.Source), State: string(c.State),
				DeploymentKey: c.DeploymentKey, CanSaveKey: c.CanSaveKey, CanSignIn: c.CanSignIn,
			}
			for _, m := range c.Models {
				status.Models = append(status.Models, &pb.ClientModelInfo{
					Id:            m.ID,
					DisplayName:   m.DisplayName,
					Description:   m.Description,
					Efforts:       m.Efforts,
					DefaultEffort: m.DefaultEffort,
				})
			}
			list.Clients = append(list.Clients, status)
		}
		return list, ctx.Err()
	})
}

// VerifyKey checks a candidate without retaining it.
func (s *Server) VerifyKey(ctx context.Context, req *pb.VerifyKeyRequest) (*pb.VerifyKeyResponse, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.VerifyKeyResponse, error) {
		return &pb.VerifyKeyResponse{}, r.VerifyKey(ctx, req.GetClient(), req.GetKey())
	})
}

// SaveKey verifies and atomically replaces the shared key.
func (s *Server) SaveKey(ctx context.Context, req *pb.SaveKeyRequest) (*pb.SaveKeyResponse, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.SaveKeyResponse, error) {
		return &pb.SaveKeyResponse{}, r.SaveKey(ctx, req.GetClient(), req.GetKey())
	})
}

// RemoveKey removes the saved key for a client.
func (s *Server) RemoveKey(ctx context.Context, req *pb.RemoveKeyRequest) (*pb.RemoveKeyResponse, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.RemoveKeyResponse, error) {
		return &pb.RemoveKeyResponse{}, r.RemoveKey(ctx, req.GetClient())
	})
}

// SelectKeySource changes the default key source for future agents.
func (s *Server) SelectKeySource(ctx context.Context, req *pb.SelectKeySourceRequest) (*pb.SelectKeySourceResponse, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.SelectKeySourceResponse, error) {
		return &pb.SelectKeySourceResponse{}, r.SelectKeySource(ctx, req.GetClient(), credential.Source(req.GetSource()))
	})
}
