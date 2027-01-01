package api

import (
	"context"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
)

// CreateCatalog creates a new empty named catalog within MaxCatalogs.
func (s *Server) CreateCatalog(ctx context.Context, req *pb.CreateCatalogRequest) (*pb.CreateCatalogResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.CreateCatalogResponse, error) {
		s.catalogMu.Lock()
		defer s.catalogMu.Unlock()

		existing, err := s.config.Engine.ListCatalogs(callCtx)
		if err != nil {
			return nil, err
		}
		if len(existing) >= s.config.MaxCatalogs {
			return nil, errTooManyCatalogs
		}
		if err := s.config.Engine.CreateCatalog(callCtx, req.GetName()); err != nil {
			return nil, err
		}
		info, err := s.config.Engine.GetCatalog(callCtx, req.GetName())
		if err != nil {
			return nil, err
		}
		return &pb.CreateCatalogResponse{Catalog: catalogInfoToProto(info)}, nil
	})
}

// ListCatalogs returns metadata for every catalog ordered by name.
func (s *Server) ListCatalogs(ctx context.Context, _ *pb.ListCatalogsRequest) (*pb.ListCatalogsResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.ListCatalogsResponse, error) {
		infos, err := s.config.Engine.ListCatalogs(callCtx)
		if err != nil {
			return nil, err
		}
		out := make([]*pb.CatalogInfo, len(infos))
		for i, info := range infos {
			out[i] = catalogInfoToProto(info)
		}
		return &pb.ListCatalogsResponse{Catalogs: out}, nil
	})
}

// GetCatalog returns metadata for a single catalog.
func (s *Server) GetCatalog(ctx context.Context, req *pb.GetCatalogRequest) (*pb.GetCatalogResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetCatalogResponse, error) {
		info, err := s.config.Engine.GetCatalog(callCtx, req.GetName())
		if err != nil {
			return nil, err
		}
		return &pb.GetCatalogResponse{Catalog: catalogInfoToProto(info)}, nil
	})
}

// DeleteCatalog deletes a catalog, its targets, and any cached sync status.
func (s *Server) DeleteCatalog(ctx context.Context, req *pb.DeleteCatalogRequest) (*pb.DeleteCatalogResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.DeleteCatalogResponse, error) {
		s.catalogMu.Lock()
		defer s.catalogMu.Unlock()

		if err := s.config.Engine.DeleteCatalog(callCtx, req.GetName()); err != nil {
			return nil, err
		}
		s.coord.DeleteCatalogState(req.GetName())
		return &pb.DeleteCatalogResponse{}, nil
	})
}

// UpsertTargets inserts or replaces manual targets in an existing catalog.
func (s *Server) UpsertTargets(ctx context.Context, req *pb.UpsertTargetsRequest) (*pb.UpsertTargetsResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.UpsertTargetsResponse, error) {
		info, err := s.mutateCatalog(callCtx, req.GetCatalog(), func() error {
			targets, err := targetsFromProto(req.GetTargets())
			if err != nil {
				return err
			}
			return s.config.Engine.UpsertTargets(callCtx, req.GetCatalog(), targets)
		})
		if err != nil {
			return nil, err
		}
		return &pb.UpsertTargetsResponse{Catalog: info}, nil
	})
}

// DeleteTargets removes targets from an existing catalog by NodeID or canonical URI.
func (s *Server) DeleteTargets(ctx context.Context, req *pb.DeleteTargetsRequest) (*pb.DeleteTargetsResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.DeleteTargetsResponse, error) {
		info, err := s.mutateCatalog(callCtx, req.GetCatalog(), func() error {
			ids, err := nodeIDsFromProto(req.GetIds())
			if err != nil {
				return err
			}
			return s.config.Engine.DeleteTargets(callCtx, req.GetCatalog(), ids)
		})
		if err != nil {
			return nil, err
		}
		return &pb.DeleteTargetsResponse{Catalog: info}, nil
	})
}

func (s *Server) mutateCatalog(ctx context.Context, catalog string, mutate func() error) (*pb.CatalogInfo, error) {
	if err := mutate(); err != nil {
		return nil, err
	}
	info, err := s.config.Engine.GetCatalog(ctx, catalog)
	if err != nil {
		return nil, err
	}
	return catalogInfoToProto(info), nil
}

func targetsFromProto(raw []*pb.Target) ([]linker.Target, error) {
	targets := make([]linker.Target, len(raw))
	for i, item := range raw {
		target, err := targetFromProto(item)
		if err != nil {
			return nil, err
		}
		targets[i] = target
	}
	return targets, nil
}

func nodeIDsFromProto(raw []*pb.NodeID) ([]contextmap.NodeID, error) {
	ids := make([]contextmap.NodeID, len(raw))
	for i, item := range raw {
		id, err := nodeIDFromProto(item)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	return ids, nil
}

// ListTargets returns targets stored in one catalog with optional scope filters.
func (s *Server) ListTargets(ctx context.Context, req *pb.ListTargetsRequest) (*pb.ListTargetsResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.ListTargetsResponse, error) {
		if _, err := s.config.Engine.GetCatalog(callCtx, req.GetCatalog()); err != nil {
			return nil, err
		}
		filter := linker.TargetFilter{Source: req.GetSource()}
		if req.GetKind() != "" {
			filter.Kinds = []contextmap.NodeKind{contextmap.NodeKind(req.GetKind())}
		}
		if req.GetConnection() != "" {
			filter.Connections = []string{req.GetConnection()}
		}
		if req.GetRepository() != "" {
			filter.Repositories = []string{req.GetRepository()}
		}
		targets, err := s.config.Store.ListTargets(callCtx, []string{req.GetCatalog()}, filter)
		if err != nil {
			return nil, err
		}
		out := make([]*pb.Target, len(targets))
		for i, target := range targets {
			out[i] = targetToProto(target)
		}
		return &pb.ListTargetsResponse{Targets: out}, nil
	})
}

// TriggerSync runs configured source adapters for a catalog and returns the updated status.
func (s *Server) TriggerSync(ctx context.Context, req *pb.TriggerSyncRequest) (*pb.TriggerSyncResponse, error) {
	return runRPC(s, ctx, s.config.SyncTimeout, func(callCtx context.Context) (*pb.TriggerSyncResponse, error) {
		status, err := s.coord.SyncCatalog(callCtx, req.GetCatalog(), req.GetSources())
		if err != nil {
			return nil, err
		}
		return &pb.TriggerSyncResponse{Status: syncStatusToProto(status)}, nil
	})
}

// GetSyncStatus returns the latest sync status for one catalog.
func (s *Server) GetSyncStatus(ctx context.Context, req *pb.GetSyncStatusRequest) (*pb.GetSyncStatusResponse, error) {
	return runRPC(s, ctx, s.config.Timeout, func(callCtx context.Context) (*pb.GetSyncStatusResponse, error) {
		status, err := s.coord.Status(callCtx, req.GetCatalog())
		if err != nil {
			return nil, err
		}
		return &pb.GetSyncStatusResponse{Status: syncStatusToProto(status)}, nil
	})
}
