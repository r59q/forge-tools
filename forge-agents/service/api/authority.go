package api

import (
	"context"
	"net/http"
	"regexp"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

const (
	operatorHeader   = "x-forge-operator"
	subscriberHeader = "x-forge-subscriber"
)

var subscriberID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type authenticatedKey struct{}

func requestMetadata(h http.Header) metadata.MD {
	return metadata.MD{
		"authorization":  h.Values("Authorization"),
		operatorHeader:   h.Values(operatorHeader),
		subscriberHeader: h.Values(subscriberHeader),
	}
}

// authenticate consumes only the transport's original authority headers.
// The ordinary bearer always gets shared access, including during token rotation.
func (s *Server) authenticate(ctx context.Context, md metadata.MD) (context.Context, error) {
	auth := metadata.NewIncomingContext(ctx, md)
	var caller credential.Caller
	if err := servicekit.Authorize(auth, s.config.Token); err != nil {
		if s.config.Delegation == nil || servicekit.Authorize(auth, s.config.Delegation) != nil {
			return ctx, err
		}
		caller, err = delegatedCaller(md)
		if err != nil {
			return ctx, err
		}
	}
	ctx = context.WithValue(ctx, authenticatedKey{}, s)
	return credential.WithCaller(ctx, caller), nil
}

func delegatedCaller(md metadata.MD) (credential.Caller, error) {
	var caller credential.Caller
	if op := md.Get(operatorHeader); len(op) > 0 {
		if len(op) != 1 || op[0] != "true" {
			return caller, servicekit.Status(codes.PermissionDenied)
		}
		caller.Operator = true
	}
	if sub := md.Get(subscriberHeader); len(sub) > 0 {
		if len(sub) != 1 || !subscriberID.MatchString(sub[0]) {
			return caller, servicekit.Status(codes.PermissionDenied)
		}
		caller.Subscriber = sub[0]
	}
	return caller, nil
}

func (s *Server) authorized(ctx context.Context) (context.Context, error) {
	if ctx.Value(authenticatedKey{}) == s {
		return ctx, nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	return s.authenticate(ctx, md)
}
