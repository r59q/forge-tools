package main

import (
	"context"
	"crypto/tls"
	"errors"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	brokerpb "github.com/r59q/forge-tools/forge-connector/library/brokerpb"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// remoteConnector calls the forge-connector broker admin API. It implements
// management.ConnectorAdmin.
type remoteConnector struct {
	client   brokerpb.BrokerServiceClient
	token    forgeauth.Credentials
	excluded []forgeauth.Credentials
}

func (s settings) connector(ctx context.Context, excluded ...forgeauth.Credentials) (*remoteConnector, func(), error) {
	if s.connectorAddress == "" {
		return nil, func() {}, nil
	}

	var token forgeauth.Credentials = forgeauth.EnvToken(s.connectorTokenEnv)
	if s.connectorTokenFile != "" {
		token = forgeauth.FileToken(s.connectorTokenFile)
	}
	if _, err := secondToken(ctx, "connector admin", token, excluded...); err != nil {
		return nil, nil, err
	}

	transport := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if s.connectorInsecure {
		transport = insecure.NewCredentials()
	}

	conn, err := grpc.NewClient(s.connectorAddress, grpc.WithTransportCredentials(transport))
	if err != nil {
		return nil, nil, errors.New("cannot initialize connector connection")
	}

	return &remoteConnector{client: brokerpb.NewBrokerServiceClient(conn), token: token, excluded: excluded}, func() { _ = conn.Close() }, nil
}

// brokerCall calls one broker RPC.
type brokerCall[T any] func(context.Context, brokerpb.BrokerServiceClient) (*T, error)

// invoke sends the admin token, rereading it for rotation, and maps status
// codes back to broker errors. Responses are never logged.
func invoke[T any](ctx context.Context, c *remoteConnector, fn brokerCall[T]) (*T, error) {
	token, err := secondToken(ctx, "connector admin", c.token, c.excluded...)
	if err != nil {
		return nil, err
	}

	return send(ctx, c, token, fn)
}

// send calls the broker with token as bearer credential.
func send[T any](ctx context.Context, c *remoteConnector, token string, fn brokerCall[T]) (*T, error) {
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
	result, err := fn(ctx, c.client)
	if status.Code(err) == codes.OK {
		return result, nil
	}

	return nil, brokerError(err)
}

// brokerError maps a failed broker call's status code to a broker error.
func brokerError(err error) error {
	switch status.Code(err) {
	case codes.Unauthenticated:
		return broker.ErrUnauthorized
	case codes.Canceled:
		return context.Canceled
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.InvalidArgument:
		return broker.ErrInvalid
	case codes.NotFound:
		return broker.ErrNotFound
	case codes.FailedPrecondition:
		return broker.ErrConflict
	default:
		return errors.New("connector unavailable")
	}
}

func forge(f *brokerpb.Forge) broker.Forge {
	return broker.Forge{
		ID:      broker.ID(f.GetId()),
		Kind:    forgeauth.Kind(f.GetKind()),
		BaseURL: f.GetBaseUrl(),
		Name:    f.GetName(),
	}
}

func connection(c *brokerpb.Connection) broker.Connection {
	i := c.GetIdentity()
	out := broker.Connection{
		ID:      broker.ID(c.GetId()),
		ForgeID: broker.ID(c.GetForgeId()),
		Name:    c.GetName(),
		Status:  broker.Status(c.GetStatus()),
		Identity: forgeauth.Identity{
			ID:    i.GetId(),
			Login: i.GetLogin(),
			Name:  i.GetName(),
			Email: i.GetEmail(),
		},
	}
	if c.GetCheckedAt() != nil {
		out.CheckedAt = c.GetCheckedAt().AsTime()
	}
	if c.GetCreatedAt() != nil {
		out.CreatedAt = c.GetCreatedAt().AsTime()
	}

	return out
}

func client(c *brokerpb.Client) broker.Client {
	out := broker.Client{
		ID:             broker.ID(c.GetId()),
		Name:           c.GetName(),
		CanIssueTokens: c.GetCanIssueTokens(),
		AllConnections: c.GetAllConnections(),
		CheckoutOnly:   c.GetCheckoutOnly(),
	}
	for _, id := range c.GetConnectionIds() {
		out.Connections = append(out.Connections, broker.ID(id))
	}

	return out
}

func (c *remoteConnector) ListForges(ctx context.Context) ([]broker.Forge, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.ListForgesResponse, error) {
		return b.ListForges(ctx, &brokerpb.ListForgesRequest{})
	})
	var out []broker.Forge
	for _, f := range r.GetForges() {
		out = append(out, forge(f))
	}

	return out, err
}

func (c *remoteConnector) CreateForge(ctx context.Context, kind forgeauth.Kind, baseURL, name string) (broker.Forge, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.CreateForgeResponse, error) {
		return b.CreateForge(ctx, &brokerpb.CreateForgeRequest{Kind: string(kind), BaseUrl: baseURL, Name: name})
	})
	return forge(r.GetForge()), err
}

func (c *remoteConnector) DeleteForge(ctx context.Context, id broker.ID) error {
	_, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.DeleteForgeResponse, error) {
		return b.DeleteForge(ctx, &brokerpb.DeleteForgeRequest{Id: string(id)})
	})
	return err
}

func (c *remoteConnector) ListConnections(ctx context.Context) ([]broker.Connection, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.ListConnectionsResponse, error) {
		return b.ListConnections(ctx, &brokerpb.ListConnectionsRequest{})
	})
	var out []broker.Connection
	for _, conn := range r.GetConnections() {
		out = append(out, connection(conn))
	}

	return out, err
}

func (c *remoteConnector) CreateConnection(
	ctx context.Context,
	forgeID broker.ID,
	name string,
	credential forgeauth.StaticToken,
) (broker.Connection, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.CreateConnectionResponse, error) {
		return b.CreateConnection(ctx, &brokerpb.CreateConnectionRequest{ForgeId: string(forgeID), Name: name, Credential: string(credential)})
	})
	return connection(r.GetConnection()), err
}

func (c *remoteConnector) TestConnection(ctx context.Context, id broker.ID) (broker.Connection, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.TestConnectionResponse, error) {
		return b.TestConnection(ctx, &brokerpb.TestConnectionRequest{Id: string(id)})
	})
	return connection(r.GetConnection()), err
}

func (c *remoteConnector) RotateCredential(ctx context.Context, id broker.ID, credential forgeauth.StaticToken) (broker.Connection, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.RotateCredentialResponse, error) {
		return b.RotateCredential(ctx, &brokerpb.RotateCredentialRequest{Id: string(id), Credential: string(credential)})
	})
	return connection(r.GetConnection()), err
}

func (c *remoteConnector) DeleteConnection(ctx context.Context, id broker.ID) error {
	_, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.DeleteConnectionResponse, error) {
		return b.DeleteConnection(ctx, &brokerpb.DeleteConnectionRequest{Id: string(id)})
	})
	return err
}

func (c *remoteConnector) ListClients(ctx context.Context) ([]broker.Client, error) {
	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.ListClientsResponse, error) {
		return b.ListClients(ctx, &brokerpb.ListClientsRequest{})
	})
	var out []broker.Client
	for _, cl := range r.GetClients() {
		out = append(out, client(cl))
	}

	return out, err
}

func (c *remoteConnector) RegisterClient(ctx context.Context, cl broker.Client, token forgeauth.StaticToken) (broker.Client, error) {
	ids := make([]string, len(cl.Connections))
	for i, id := range cl.Connections {
		ids[i] = string(id)
	}

	r, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.CreateClientResponse, error) {
		return b.CreateClient(ctx, &brokerpb.CreateClientRequest{
			Name:           cl.Name,
			ConnectionIds:  ids,
			AllConnections: cl.AllConnections,
			CanIssueTokens: cl.CanIssueTokens,
			CheckoutOnly:   cl.CheckoutOnly,
			Token:          string(token),
		})
	})

	return client(r.GetClient()), err
}

// ClientConnections authenticates with token itself, not the admin token.
func (c *remoteConnector) ClientConnections(ctx context.Context, token forgeauth.StaticToken) ([]broker.ClientConnection, error) {
	list := func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.ListClientConnectionsResponse, error) {
		return b.ListClientConnections(ctx, &brokerpb.ListClientConnectionsRequest{})
	}
	r, err := send(ctx, c, string(token), list)
	var out []broker.ClientConnection
	for _, conn := range r.GetConnections() {
		out = append(out, broker.ClientConnection{
			ID:     broker.ID(conn.GetId()),
			Name:   conn.GetName(),
			Kind:   forgeauth.Kind(conn.GetKind()),
			Status: broker.Status(conn.GetStatus()),
		})
	}

	return out, err
}

func (c *remoteConnector) DeleteClient(ctx context.Context, id broker.ID) error {
	_, err := invoke(ctx, c, func(ctx context.Context, b brokerpb.BrokerServiceClient) (*brokerpb.DeleteClientResponse, error) {
		return b.DeleteClient(ctx, &brokerpb.DeleteClientRequest{Id: string(id)})
	})
	return err
}
