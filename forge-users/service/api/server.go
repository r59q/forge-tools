// Package api exposes forge-users session resolution and user, role, session,
// invite, allowlist, and linked-identity management over gRPC and REST.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-users/library/users"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

// ErrInvalid means New was given a nil dependency or a nonpositive timeout.
var ErrInvalid = errors.New("api: invalid configuration")

// Server implements UsersService over gRPC and grpc-gateway REST.
// Every RPC requires the configured service bearer token and returns only
// safe gRPC status codes without leaking internal errors or secrets.
type Server struct {
	pb.UnimplementedUsersServiceServer
	store   *users.Store
	token   forgeauth.Credentials
	timeout time.Duration
}

// New constructs a UsersService server backed by store. Callers must present
// the bearer token from token. Each RPC is bounded by timeout.
func New(store *users.Store, token forgeauth.Credentials, timeout time.Duration) (*Server, error) {
	if store == nil || token == nil || timeout <= 0 {
		return nil, ErrInvalid
	}

	return &Server{
		store:   store,
		token:   token,
		timeout: timeout,
	}, nil
}

// REST builds the authenticated HTTP handler for /v1/... routes.
// Grpc-Metadata-* headers are ignored; responses are never cached or sniffed.
func (s *Server) REST(ctx context.Context) (http.Handler, error) {
	mux := servicekit.NewMux(true, runtime.WithUnescapingMode(runtime.UnescapingModeAllExceptReserved))
	if err := pb.RegisterUsersServiceHandlerServer(ctx, mux, s); err != nil {
		return nil, err
	}

	return servicekit.Secure(s.requireBearer(mux)), nil
}

func (s *Server) requireBearer(mux *runtime.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := r.Header.Values("Authorization")
		authCtx := metadata.NewIncomingContext(
			r.Context(),
			metadata.Pairs("authorization", r.Header.Get("Authorization")),
		)
		if len(headers) != 1 || servicekit.Authorize(authCtx, s.token) != nil {
			_, marshaler := runtime.MarshalerForRequest(mux, r)
			servicekit.RESTError(r.Context(), mux, marshaler, w, r, servicekit.Status(codes.Unauthenticated))
			return
		}

		mux.ServeHTTP(w, r)
	})
}

func callStore[T any](s *Server, ctx context.Context, fn func(context.Context, *users.Store) (*T, error)) (*T, error) {
	rpc := servicekit.RPC[*users.Store]{
		Timeout: s.timeout,
		Token:   s.token,
		Client:  func(context.Context) (*users.Store, error) { return s.store, nil },
		Code:    statusCode,
	}

	return servicekit.Call(ctx, rpc, fn)
}

func statusCode(err error) codes.Code {
	switch {
	case errors.Is(err, context.Canceled):
		return codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	case errors.Is(err, users.ErrInvalidSession), errors.Is(err, users.ErrInvalidCredentials):
		return codes.Unauthenticated
	case errors.Is(err, users.ErrInvalid), errors.Is(err, users.ErrInvalidFlow):
		return codes.InvalidArgument
	case errors.Is(err, users.ErrNotFound), errors.Is(err, users.ErrUnknownProvider):
		return codes.NotFound
	case errors.Is(err, users.ErrIdentityConflict), errors.Is(err, users.ErrConflict):
		return codes.AlreadyExists
	case errors.Is(err, users.ErrLastAdmin),
		errors.Is(err, users.ErrLastIdentity),
		errors.Is(err, users.ErrUserDisabled),
		errors.Is(err, users.ErrBootstrapClosed),
		errors.Is(err, users.ErrBootstrapRequired),
		errors.Is(err, users.ErrExpired),
		errors.Is(err, users.ErrRevoked):
		return codes.FailedPrecondition
	case errors.Is(err, users.ErrInvalidBootstrapCode),
		errors.Is(err, users.ErrInvalidInvite),
		errors.Is(err, users.ErrRegistrationClosed):
		return codes.PermissionDenied
	case errors.Is(err, users.ErrProvider):
		return codes.Unavailable
	case errors.Is(err, users.ErrStorage):
		return codes.Internal
	default:
		return codes.Internal
	}
}
