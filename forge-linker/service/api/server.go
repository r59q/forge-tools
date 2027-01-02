// Package api exposes forge-linker and forge-context's link web over gRPC and
// generated REST routes with servicekit token authentication and request bounds.
package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/tap"
	"google.golang.org/protobuf/proto"
)

// Default service bounds.
const (
	// SmallRequestBytes caps control-plane and query payloads (catalog CRUD, sync, web queries).
	SmallRequestBytes = 64 << 10
	// DefaultMaxMessageBytes caps gRPC payloads for link and target-upsert RPCs.
	DefaultMaxMessageBytes = 4 << 20
	// DefaultMaxBodyBytes caps REST JSON payloads for link and target-upsert routes.
	DefaultMaxBodyBytes = 6 << 20
	// DefaultMaxCatalogs bounds total catalogs created through the API.
	DefaultMaxCatalogs = 64
	// DefaultSyncTimeout bounds TriggerSync RPC execution.
	DefaultSyncTimeout = 5 * time.Minute
)

// Service configuration and validation errors.
var (
	// ErrInvalidConfig reports missing or invalid Server configuration.
	ErrInvalidConfig   = errors.New("api: invalid server configuration")
	errBadRequest      = errors.New("api: invalid request")
	errTooManyCatalogs = errors.New("api: catalog limit reached")
)

// OnDemandResolver resolves explicit references absent from the catalog on
// demand within bounded concurrency, timeout, and cache policies.
type OnDemandResolver interface {
	ResolveUnresolved(
		ctx context.Context,
		scope linker.Scope,
		unresolved []linker.UnresolvedRef,
	) ([]linker.Target, error)
}

// Config holds dependencies and limits for Server.
type Config struct {
	// Engine executes inline and catalog linking plus catalog mutations. Required.
	Engine *linker.Engine
	// Store provides direct catalog target listing. Required.
	Store linker.CatalogStore
	// ContextStore serves forward-link, backlink, and neighborhood view queries. Required.
	ContextStore contextstore.Store
	// Coordinator runs manual and periodic source syncs. Optional; defaults to a standalone coordinator.
	Coordinator *syncer.Coordinator
	// OnDemand resolves unresolved explicit refs when allow_on_demand_lookup is set. Optional.
	OnDemand OnDemandResolver
	// Token authenticates every gRPC and REST request. Required.
	Token forgeauth.Credentials
	// Timeout bounds unary RPCs other than TriggerSync. Required.
	Timeout time.Duration
	// SyncTimeout bounds TriggerSync. Zero uses DefaultSyncTimeout.
	SyncTimeout time.Duration
	// MaxCatalogs bounds total catalogs. Zero uses DefaultMaxCatalogs.
	MaxCatalogs int
	// MaxMessageBytes caps gRPC payload receive size. Zero uses DefaultMaxMessageBytes.
	MaxMessageBytes int
	// MaxBodyBytes caps REST payload size for link and target batch routes. Zero uses DefaultMaxBodyBytes.
	MaxBodyBytes int64
}

// Server implements linkerpb.LinkerServiceServer over both gRPC and grpc-gateway REST.
type Server struct {
	pb.UnimplementedLinkerServiceServer
	config    Config
	coord     *syncer.Coordinator
	catalogMu sync.Mutex
}

// New validates cfg and constructs a Server.
func New(cfg Config) (*Server, error) {
	invalid := cfg.Engine == nil || cfg.Store == nil || cfg.ContextStore == nil ||
		cfg.Token == nil || cfg.Timeout <= 0 || cfg.SyncTimeout < 0 ||
		cfg.MaxCatalogs < 0 || cfg.MaxMessageBytes < 0 || cfg.MaxBodyBytes < 0
	if invalid {
		return nil, ErrInvalidConfig
	}
	if cfg.SyncTimeout == 0 {
		cfg.SyncTimeout = DefaultSyncTimeout
	}
	if cfg.MaxCatalogs == 0 {
		cfg.MaxCatalogs = DefaultMaxCatalogs
	}
	if cfg.MaxMessageBytes == 0 {
		cfg.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}

	coord := cfg.Coordinator
	if coord == nil {
		var err error
		coord, err = syncer.New(syncer.Config{Engine: cfg.Engine, SyncTimeout: cfg.SyncTimeout})
		if err != nil {
			return nil, ErrInvalidConfig
		}
	}
	return &Server{config: cfg, coord: coord}, nil
}

// GRPCOptions returns server options enforcing bearer auth before message decode
// and per-method size caps.
func (s *Server) GRPCOptions() []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.MaxRecvMsgSize(s.config.MaxMessageBytes),
		grpc.ChainUnaryInterceptor(s.enforceGRPCSize),
		grpc.InTapHandle(func(ctx context.Context, info *tap.Info) (context.Context, error) {
			return ctx, s.authorize(ctx, info.Header)
		}),
	}
}

// REST returns the HTTP handler for LinkerService with bearer authentication,
// no-store headers, and route-aware request body limits.
func (s *Server) REST(ctx context.Context) (http.Handler, error) {
	mux := servicekit.NewMux(true)
	if err := pb.RegisterLinkerServiceHandlerServer(ctx, mux, s); err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if err := s.authorize(r.Context(), metadata.MD{"authorization": r.Header.Values("Authorization")}); err != nil {
			writeRESTError(mux, w, r, err)
			return
		}
		if err := s.enforceBodyCap(w, r); err != nil {
			writeRESTError(mux, w, r, err)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func writeRESTError(mux *runtime.ServeMux, w http.ResponseWriter, r *http.Request, err error) {
	_, marshaler := runtime.MarshalerForRequest(mux, r)
	runtime.HTTPError(r.Context(), mux, marshaler, w, r, err)
}

func (s *Server) authorize(ctx context.Context, md metadata.MD) error {
	return servicekit.Authorize(metadata.NewIncomingContext(ctx, md), s.config.Token)
}

func (s *Server) enforceGRPCSize(
	ctx context.Context,
	req any,
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	switch info.FullMethod {
	case pb.LinkerService_LinkInline_FullMethodName,
		pb.LinkerService_Link_FullMethodName,
		pb.LinkerService_UpsertTargets_FullMethodName,
		pb.LinkerService_DeleteTargets_FullMethodName:
	default:
		if msg, ok := req.(proto.Message); ok && proto.Size(msg) > SmallRequestBytes {
			return nil, servicekit.Status(codes.ResourceExhausted)
		}
	}
	return handler(ctx, req)
}

func (s *Server) enforceBodyCap(w http.ResponseWriter, r *http.Request) error {
	limit := s.routeBodyLimit(r)
	if r.ContentLength > limit {
		return servicekit.Status(codes.ResourceExhausted)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.ContentLength >= 0 {
		return nil
	}
	payload, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return servicekit.Status(codes.ResourceExhausted)
	}
	if err != nil {
		return servicekit.Status(codes.InvalidArgument)
	}
	r.Body = io.NopCloser(bytes.NewReader(payload))
	return nil
}

func (s *Server) routeBodyLimit(r *http.Request) int64 {
	if r.Method != http.MethodPost {
		return SmallRequestBytes
	}
	p := r.URL.Path
	isBulkRoute := p == "/v1/link:inline" || p == "/v1/link" ||
		strings.HasSuffix(p, "/targets:upsert") || strings.HasSuffix(p, "/targets:delete")
	if isBulkRoute {
		return s.config.MaxBodyBytes
	}
	return SmallRequestBytes
}

func runRPC[T any](
	s *Server,
	ctx context.Context,
	timeout time.Duration,
	fn func(context.Context) (*T, error),
) (*T, error) {
	return servicekit.Call(ctx, servicekit.RPC[*Server]{
		Timeout: timeout,
		Token:   s.config.Token,
		Client:  func(context.Context) (*Server, error) { return s, nil },
		Code:    mapErrorCode,
	}, func(callCtx context.Context, _ *Server) (*T, error) {
		return fn(callCtx)
	})
}

func mapErrorCode(err error) codes.Code {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return servicekit.ForgeCode(err)
	case errors.Is(err, errBadRequest),
		errors.Is(err, linker.ErrInvalid),
		errors.Is(err, contextstore.ErrInvalid),
		errors.Is(err, syncer.ErrInvalid),
		errors.Is(err, syncer.ErrUnknownSource):
		return codes.InvalidArgument
	case errors.Is(err, linker.ErrNotFound):
		return codes.NotFound
	case errors.Is(err, linker.ErrExists):
		return codes.AlreadyExists
	case errors.Is(err, syncer.ErrBusy):
		return codes.Aborted
	case errors.Is(err, linker.ErrTooLarge),
		errors.Is(err, linker.ErrCatalogFull),
		errors.Is(err, errTooManyCatalogs):
		return codes.ResourceExhausted
	case errors.Is(err, linker.ErrStorage),
		errors.Is(err, contextstore.ErrStorage):
		return codes.Unavailable
	default:
		return codes.Internal
	}
}
