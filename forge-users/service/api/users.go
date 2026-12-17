package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-users/library/users"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
)

// ResolveSession validates an opaque session token and returns the active user
// and session metadata, or UNAUTHENTICATED if invalid.
func (s *Server) ResolveSession(ctx context.Context, req *pb.ResolveSessionRequest) (*pb.ResolveSessionResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ResolveSessionResponse, error) {
		verified, err := st.VerifySession(ctx, req.GetToken())
		if err != nil {
			return nil, err
		}

		return &pb.ResolveSessionResponse{
			User:    toProtoUser(verified.User),
			Session: toProtoSession(verified.Session),
		}, nil
	})
}

// GetAuthStatus reports whether first-admin bootstrap is required and lists
// configured external login providers.
func (s *Server) GetAuthStatus(ctx context.Context, _ *pb.GetAuthStatusRequest) (*pb.GetAuthStatusResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.GetAuthStatusResponse, error) {
		required, err := st.BootstrapRequired(ctx)
		if err != nil {
			return nil, err
		}

		return &pb.GetAuthStatusResponse{
			BootstrapRequired: required,
			Providers:         toProtoProviders(st.Providers()),
		}, nil
	})
}

// ListUsers returns all user accounts ordered by creation time.
func (s *Server) ListUsers(ctx context.Context, _ *pb.ListUsersRequest) (*pb.ListUsersResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ListUsersResponse, error) {
		list, err := st.ListUsers(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]*pb.User, len(list))
		for i, u := range list {
			out[i] = toProtoUser(u)
		}

		return &pb.ListUsersResponse{Users: out}, nil
	})
}

// GetUser returns a single user account by its immutable user ID.
func (s *Server) GetUser(ctx context.Context, req *pb.GetUserRequest) (*pb.GetUserResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.GetUserResponse, error) {
		u, err := st.GetUser(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		return &pb.GetUserResponse{User: toProtoUser(u)}, nil
	})
}

// UpdateUserRole updates a user's role while protecting the last active admin.
func (s *Server) UpdateUserRole(ctx context.Context, req *pb.UpdateUserRoleRequest) (*pb.UpdateUserRoleResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.UpdateUserRoleResponse, error) {
		u, err := st.UpdateUserRole(ctx, req.GetUserId(), users.Role(req.GetRole()))
		if err != nil {
			return nil, err
		}

		return &pb.UpdateUserRoleResponse{User: toProtoUser(u)}, nil
	})
}

// DisableUser disables a user account and revokes all active sessions.
func (s *Server) DisableUser(ctx context.Context, req *pb.DisableUserRequest) (*pb.DisableUserResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.DisableUserResponse, error) {
		u, err := st.DisableUser(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		return &pb.DisableUserResponse{User: toProtoUser(u)}, nil
	})
}

// EnableUser re-enables a disabled user account.
func (s *Server) EnableUser(ctx context.Context, req *pb.EnableUserRequest) (*pb.EnableUserResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.EnableUserResponse, error) {
		u, err := st.EnableUser(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		return &pb.EnableUserResponse{User: toProtoUser(u)}, nil
	})
}
