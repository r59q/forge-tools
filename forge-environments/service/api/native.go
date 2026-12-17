package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-environments/library/native"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
)

// ListNativeSources lists configured connector sources and their native
// environment capabilities.
func (s *Server) ListNativeSources(
	ctx context.Context,
	_ *pb.ListNativeSourcesRequest,
) (*pb.ListNativeSourcesResponse, error) {
	return callNative(s, ctx, func(_ context.Context, c *native.Client) (*pb.ListNativeSourcesResponse, error) {
		infos := c.Sources()
		out := make([]*pb.NativeSource, 0, len(infos))
		for _, info := range infos {
			out = append(out, &pb.NativeSource{
				Id:   info.ID,
				Kind: string(info.Kind),
				Capabilities: &pb.NativeCapabilities{
					List:    info.Capabilities.List,
					Get:     info.Capabilities.Get,
					Create:  info.Capabilities.Create,
					Delete:  info.Capabilities.Delete,
					Stop:    info.Capabilities.Stop,
					Restart: info.Capabilities.Restart,
				},
			})
		}

		return &pb.ListNativeSourcesResponse{Sources: out}, nil
	})
}

// ListNativeEnvironments discovers forge-owned deployment environments on a
// repository.
func (s *Server) ListNativeEnvironments(
	ctx context.Context,
	r *pb.ListNativeEnvironmentsRequest,
) (*pb.ListNativeEnvironmentsResponse, error) {
	return callNative(s, ctx, func(ctx context.Context, c *native.Client) (*pb.ListNativeEnvironmentsResponse, error) {
		list, err := c.List(ctx, native.RepositoryRef{
			Source:     r.GetSource(),
			Repository: r.GetRepository(),
		})
		if err != nil {
			return nil, err
		}

		out := make([]*pb.NativeEnvironment, 0, len(list))
		for _, env := range list {
			out = append(out, protoNative(env))
		}

		return &pb.ListNativeEnvironmentsResponse{Environments: out}, nil
	})
}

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
		Id:         e.ID,
		CreatedAt:  timestampPtr(e.CreatedAt),
		UpdatedAt:  timestampPtr(e.UpdatedAt),
	}
}
