// Package api exposes rented compute and native forge environments over gRPC
// and generated REST routes.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/native"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

// ErrInvalid means New was given a nil dependency or a nonpositive timeout.
var ErrInvalid = errors.New("api: invalid configuration")

// Sources returns a native environments client for the current connector
// sessions. The server calls it once per native RPC after authentication, so
// sessions may change while the service runs. Errors map to Unavailable unless
// they wrap a context error.
type Sources func(ctx context.Context) (*native.Client, error)

// Fixed returns Sources that always supply client.
func Fixed(client *native.Client) Sources {
	return func(context.Context) (*native.Client, error) { return client, nil }
}

// Server authenticates every RPC, including direct grpc-gateway dispatch.
// It never logs requests, responses, credentials or upstream errors, and
// returns only a status code to callers.
type Server struct {
	pb.UnimplementedEnvironmentsServiceServer
	broker  *environments.Broker
	sources Sources
	token   forgeauth.Credentials
	timeout time.Duration
}

// New constructs a service over broker and sources. Callers must present the
// token from token as Authorization: Bearer. Each RPC runs for at most timeout.
func New(broker *environments.Broker, sources Sources, token forgeauth.Credentials, timeout time.Duration) (*Server, error) {
	if broker == nil || sources == nil || token == nil || timeout <= 0 {
		return nil, ErrInvalid
	}

	return &Server{
		broker:  broker,
		sources: sources,
		token:   token,
		timeout: timeout,
	}, nil
}

// REST registers generated routes. Authorization is the sole forwarded header;
// Grpc-Metadata-* headers cannot inject credentials. UnescapingModeAllExceptReserved
// preserves URL-encoded path segments such as repository paths. Errors never echo
// input or upstream responses. Responses are not cached.
func (s *Server) REST(ctx context.Context) (http.Handler, error) {
	mux := servicekit.NewMux(false, runtime.WithUnescapingMode(runtime.UnescapingModeAllExceptReserved))
	if err := pb.RegisterEnvironmentsServiceHandlerServer(ctx, mux, s); err != nil {
		return nil, err
	}

	return servicekit.Secure(s.authenticated(mux, mux)), nil
}

// authenticated rejects REST requests without exactly one valid Authorization
// header before they reach next, returning the standard gateway status body.
func (s *Server) authenticated(mux *runtime.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values("Authorization")
		ctx := metadata.NewIncomingContext(r.Context(), metadata.Pairs("authorization", r.Header.Get("Authorization")))
		if len(values) != 1 || servicekit.Authorize(ctx, s.token) != nil {
			_, marshaler := runtime.MarshalerForRequest(mux, r)
			servicekit.RESTError(r.Context(), mux, marshaler, w, r, servicekit.Status(codes.Unauthenticated))

			return
		}

		next.ServeHTTP(w, r)
	})
}

// callBroker authorizes an RPC and runs fn against the broker within the timeout.
func callBroker[T any](s *Server, ctx context.Context, fn func(context.Context, *environments.Broker) (*T, error)) (*T, error) {
	rpc := servicekit.RPC[*environments.Broker]{
		Timeout: s.timeout,
		Token:   s.token,
		Client:  func(context.Context) (*environments.Broker, error) { return s.broker, nil },
		Code:    code,
	}

	return servicekit.Call(ctx, rpc, fn)
}

// callNative authorizes an RPC, resolves native sources and runs fn within the timeout.
func callNative[T any](s *Server, ctx context.Context, fn func(context.Context, *native.Client) (*T, error)) (*T, error) {
	rpc := servicekit.RPC[*native.Client]{
		Timeout: s.timeout,
		Token:   s.token,
		Client: func(ctx context.Context) (*native.Client, error) {
			client, err := s.sources(ctx)
			if err != nil {
				return nil, err
			}
			if client == nil {
				return nil, ErrInvalid
			}

			return client, nil
		},
		Code: code,
	}

	return servicekit.Call(ctx, rpc, fn)
}

// code maps context errors, then library errors, then forge errors to a safe
// gRPC status code.
func code(err error) codes.Code {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return servicekit.ForgeCode(err)
	case errors.Is(err, environments.ErrInvalid), errors.Is(err, native.ErrInvalid):
		return codes.InvalidArgument
	case errors.Is(err, environments.ErrNotFound), errors.Is(err, environments.ErrUnknownVendor),
		errors.Is(err, native.ErrNotFound), errors.Is(err, native.ErrUnknownSource):
		return codes.NotFound
	case errors.Is(err, native.ErrExists):
		return codes.AlreadyExists
	case errors.Is(err, environments.ErrInvalidTransition),
		errors.Is(err, environments.ErrExpired),
		errors.Is(err, environments.ErrInactive):
		return codes.FailedPrecondition
	case errors.Is(err, environments.ErrConflict):
		return codes.Aborted
	case errors.Is(err, environments.ErrUnsupported), errors.Is(err, native.ErrUnsupported):
		return codes.Unimplemented
	case errors.Is(err, native.ErrTooLarge):
		return codes.ResourceExhausted
	case errors.Is(err, environments.ErrProvider):
		return codes.Unavailable
	}

	return servicekit.ForgeCode(err)
}
