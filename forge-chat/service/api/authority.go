package api

import (
	"context"
	"net/http"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/internal/gatewayauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

type config struct {
	gateway      forgeauth.Credentials
	machineSpecs func(context.Context, string) *pb.MachineSpecs
}

// Option configures optional Metadata and Machines API behavior.
type Option func(*config)

// WithGatewayToken configures the dedicated bearer credential that unlocks
// verified gateway user identity headers on REST and gRPC requests.
func WithGatewayToken(token forgeauth.Credentials) Option {
	return func(c *config) {
		c.gateway = token
	}
}

// WithMachineSpecs attaches a live hardware spec probe used to enrich online
// machines returned by ListMachines and ListChatMachines.
func WithMachineSpecs(fn func(context.Context, string) *pb.MachineSpecs) Option {
	return func(c *config) {
		c.machineSpecs = fn
	}
}

func applyOptions(opts []Option) config {
	var c config
	for _, opt := range opts {
		if opt != nil {
			opt(&c)
		}
	}
	return c
}

type httpMetadataKey struct{}

func withHTTPMetadata(ctx context.Context, h http.Header) context.Context {
	return context.WithValue(ctx, httpMetadataKey{}, gatewayauth.RequestMetadata(h))
}

func incomingMetadata(ctx context.Context) metadata.MD {
	if md, ok := ctx.Value(httpMetadataKey{}).(metadata.MD); ok {
		return md
	}
	md, _ := metadata.FromIncomingContext(ctx)
	return md
}

func callWithTimeout[T any](
	ctx context.Context,
	timeout time.Duration,
	authorize func(context.Context) error,
	code func(error) codes.Code,
	fn func(context.Context) (*T, error),
) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := authorize(ctx); err != nil {
		return nil, err
	}
	result, err := fn(ctx)
	if err != nil {
		return nil, servicekit.Status(code(err))
	}
	return result, nil
}
