package api

import (
	"context"
	"slices"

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

		res, err := s.linkInlineWithFallback(callCtx, linkReq, targets, req.GetOptions().GetAllowOnDemandLookup())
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
		res, err := s.linkCatalogWithFallback(callCtx, linkReq, req.GetOptions().GetAllowOnDemandLookup())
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

func (s *Server) linkInlineWithFallback(
	ctx context.Context,
	linkReq linker.Request,
	targets []linker.Target,
	allowOnDemand bool,
) (linker.Result, error) {
	if !allowOnDemand || s.config.OnDemand == nil {
		return s.config.Engine.LinkInline(ctx, linkReq, targets)
	}
	probe := linkReq
	probe.WriteBack = false
	res, err := s.config.Engine.LinkInline(ctx, probe, targets)
	if err != nil {
		return linker.Result{}, err
	}
	if len(res.UnresolvedRefs) > 0 {
		resolved, _ := s.config.OnDemand.ResolveUnresolved(ctx, linkReq.Scope, res.UnresolvedRefs)
		if len(resolved) > 0 {
			combined := slices.Concat(targets, resolved)
			return s.config.Engine.LinkInline(ctx, linkReq, combined)
		}
	}
	if linkReq.WriteBack {
		return s.config.Engine.LinkInline(ctx, linkReq, targets)
	}
	return res, nil
}

func (s *Server) linkCatalogWithFallback(
	ctx context.Context,
	linkReq linker.Request,
	allowOnDemand bool,
) (linker.Result, error) {
	if !allowOnDemand || s.config.OnDemand == nil {
		return s.config.Engine.Link(ctx, linkReq)
	}
	probe := linkReq
	probe.WriteBack = false
	res, err := s.config.Engine.Link(ctx, probe)
	if err != nil {
		return linker.Result{}, err
	}
	if len(res.UnresolvedRefs) > 0 {
		resolved, _ := s.config.OnDemand.ResolveUnresolved(ctx, linkReq.Scope, res.UnresolvedRefs)
		if len(resolved) > 0 {
			if len(linkReq.Scope.Catalogs) > 0 {
				_ = s.config.Engine.UpsertTargets(ctx, linkReq.Scope.Catalogs[0], resolved)
			}
			return s.config.Engine.Link(ctx, linkReq)
		}
	}
	if linkReq.WriteBack {
		return s.config.Engine.Link(ctx, linkReq)
	}
	return res, nil
}
