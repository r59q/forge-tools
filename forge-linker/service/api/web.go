package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
)

// GetForwardLinks returns outgoing forge-context links from req.Node.
func (s *Server) GetForwardLinks(ctx context.Context, req *pb.GetForwardLinksRequest) (*pb.GetForwardLinksResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetForwardLinksResponse, error) {
		links, err := s.queryLinkRecords(
			callCtx,
			req.GetNode(),
			req.GetLinkKind(),
			int(req.GetLimit()),
			int(req.GetOffset()),
			s.config.ContextStore.ForwardLinks,
		)
		if err != nil {
			return nil, err
		}
		return &pb.GetForwardLinksResponse{Links: links}, nil
	})
}

// GetBacklinks returns incoming forge-context links pointing to req.Node with mention excerpts.
func (s *Server) GetBacklinks(ctx context.Context, req *pb.GetBacklinksRequest) (*pb.GetBacklinksResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetBacklinksResponse, error) {
		links, err := s.queryLinkRecords(
			callCtx,
			req.GetNode(),
			req.GetLinkKind(),
			int(req.GetLimit()),
			int(req.GetOffset()),
			s.config.ContextStore.Backlinks,
		)
		if err != nil {
			return nil, err
		}
		return &pb.GetBacklinksResponse{Links: links}, nil
	})
}

func (s *Server) queryLinkRecords(
	ctx context.Context,
	rawNode *pb.NodeID,
	linkKind string,
	limit, offset int,
	fetch func(context.Context, contextmap.NodeID, contextstore.LinkQuery) ([]contextstore.LinkRecord, error),
) ([]*pb.LinkRecord, error) {
	nodeID, err := nodeIDFromProto(rawNode)
	if err != nil {
		return nil, err
	}
	records, err := fetch(ctx, nodeID, contextstore.LinkQuery{
		Kind:   contextmap.LinkKind(linkKind),
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*pb.LinkRecord, len(records))
	for i, rec := range records {
		out[i] = linkRecordToProto(rec)
	}
	return out, nil
}

// GetDirectView returns the focus node, immediate neighbors, and incident links.
func (s *Server) GetDirectView(ctx context.Context, req *pb.GetDirectViewRequest) (*pb.GetDirectViewResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetDirectViewResponse, error) {
		focusID, err := nodeIDFromProto(req.GetFocus())
		if err != nil {
			return nil, err
		}
		view, found, err := s.config.ContextStore.DirectView(callCtx, focusID, contextstore.ViewOptions{
			MaxNodes:  int(req.GetMaxNodes()),
			MaxLinks:  int(req.GetMaxLinks()),
			LinkKinds: linkKindsFromProto(req.GetLinkKinds()),
		})
		if err != nil {
			return nil, err
		}
		if !found {
			return &pb.GetDirectViewResponse{Found: false, Focus: nodeIDToProto(focusID)}, nil
		}
		return &pb.GetDirectViewResponse{
			Found:     true,
			Focus:     nodeIDToProto(view.Focus),
			Nodes:     nodesToProto(view.Nodes),
			Links:     linksToProto(view.Links),
			Truncated: view.Truncated,
		}, nil
	})
}

// GetExpandedView returns nodes and links reachable from focus within depth, node, and link bounds.
func (s *Server) GetExpandedView(ctx context.Context, req *pb.GetExpandedViewRequest) (*pb.GetExpandedViewResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetExpandedViewResponse, error) {
		focusID, err := nodeIDFromProto(req.GetFocus())
		if err != nil {
			return nil, err
		}
		view, found, err := s.config.ContextStore.ExpandedView(callCtx, focusID, contextstore.ViewOptions{
			MaxDepth:  int(req.GetMaxDepth()),
			MaxNodes:  int(req.GetMaxNodes()),
			MaxLinks:  int(req.GetMaxLinks()),
			LinkKinds: linkKindsFromProto(req.GetLinkKinds()),
		})
		if err != nil {
			return nil, err
		}
		if !found {
			return &pb.GetExpandedViewResponse{Found: false, Focus: nodeIDToProto(focusID)}, nil
		}
		return &pb.GetExpandedViewResponse{
			Found:     true,
			Focus:     nodeIDToProto(view.Focus),
			Nodes:     nodesToProto(view.Nodes),
			Links:     linksToProto(view.Links),
			Truncated: view.Truncated,
		}, nil
	})
}

func linkKindsFromProto(raw []string) []contextmap.LinkKind {
	if len(raw) == 0 {
		return nil
	}
	kinds := make([]contextmap.LinkKind, len(raw))
	for i, kind := range raw {
		kinds[i] = contextmap.LinkKind(kind)
	}
	return kinds
}

func nodesToProto(nodes []contextmap.Node) []*pb.Node {
	out := make([]*pb.Node, len(nodes))
	for i, node := range nodes {
		out[i] = nodeToProto(node)
	}
	return out
}

func linksToProto(links []contextmap.Link) []*pb.Link {
	out := make([]*pb.Link, len(links))
	for i, link := range links {
		out[i] = linkToProto(link)
	}
	return out
}
