package api

import (
	"context"
	"net/http"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

const (
	userIDHeader   = "x-forge-user-id"
	userRoleHeader = "x-forge-user-role"
	maxUserIDLen   = 64
)

type authenticatedKey struct{}

// requestMetadata extracts only the transport's Authorization and verified
// gateway identity headers, ignoring any Grpc-Metadata-* headers.
func requestMetadata(h http.Header) metadata.MD {
	return metadata.MD{
		"authorization": h.Values("Authorization"),
		userIDHeader:    h.Values("X-Forge-User-Id"),
		userRoleHeader:  h.Values("X-Forge-User-Role"),
	}
}

// authenticate validates either the operator bearer (ignoring identity
// headers) or the configured gateway bearer with verified user identity
// headers.
func (s *Server) authenticate(ctx context.Context, md metadata.MD) (context.Context, error) {
	authCtx := metadata.NewIncomingContext(ctx, md)
	err := servicekit.Authorize(authCtx, s.token)
	if err == nil {
		return context.WithValue(ctx, authenticatedKey{}, s), nil
	}

	if s.gateway == nil || servicekit.Authorize(authCtx, s.gateway) != nil {
		return ctx, err
	}

	if err := authorizeGatewayIdentity(md); err != nil {
		return ctx, err
	}

	return context.WithValue(ctx, authenticatedKey{}, s), nil
}

// authorized verifies that ctx was authenticated either at the HTTP boundary
// or via incoming gRPC metadata.
func (s *Server) authorized(ctx context.Context) error {
	if ctx.Value(authenticatedKey{}) == s {
		return nil
	}

	md, _ := metadata.FromIncomingContext(ctx)
	_, err := s.authenticate(ctx, md)

	return err
}

// authorizeGatewayIdentity validates X-Forge-User-Id and X-Forge-User-Role for
// a request already authenticated with the dedicated gateway bearer.
func authorizeGatewayIdentity(md metadata.MD) error {
	ids := md.Get(userIDHeader)
	if len(ids) != 1 || !validUserID(ids[0]) {
		return servicekit.Status(codes.Unauthenticated)
	}

	roles := md.Get(userRoleHeader)
	if len(roles) != 1 {
		return servicekit.Status(codes.Unauthenticated)
	}

	switch roles[0] {
	case "admin":
		return nil
	case "member":
		return servicekit.Status(codes.PermissionDenied)
	default:
		return servicekit.Status(codes.Unauthenticated)
	}
}

// validUserID reports whether id matches [A-Za-z0-9_-]{1,64}.
func validUserID(id string) bool {
	if id == "" || len(id) > maxUserIDLen {
		return false
	}

	for i := range len(id) {
		c := id[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}

	return true
}
