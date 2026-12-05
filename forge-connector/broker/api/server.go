// Package api exposes the broker Manager over gRPC and generated REST routes.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	pb "github.com/r59q/forge-tools/forge-connector/library/brokerpb"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Server authenticates every RPC, including direct grpc-gateway dispatch.
// It never logs requests, responses, credentials or upstream errors.
type Server struct {
	pb.UnimplementedBrokerServiceServer
	manager *broker.Manager
	admin   forgeauth.Credentials
	timeout time.Duration
}

// New constructs a service with a required admin source and request deadline.
// Runtime configuration should use forgeauth.FileToken or forgeauth.EnvToken.
func New(manager *broker.Manager, admin forgeauth.Credentials, timeout time.Duration) (*Server, error) {
	if manager == nil || admin == nil || timeout <= 0 {
		return nil, broker.ErrInvalid
	}

	return &Server{manager: manager, admin: admin, timeout: timeout}, nil
}

// REST registers generated routes. Authorization is the sole forwarded header;
// Grpc-Metadata-* headers cannot inject credentials. Errors never echo input.
// Responses disable caching, including the two explicit token-returning RPCs.
func (s *Server) REST(ctx context.Context) (http.Handler, error) {
	mux := servicekit.NewMux(false)
	if err := pb.RegisterBrokerServiceHandlerServer(ctx, mux, s); err != nil {
		return nil, err
	}

	return servicekit.Secure(mux), nil
}

// authorize returns the caller's bearer token. Admin RPCs also require it to
// be the admin token.
func (s *Server) authorize(ctx context.Context, admin bool) (forgeauth.StaticToken, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	h := http.Header{}
	for _, value := range md.Get("authorization") {
		h.Add("Authorization", value)
	}

	token, ok := forgeauth.AuthorizationToken(h, "Bearer")
	if !ok {
		return "", status.Error(codes.Unauthenticated, "authentication required")
	}

	if admin {
		if err := servicekit.Authorize(ctx, s.admin); err != nil {
			return "", err
		}
	}

	return forgeauth.StaticToken(token), nil
}

// rpc runs one authorized RPC with the caller's token.
type rpc[T any] func(context.Context, forgeauth.StaticToken) (*T, error)

func call[T any](s *Server, ctx context.Context, admin bool, fn rpc[T]) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	token, err := s.authorize(ctx, admin)
	if err != nil {
		return nil, err
	}

	result, err := fn(ctx, token)
	if err != nil {
		return nil, rpcError(err)
	}

	return result, nil
}

func rpcError(err error) error {
	code := codes.Internal
	switch {
	case errors.Is(err, context.Canceled):
		code = codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		code = codes.DeadlineExceeded
	case errors.Is(err, broker.ErrUnauthorized):
		code = codes.Unauthenticated
	case errors.Is(err, broker.ErrForbidden):
		code = codes.PermissionDenied
	case errors.Is(err, broker.ErrInvalid):
		code = codes.InvalidArgument
	case errors.Is(err, broker.ErrNotFound):
		code = codes.NotFound
	case errors.Is(err, broker.ErrConflict):
		code = codes.FailedPrecondition
	case errors.Is(err, broker.ErrInvalidCredential):
		code = codes.InvalidArgument
	case errors.Is(err, broker.ErrUnavailable):
		code = codes.FailedPrecondition
	}

	return servicekit.Status(code)
}

func forge(f broker.Forge) *pb.Forge {
	return &pb.Forge{
		Id:         string(f.ID),
		Kind:       string(f.Kind),
		BaseUrl:    f.BaseURL,
		Name:       f.Name,
		GitBaseUrl: f.GitBaseURL,
	}
}

func connection(c broker.Connection) *pb.Connection {
	return &pb.Connection{
		Id:      string(c.ID),
		ForgeId: string(c.ForgeID),
		Name:    c.Name,
		Identity: &pb.Identity{
			Id:    c.Identity.ID,
			Login: c.Identity.Login,
			Name:  c.Identity.Name,
			Email: c.Identity.Email,
		},
		Status:    string(c.Status),
		CheckedAt: timestamppb.New(c.CheckedAt),
		CreatedAt: timestamppb.New(c.CreatedAt),
	}
}

func client(c broker.Client) *pb.Client {
	ids := make([]string, len(c.Connections))
	for i, id := range c.Connections {
		ids[i] = string(id)
	}

	return &pb.Client{
		Id:             string(c.ID),
		Name:           c.Name,
		ConnectionIds:  ids,
		CanIssueTokens: c.CanIssueTokens,
		AllConnections: c.AllConnections,
		CheckoutOnly:   c.CheckoutOnly,
	}
}

// CreateForge registers a validated endpoint for the owner.
func (s *Server) CreateForge(ctx context.Context, r *pb.CreateForgeRequest) (*pb.CreateForgeResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.CreateForgeResponse, error) {
		f, err := s.manager.RegisterForge(ctx, broker.Forge{
			Kind:       forgeauth.Kind(r.GetKind()),
			BaseURL:    r.GetBaseUrl(),
			Name:       r.GetName(),
			GitBaseURL: r.GetGitBaseUrl(),
		})
		return &pb.CreateForgeResponse{Forge: forge(f)}, err
	})
}

// ListForges lists owner endpoint metadata.
func (s *Server) ListForges(ctx context.Context, _ *pb.ListForgesRequest) (*pb.ListForgesResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.ListForgesResponse, error) {
		values, err := s.manager.ListForges(ctx)
		result := &pb.ListForgesResponse{}
		for _, f := range values {
			result.Forges = append(result.Forges, forge(f))
		}

		return result, err
	})
}

// DeleteForge removes an endpoint with no connections.
func (s *Server) DeleteForge(ctx context.Context, r *pb.DeleteForgeRequest) (*pb.DeleteForgeResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.DeleteForgeResponse, error) {
		return &pb.DeleteForgeResponse{}, s.manager.DeleteForge(ctx, broker.ID(r.GetId()))
	})
}

// CreateConnection validates and seals a forge credential.
func (s *Server) CreateConnection(ctx context.Context, r *pb.CreateConnectionRequest) (*pb.CreateConnectionResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.CreateConnectionResponse, error) {
		c, err := s.manager.CreateConnection(ctx, broker.ID(r.GetForgeId()), r.GetName(), forgeauth.StaticToken(r.GetCredential()))
		return &pb.CreateConnectionResponse{Connection: connection(c)}, err
	})
}

// ListConnections lists owner connection metadata only.
func (s *Server) ListConnections(ctx context.Context, _ *pb.ListConnectionsRequest) (*pb.ListConnectionsResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.ListConnectionsResponse, error) {
		values, err := s.manager.ListConnections(ctx)
		result := &pb.ListConnectionsResponse{}
		for _, c := range values {
			result.Connections = append(result.Connections, connection(c))
		}

		return result, err
	})
}

// GetConnection reads owner connection metadata only.
func (s *Server) GetConnection(ctx context.Context, r *pb.GetConnectionRequest) (*pb.GetConnectionResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.GetConnectionResponse, error) {
		c, err := s.manager.GetConnection(ctx, broker.ID(r.GetId()))
		return &pb.GetConnectionResponse{Connection: connection(c)}, err
	})
}

// TestConnection refreshes credential status and identity using Whoami.
func (s *Server) TestConnection(ctx context.Context, r *pb.TestConnectionRequest) (*pb.TestConnectionResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.TestConnectionResponse, error) {
		c, err := s.manager.TestConnection(ctx, broker.ID(r.GetId()))
		return &pb.TestConnectionResponse{Connection: connection(c)}, err
	})
}

// RotateCredential validates and atomically replaces a forge credential.
func (s *Server) RotateCredential(ctx context.Context, r *pb.RotateCredentialRequest) (*pb.RotateCredentialResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.RotateCredentialResponse, error) {
		c, err := s.manager.RotateCredential(ctx, broker.ID(r.GetId()), forgeauth.StaticToken(r.GetCredential()))
		return &pb.RotateCredentialResponse{Connection: connection(c)}, err
	})
}

// DeleteConnection removes connection metadata, ciphertext and client grants.
func (s *Server) DeleteConnection(ctx context.Context, r *pb.DeleteConnectionRequest) (*pb.DeleteConnectionResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.DeleteConnectionResponse, error) {
		return &pb.DeleteConnectionResponse{}, s.manager.DeleteConnection(ctx, broker.ID(r.GetId()))
	})
}

// CreateClient returns the new client's random token once.
func (s *Server) CreateClient(ctx context.Context, r *pb.CreateClientRequest) (*pb.CreateClientResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.CreateClientResponse, error) {
		if r.GetAllConnections() && (len(r.GetConnectionIds()) > 0 || r.GetCheckoutOnly()) {
			return nil, broker.ErrInvalid
		}

		ids := make([]broker.ID, len(r.GetConnectionIds()))
		for i, id := range r.GetConnectionIds() {
			ids[i] = broker.ID(id)
		}

		if r.GetToken() != "" {
			c, err := s.manager.RegisterClient(ctx, broker.Client{
				Name:           r.GetName(),
				Connections:    ids,
				AllConnections: r.GetAllConnections(),
				CanIssueTokens: r.GetCanIssueTokens(),
				CheckoutOnly:   r.GetCheckoutOnly(),
			}, forgeauth.StaticToken(r.GetToken()))
			return &pb.CreateClientResponse{Client: client(c), Token: r.GetToken()}, err
		}

		if r.GetAllConnections() {
			c, token, err := s.manager.CreateClientForAll(ctx, r.GetName(), r.GetCanIssueTokens())
			return &pb.CreateClientResponse{Client: client(c), Token: string(token)}, err
		}

		return s.createScopedClient(ctx, r, ids)
	})
}

func (s *Server) createScopedClient(ctx context.Context, r *pb.CreateClientRequest, ids []broker.ID) (*pb.CreateClientResponse, error) {
	if r.GetCheckoutOnly() {
		if r.GetCanIssueTokens() {
			return nil, broker.ErrInvalid
		}
		c, token, err := s.manager.CreateCheckoutClient(ctx, r.GetName(), ids)
		return &pb.CreateClientResponse{Client: client(c), Token: string(token)}, err
	}
	c, token, err := s.manager.CreateClient(ctx, r.GetName(), ids, r.GetCanIssueTokens())
	return &pb.CreateClientResponse{Client: client(c), Token: string(token)}, err
}

// ListClients lists owner client grants, without hashes or tokens.
func (s *Server) ListClients(ctx context.Context, _ *pb.ListClientsRequest) (*pb.ListClientsResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.ListClientsResponse, error) {
		values, err := s.manager.ListClients(ctx)
		result := &pb.ListClientsResponse{}
		for _, c := range values {
			result.Clients = append(result.Clients, client(c))
		}

		return result, err
	})
}

// DeleteClient immediately revokes a client token.
func (s *Server) DeleteClient(ctx context.Context, r *pb.DeleteClientRequest) (*pb.DeleteClientResponse, error) {
	return call(s, ctx, true, func(ctx context.Context, _ forgeauth.StaticToken) (*pb.DeleteClientResponse, error) {
		return &pb.DeleteClientResponse{}, s.manager.DeleteClient(ctx, broker.ID(r.GetId()))
	})
}

// IssueToken discloses the forge credential only to a scoped, permitted client.
func (s *Server) IssueToken(ctx context.Context, r *pb.IssueTokenRequest) (*pb.IssueTokenResponse, error) {
	return call(s, ctx, false, func(ctx context.Context, token forgeauth.StaticToken) (*pb.IssueTokenResponse, error) {
		issued, err := s.manager.IssueToken(ctx, token, broker.ID(r.GetConnectionId()))
		return &pb.IssueTokenResponse{
			Kind:       string(issued.Kind),
			BaseUrl:    issued.BaseURL,
			GitBaseUrl: issued.GitBaseURL,
			Token:      string(issued.Token),
		}, err
	})
}

// VerifyClient checks the bearer token's scope and connection health.
func (s *Server) VerifyClient(ctx context.Context, r *pb.VerifyClientRequest) (*pb.VerifyClientResponse, error) {
	return call(s, ctx, false, func(ctx context.Context, token forgeauth.StaticToken) (*pb.VerifyClientResponse, error) {
		c, err := s.manager.VerifyClient(ctx, token, broker.ID(r.GetConnectionId()))
		if err == nil && c.CheckoutOnly && !r.GetGitFetch() {
			return nil, broker.ErrForbidden
		}
		return &pb.VerifyClientResponse{Client: client(c)}, err
	})
}

// ListClientConnections lists the bearer token's connections, with kind and status.
func (s *Server) ListClientConnections(ctx context.Context, _ *pb.ListClientConnectionsRequest) (*pb.ListClientConnectionsResponse, error) {
	return call(s, ctx, false, func(ctx context.Context, token forgeauth.StaticToken) (*pb.ListClientConnectionsResponse, error) {
		values, err := s.manager.ClientConnections(ctx, token)
		result := &pb.ListClientConnectionsResponse{}
		for _, c := range values {
			result.Connections = append(result.Connections, &pb.ClientConnection{
				Id:     string(c.ID),
				Name:   c.Name,
				Kind:   string(c.Kind),
				Status: string(c.Status),
			})
		}

		return result, err
	})
}
