package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
)

func projectSignInProgress(p credential.Progress) (*pb.SignInProgress, error) {
	out := &pb.SignInProgress{Phase: string(p.Phase)}
	switch p.Phase {
	case credential.Pending:
		if p.Instruction != "" {
			out.Instruction = &p.Instruction
		}
		out.AcceptsInput = p.AcceptsInput
	case credential.Completed, credential.Cancelled, credential.Expired, credential.Denied:
	default:
		return nil, credential.ErrUnavailable
	}
	return out, nil
}

func (s *Server) signIn(ctx context.Context, client string, action credential.Action) (*pb.SignInProgress, error) {
	return setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.SignInProgress, error) {
		p, err := r.SignIn(ctx, client, action)
		if err != nil {
			return nil, err
		}
		return projectSignInProgress(p)
	})
}

// StartSignIn starts native sign-in for the verified subscriber.
func (s *Server) StartSignIn(ctx context.Context, req *pb.StartSignInRequest) (*pb.StartSignInResponse, error) {
	p, err := s.signIn(ctx, req.GetClient(), credential.Start)
	if err != nil {
		return nil, err
	}
	return &pb.StartSignInResponse{Progress: p}, nil
}

// CompleteSignIn delivers a user-pasted code or callback URL to a pending native sign-in.
func (s *Server) CompleteSignIn(ctx context.Context, req *pb.CompleteSignInRequest) (*pb.CompleteSignInResponse, error) {
	p, err := setup(ctx, s, func(ctx context.Context, r *credential.Runtime) (*pb.SignInProgress, error) {
		p, err := r.CompleteSignIn(ctx, req.GetClient(), req.GetInput())
		if err != nil {
			return nil, err
		}
		return projectSignInProgress(p)
	})
	if err != nil {
		return nil, err
	}
	return &pb.CompleteSignInResponse{Progress: p}, nil
}

// GetSignIn polls native sign-in for the verified subscriber.
func (s *Server) GetSignIn(ctx context.Context, req *pb.GetSignInRequest) (*pb.GetSignInResponse, error) {
	p, err := s.signIn(ctx, req.GetClient(), credential.Poll)
	if err != nil {
		return nil, err
	}
	return &pb.GetSignInResponse{Progress: p}, nil
}

// CancelSignIn cancels native sign-in for the verified subscriber.
func (s *Server) CancelSignIn(ctx context.Context, req *pb.CancelSignInRequest) (*pb.CancelSignInResponse, error) {
	p, err := s.signIn(ctx, req.GetClient(), credential.Cancel)
	if err != nil {
		return nil, err
	}
	return &pb.CancelSignInResponse{Progress: p}, nil
}

// SignOut ends the native login for the verified subscriber.
func (s *Server) SignOut(ctx context.Context, req *pb.SignOutRequest) (*pb.SignOutResponse, error) {
	p, err := s.signIn(ctx, req.GetClient(), credential.SignOut)
	if err != nil {
		return nil, err
	}
	return &pb.SignOutResponse{Progress: p}, nil
}
