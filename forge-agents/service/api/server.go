// Package api exposes the forge-agents manager over gRPC, generated REST
// routes and an NDJSON event stream, and creates checkout workspaces with
// forge-checkouts.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/climanager"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
	pb "github.com/r59q/forge-tools/forge-agents/service/agentspb"
	"github.com/r59q/forge-tools/forge-agents/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/tap"
)

// RequestBytes is the largest request, gRPC or REST. Requests hold IDs,
// settings and message text.
const RequestBytes = 1 << 20

// PageBytes bounds a ListEvents page. A page holds at least one event,
// which the manager bounds to well below this.
const PageBytes = 4 << 20

// ErrInvalid means New was given an incomplete configuration.
var ErrInvalid = errors.New("api: invalid configuration")

// errBadRequest is a request the server rejects before the manager sees it.
var errBadRequest = errors.New("api: invalid request")

// Config holds what a Server needs.
type Config struct {
	// Manager runs the agents.
	Manager *agent.Manager

	// CLI inspects and updates configured agent CLIs when present.
	CLI *climanager.Manager

	// Token is the service token callers must present.
	Token forgeauth.Credentials

	// Delegation authenticates the gateway's operator and subscriber assertions.
	Delegation forgeauth.Credentials

	// Timeout bounds each unary RPC. Turns run on after the RPC that
	// started them returns.
	Timeout time.Duration

	// StreamTimeout bounds each event stream; callers resume after it.
	StreamTimeout time.Duration
}

// Server authenticates every RPC, including direct grpc-gateway dispatch.
// It never logs requests or responses and returns only a status code on
// failure.
type Server struct {
	pb.UnimplementedAgentsServiceServer
	config Config
}

// New returns a server for config.
func New(config Config) (*Server, error) {
	if config.Manager == nil || config.Token == nil || config.Timeout <= 0 || config.StreamTimeout <= 0 {
		return nil, ErrInvalid
	}
	return &Server{config: config}, nil
}

// GRPCOptions returns the options a gRPC server for s needs: a receive
// limit of RequestBytes, and a token check that rejects callers before
// their request is read.
func (s *Server) GRPCOptions() []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.MaxRecvMsgSize(RequestBytes),
		grpc.InTapHandle(func(ctx context.Context, info *tap.Info) (context.Context, error) {
			return s.authenticate(ctx, info.Header)
		}),
	}
}

// REST returns the generated routes and GET /v1/agents/{id}/stream. Errors
// carry only a status code. The server disables caching, verifies authority
// before reading the body and caps bodies at RequestBytes.
func (s *Server) REST(ctx context.Context) (http.Handler, error) {
	mux := servicekit.NewMux(true)
	if err := pb.RegisterAgentsServiceHandlerServer(ctx, mux, s); err != nil {
		return nil, err
	}
	fail := func(w http.ResponseWriter, r *http.Request, err error) {
		_, marshaler := runtime.MarshalerForRequest(mux, r)
		runtime.HTTPError(r.Context(), mux, marshaler, w, r, err)
	}
	routes := http.NewServeMux()
	routes.Handle("/", mux)
	routes.HandleFunc("GET /v1/agents/{id}/stream", func(w http.ResponseWriter, r *http.Request) { s.stream(w, r, fail) })

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		ctx, err := s.authenticate(r.Context(), requestMetadata(r.Header))
		if err != nil {
			fail(w, r, err)
			return
		}
		if r.ContentLength > RequestBytes {
			fail(w, r, servicekit.Status(codes.ResourceExhausted))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, RequestBytes)
		routes.ServeHTTP(w, r.WithContext(ctx))
	}), nil
}

// call authorizes and runs fn within the timeout.
func call[T any](ctx context.Context, s *Server, fn func(context.Context, *agent.Manager) (*T, error)) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, s.config.Timeout)
	defer cancel()
	ctx, err := s.authorized(ctx)
	if err != nil {
		return nil, err
	}
	out, err := fn(ctx, s.config.Manager)
	if err != nil {
		return nil, servicekit.Status(code(err))
	}
	return out, nil
}

// code maps context, library and request errors to a status code.
func code(err error) codes.Code {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return servicekit.ForgeCode(err)
	case errors.Is(err, credential.ErrDenied):
		return codes.PermissionDenied
	case errors.Is(err, credential.ErrUnsupported), errors.Is(err, climanager.ErrUnsupported):
		return codes.Unimplemented
	case errors.Is(err, credential.ErrMissingKey), errors.Is(err, errBadRequest), errors.Is(err, agent.ErrInvalid),
		errors.Is(err, workspace.ErrInvalid), errors.Is(err, adapter.ErrInvalid):
		return codes.InvalidArgument
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, ErrCheckoutNotFound), errors.Is(err, climanager.ErrUnknownClient):
		return codes.NotFound
	case errors.Is(err, credential.ErrUnavailable), errors.Is(err, agent.ErrState),
		errors.Is(err, workspace.ErrUnavailable), errors.Is(err, ErrCheckoutConflict), errors.Is(err, climanager.ErrBusy):
		return codes.FailedPrecondition
	case errors.Is(err, agent.ErrLimit), errors.Is(err, agent.ErrTranscriptFull), errors.Is(err, ErrCheckoutTooLarge):
		return codes.ResourceExhausted
	case errors.Is(err, credential.ErrStorage), errors.Is(err, ErrCheckoutsUnavailable), errors.Is(err, store.ErrStorage):
		return codes.Unavailable
	}
	return codes.Internal
}
