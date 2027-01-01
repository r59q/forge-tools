package api

import (
	"fmt"
	"maps"
	"slices"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func nodeIDFromProto(raw *pb.NodeID) (contextmap.NodeID, error) {
	if raw == nil {
		return contextmap.NodeID{}, fmt.Errorf("missing node ID: %w", errBadRequest)
	}
	if raw.GetUri() != "" {
		parsed, err := contextmap.ParseURI(raw.GetUri())
		if err != nil {
			return contextmap.NodeID{}, fmt.Errorf("parse node URI: %w: %w", err, errBadRequest)
		}
		if hasStructuredNodeID(raw) {
			structured := structuredNodeID(raw)
			if structured != parsed {
				return contextmap.NodeID{}, fmt.Errorf("node URI conflicts with structured fields: %w", errBadRequest)
			}
		}
		return parsed, nil
	}
	id := structuredNodeID(raw)
	if err := id.Validate(); err != nil {
		return contextmap.NodeID{}, fmt.Errorf("invalid node ID: %w: %w", err, errBadRequest)
	}
	return id, nil
}

func hasStructuredNodeID(raw *pb.NodeID) bool {
	return raw.GetKind() != "" || raw.GetRepository() != "" || raw.GetPath() != "" ||
		raw.GetLines() != nil || raw.GetConcept() != "" || raw.GetRef() != ""
}

func structuredNodeID(raw *pb.NodeID) contextmap.NodeID {
	var lines contextmap.LineRange
	if lr := raw.GetLines(); lr != nil {
		lines = contextmap.LineRange{Start: int(lr.GetStart()), End: int(lr.GetEnd())}
	}
	return contextmap.NodeID{
		Kind:       contextmap.NodeKind(raw.GetKind()),
		Repository: raw.GetRepository(),
		Path:       raw.GetPath(),
		Lines:      lines,
		Concept:    raw.GetConcept(),
		Ref:        raw.GetRef(),
	}
}

func nodeIDToProto(id contextmap.NodeID) *pb.NodeID {
	uri, _ := id.URI()
	out := &pb.NodeID{
		Kind:       string(id.Kind),
		Repository: id.Repository,
		Path:       id.Path,
		Concept:    id.Concept,
		Ref:        id.Ref,
		Uri:        uri,
	}
	if id.Lines != (contextmap.LineRange{}) {
		out.Lines = &pb.LineRange{
			Start: int32(id.Lines.Start), //nolint:gosec // line numbers fit int32
			End:   int32(id.Lines.End),   //nolint:gosec // line numbers fit int32
		}
	}
	return out
}

func nodeFromProto(raw *pb.Node) (contextmap.Node, error) {
	if raw == nil {
		return contextmap.Node{}, fmt.Errorf("missing node: %w", errBadRequest)
	}
	id, err := nodeIDFromProto(raw.GetId())
	if err != nil {
		return contextmap.Node{}, err
	}
	return contextmap.Node{ID: id, Label: raw.GetLabel()}, nil
}

func nodeToProto(node contextmap.Node) *pb.Node {
	return &pb.Node{Id: nodeIDToProto(node.ID), Label: node.Label}
}

func targetFromProto(raw *pb.Target) (linker.Target, error) {
	if raw == nil {
		return linker.Target{}, fmt.Errorf("missing target: %w", errBadRequest)
	}
	id, err := nodeIDFromProto(raw.GetId())
	if err != nil {
		return linker.Target{}, err
	}
	target := linker.Target{
		ID:         id,
		Title:      raw.GetTitle(),
		Aliases:    slices.Clone(raw.GetAliases()),
		WebURL:     raw.GetWebUrl(),
		Connection: raw.GetConnection(),
		Forge:      raw.GetForge(),
		Repository: raw.GetRepository(),
		Checkout:   raw.GetCheckout(),
		Source:     raw.GetSource(),
		Metadata:   maps.Clone(raw.GetMetadata()),
	}
	if ts := raw.GetUpdatedAt(); ts != nil {
		target.UpdatedAt = ts.AsTime()
	}
	return target, nil
}

func targetToProto(target linker.Target) *pb.Target {
	out := &pb.Target{
		Id:         nodeIDToProto(target.ID),
		Title:      target.Title,
		Aliases:    slices.Clone(target.Aliases),
		WebUrl:     target.WebURL,
		Connection: target.Connection,
		Forge:      target.Forge,
		Repository: target.Repository,
		Checkout:   target.Checkout,
		Source:     target.Source,
		Metadata:   maps.Clone(target.Metadata),
	}
	if !target.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(target.UpdatedAt)
	}
	return out
}

func linkRequestFromProto(opts *pb.LinkOptions) (linker.Request, error) {
	if opts == nil {
		return linker.Request{}, fmt.Errorf("missing link options: %w", errBadRequest)
	}
	req := linker.Request{
		Text:             opts.GetText(),
		InputMode:        linker.InputMode(opts.GetInputMode()),
		OccurrencePolicy: linker.OccurrencePolicy(opts.GetOccurrencePolicy()),
		OutputFormat:     linker.OutputFormat(opts.GetOutputFormat()),
		DestinationMode:  linker.DestinationMode(opts.GetDestinationMode()),
		LinkTemplate:     opts.GetLinkTemplate(),
		WriteBack:        opts.GetWriteBack(),
	}
	if opts.WrapInlineCode != nil {
		req.WrapInlineCode = linker.BoolPtr(opts.GetWrapInlineCode())
	}
	if sc := opts.GetScope(); sc != nil {
		req.Scope = scopeFromProto(sc)
	}
	if len(opts.GetUrlTemplates()) > 0 {
		req.URLTemplates = make(map[contextmap.NodeKind]string, len(opts.GetUrlTemplates()))
		for k, v := range opts.GetUrlTemplates() {
			req.URLTemplates[contextmap.NodeKind(k)] = v
		}
	}
	if opts.GetSource() != nil {
		src, err := nodeFromProto(opts.GetSource())
		if err != nil {
			return linker.Request{}, err
		}
		req.Source = &src
	}
	if lim := opts.GetLimits(); lim != nil {
		req.Limits = linker.Limits{
			MaxInputBytes:              int(lim.GetMaxInputBytes()),
			MaxInlineTargets:           int(lim.GetMaxInlineTargets()),
			MaxEmittedLinks:            int(lim.GetMaxEmittedLinks()),
			MaxExcerptBytes:            int(lim.GetMaxExcerptBytes()),
			MaxCandidatesPerAnnotation: int(lim.GetMaxCandidatesPerAnnotation()),
		}
	}
	return req, nil
}

func scopeFromProto(sc *pb.Scope) linker.Scope {
	kinds := make([]contextmap.NodeKind, len(sc.GetKinds()))
	for i, kind := range sc.GetKinds() {
		kinds[i] = contextmap.NodeKind(kind)
	}
	return linker.Scope{
		Catalogs:          slices.Clone(sc.GetCatalogs()),
		Connections:       slices.Clone(sc.GetConnections()),
		Repositories:      slices.Clone(sc.GetRepositories()),
		Kinds:             kinds,
		PrimaryRepository: sc.GetPrimaryRepository(),
		PrimaryCheckout:   sc.GetPrimaryCheckout(),
	}
}

func spanToProto(sp linker.Span) *pb.Span {
	return &pb.Span{
		ByteStart:   int32(sp.ByteStart),   //nolint:gosec // bounded by MaxInputBytes
		ByteEnd:     int32(sp.ByteEnd),     //nolint:gosec // bounded by MaxInputBytes
		StartLine:   int32(sp.StartLine),   //nolint:gosec // bounded by MaxInputBytes
		StartColumn: int32(sp.StartColumn), //nolint:gosec // bounded by MaxInputBytes
		EndLine:     int32(sp.EndLine),     //nolint:gosec // bounded by MaxInputBytes
		EndColumn:   int32(sp.EndColumn),   //nolint:gosec // bounded by MaxInputBytes
	}
}

func resolvedTargetToProto(target linker.ResolvedTarget) *pb.ResolvedTarget {
	return &pb.ResolvedTarget{
		Id:          nodeIDToProto(target.ID),
		Uri:         target.URI,
		Destination: target.Destination,
		Title:       target.Title,
		WebUrl:      target.WebURL,
		Connection:  target.Connection,
		Forge:       target.Forge,
		Repository:  target.Repository,
		Checkout:    target.Checkout,
		Metadata:    maps.Clone(target.Metadata),
	}
}

func annotationsToProto(annotations []linker.Annotation) []*pb.Annotation {
	out := make([]*pb.Annotation, len(annotations))
	for i, ann := range annotations {
		item := &pb.Annotation{
			Span:        spanToProto(ann.Span),
			MatchedText: ann.MatchedText,
			DisplayText: ann.DisplayText,
			Status:      string(ann.Status),
			Explicit:    ann.Explicit,
			InlineCode:  ann.InlineCode,
			RefKind:     ann.RefKind,
			Excerpt:     ann.Excerpt,
		}
		if ann.Target != nil {
			item.Target = resolvedTargetToProto(*ann.Target)
		}
		if len(ann.Candidates) > 0 {
			item.Candidates = make([]*pb.ResolvedTarget, len(ann.Candidates))
			for j, cand := range ann.Candidates {
				item.Candidates[j] = resolvedTargetToProto(cand)
			}
		}
		out[i] = item
	}
	return out
}

func unresolvedToProto(refs []linker.UnresolvedRef) []*pb.UnresolvedRef {
	out := make([]*pb.UnresolvedRef, len(refs))
	for i, ref := range refs {
		out[i] = &pb.UnresolvedRef{
			Span:        spanToProto(ref.Span),
			MatchedText: ref.MatchedText,
			RefKind:     ref.RefKind,
			RawRef:      ref.RawRef,
		}
	}
	return out
}

func catalogInfoToProto(info linker.CatalogInfo) *pb.CatalogInfo {
	out := &pb.CatalogInfo{
		Name:    info.Name,
		Targets: int32(info.Targets), //nolint:gosec // bounded by MaxCatalogTargets
		Marker:  info.Marker,
	}
	if !info.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(info.UpdatedAt)
	}
	return out
}

func syncStatusToProto(st syncer.CatalogStatus) *pb.SyncStatus {
	out := &pb.SyncStatus{
		Catalog:   st.Catalog,
		State:     st.State,
		LastError: st.LastError,
		Sources:   make([]*pb.SourceSyncStatus, len(st.Sources)),
	}
	if !st.StartedAt.IsZero() {
		out.StartedAt = timestamppb.New(st.StartedAt)
	}
	if !st.CompletedAt.IsZero() {
		out.CompletedAt = timestamppb.New(st.CompletedAt)
	}
	for i, src := range st.Sources {
		item := &pb.SourceSyncStatus{
			Source:    src.Source,
			State:     src.State,
			Targets:   int32(src.Targets), //nolint:gosec // bounded by MaxCatalogTargets
			Cursor:    src.Cursor,
			LastError: src.LastError,
		}
		if !src.LastSyncedAt.IsZero() {
			item.LastSyncedAt = timestamppb.New(src.LastSyncedAt)
		}
		out.Sources[i] = item
	}
	return out
}

func linkToProto(link contextmap.Link) *pb.Link {
	out := &pb.Link{
		Kind: string(link.Kind),
		From: nodeIDToProto(link.From),
		To:   nodeIDToProto(link.To),
	}
	if !link.Occurrence.IsZero() {
		occ := link.Occurrence
		out.Occurrence = &pb.Occurrence{
			ByteStart:   int32(occ.ByteStart),   //nolint:gosec // bounded by MaxInputBytes
			ByteEnd:     int32(occ.ByteEnd),     //nolint:gosec // bounded by MaxInputBytes
			StartLine:   int32(occ.StartLine),   //nolint:gosec // bounded by MaxInputBytes
			StartColumn: int32(occ.StartColumn), //nolint:gosec // bounded by MaxInputBytes
			EndLine:     int32(occ.EndLine),     //nolint:gosec // bounded by MaxInputBytes
			EndColumn:   int32(occ.EndColumn),   //nolint:gosec // bounded by MaxInputBytes
			Excerpt:     occ.Excerpt,
		}
	}
	return out
}

func linkRecordToProto(rec contextstore.LinkRecord) *pb.LinkRecord {
	return &pb.LinkRecord{
		Link: linkToProto(rec.Link),
		From: nodeToProto(rec.From),
		To:   nodeToProto(rec.To),
	}
}
