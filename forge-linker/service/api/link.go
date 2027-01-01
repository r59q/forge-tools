package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-linker/library/linker"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
)

// LinkInline links text against caller-supplied targets without persisting them.
func (s *Server) LinkInline(ctx context.Context, req *pb.LinkInlineRequest) (*pb.LinkInlineResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.LinkInlineResponse, error) {
		linkReq, err := linkRequestFromProto(req.GetOptions())
		if err != nil {
			return nil, err
		}
		targets := make([]linker.Target, len(req.GetTargets()))
		for i, raw := range req.GetTargets() {
			target, convErr := targetFromProto(raw)
			if convErr != nil {
				return nil, convErr
			}
			targets[i] = target
		}

		res, err := s.config.Engine.LinkInline(callCtx, linkReq, targets)
		if err != nil {
			return nil, err
		}
		return &pb.LinkInlineResponse{
			Rendered:       res.Rendered,
			Annotations:    annotationsToProto(res.Annotations),
			UnresolvedRefs: unresolvedToProto(res.UnresolvedRefs),
			Truncated:      res.Truncated,
		}, nil
	})
}

// Link links text against targets stored in the named catalog(s) in options.scope.catalogs.
func (s *Server) Link(ctx context.Context, req *pb.LinkRequest) (*pb.LinkResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.LinkResponse, error) {
		linkReq, err := linkRequestFromProto(req.GetOptions())
		if err != nil {
			return nil, err
		}
		res, err := s.config.Engine.Link(callCtx, linkReq)
		if err != nil {
			return nil, err
		}
		return &pb.LinkResponse{
			Rendered:       res.Rendered,
			Annotations:    annotationsToProto(res.Annotations),
			UnresolvedRefs: unresolvedToProto(res.UnresolvedRefs),
			Truncated:      res.Truncated,
		}, nil
	})
}
