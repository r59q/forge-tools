package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-environments/library/native"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
)

// CreateNativeEnvironment creates a forge-owned repository environment.
func (s *Server) CreateNativeEnvironment(
	ctx context.Context,
	r *pb.CreateNativeEnvironmentRequest,
) (*pb.CreateNativeEnvironmentResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.CreateNativeEnvironmentResponse, error) {
		env, err := c.Create(ctx, nativeRef(r.GetSource(), r.GetRepository(), r.GetName()))
		if err != nil {
			return nil, err
		}

		return &pb.CreateNativeEnvironmentResponse{Environment: protoNative(env)}, nil
	})
}

// GetNativeEnvironment looks up a forge-owned repository environment by name.
func (s *Server) GetNativeEnvironment(
	ctx context.Context,
	r *pb.GetNativeEnvironmentRequest,
) (*pb.GetNativeEnvironmentResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.GetNativeEnvironmentResponse, error) {
		env, err := c.Get(ctx, nativeRef(r.GetSource(), r.GetRepository(), r.GetName()))
		if err != nil {
			return nil, err
		}

		return &pb.GetNativeEnvironmentResponse{Environment: protoNative(env)}, nil
	})
}

// DeleteNativeEnvironment deletes a forge-owned repository environment.
func (s *Server) DeleteNativeEnvironment(
	ctx context.Context,
	r *pb.DeleteNativeEnvironmentRequest,
) (*pb.DeleteNativeEnvironmentResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.DeleteNativeEnvironmentResponse, error) {
		if err := c.Delete(ctx, nativeRef(r.GetSource(), r.GetRepository(), r.GetName())); err != nil {
			return nil, err
		}

		return &pb.DeleteNativeEnvironmentResponse{}, nil
	})
}

// StopNativeEnvironment stops a forge-owned repository environment when the
// forge supports it.
func (s *Server) StopNativeEnvironment(
	ctx context.Context,
	r *pb.StopNativeEnvironmentRequest,
) (*pb.StopNativeEnvironmentResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.StopNativeEnvironmentResponse, error) {
		env, err := c.Stop(ctx, nativeRef(r.GetSource(), r.GetRepository(), r.GetName()))
		if err != nil {
			return nil, err
		}

		return &pb.StopNativeEnvironmentResponse{Environment: protoNative(env)}, nil
	})
}

// RestartNativeEnvironment restarts a forge-owned repository environment when
// the forge supports it.
func (s *Server) RestartNativeEnvironment(
	ctx context.Context,
	r *pb.RestartNativeEnvironmentRequest,
) (*pb.RestartNativeEnvironmentResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.RestartNativeEnvironmentResponse, error) {
		env, err := c.Restart(ctx, nativeRef(r.GetSource(), r.GetRepository(), r.GetName()))
		if err != nil {
			return nil, err
		}

		return &pb.RestartNativeEnvironmentResponse{Environment: protoNative(env)}, nil
	})
}

func nativeRef(source, repository, name string) native.Ref {
	return native.Ref{
		RepositoryRef: native.RepositoryRef{
			Source:     source,
			Repository: repository,
		},
		Name: name,
	}
}

func protoNative(e native.Environment) *pb.NativeEnvironment {
	return &pb.NativeEnvironment{
		Source:     e.Source,
		Repository: e.Repository,
		Name:       e.Name,
		State:      e.State,
		Url:        e.URL,
	}
}
