// Package api exposes Forge Chat metadata and machine enrollment over REST and gRPC.
package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/internal/gatewayauth"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/codes"
)

// Metadata serves the chat preferences shared by the users of a deployment.
type Metadata struct {
	pb.UnimplementedChatServiceServer
	data    *store.Store
	token   forgeauth.Credentials
	gateway forgeauth.Credentials
	timeout time.Duration
}

// NewMetadata creates the authenticated metadata API.
func NewMetadata(data *store.Store, token forgeauth.Credentials, timeout time.Duration, opts ...Option) *Metadata {
	cfg := applyOptions(opts)
	return &Metadata{data: data, token: token, gateway: cfg.gateway, timeout: timeout}
}

// REST returns the generated HTTP routes for the metadata API.
func (s *Metadata) REST(ctx context.Context) (http.Handler, error) {
	return REST(ctx, s, nil)
}

// REST registers the generated metadata and optional machine APIs on one HTTP handler.
func REST(ctx context.Context, chats *Metadata, machineAPI *Machines) (http.Handler, error) {
	gateway := servicekit.NewMux(true)
	if err := pb.RegisterChatServiceHandlerServer(ctx, gateway, chats); err != nil {
		return nil, err
	}
	if machineAPI != nil {
		if err := pb.RegisterMachineServiceHandlerServer(ctx, gateway, machineAPI); err != nil {
			return nil, err
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(withHTTPMetadata(r.Context(), r.Header))
		// Bind the legacy route to the configured machine before decoding body or query fields.
		const legacy = "/v1/chat-metadata"
		if r.URL.Path == legacy || strings.HasPrefix(r.URL.Path, legacy+"/") {
			r.URL.Path = "/v1/chat-machines/" + machines.DefaultID + strings.TrimPrefix(r.URL.Path, "/v1")
		}
		gateway.ServeHTTP(w, r)
	}), nil
}

// ListChatMetadata returns the saved UI preferences.
func (s *Metadata) ListChatMetadata(ctx context.Context, req *pb.ListChatMetadataRequest) (*pb.ListChatMetadataResponse, error) {
	return callWithTimeout(ctx, s.timeout, s.authorize, metadataCode, func(ctx context.Context) (*pb.ListChatMetadataResponse, error) {
		records, err := s.data.ListMachine(ctx, req.GetMachineId())
		return &pb.ListChatMetadataResponse{Chats: records}, err
	})
}

// UpdateChatMetadata updates the supplied UI preference fields.
func (s *Metadata) UpdateChatMetadata(ctx context.Context, req *pb.UpdateChatMetadataRequest) (*pb.UpdateChatMetadataResponse, error) {
	return callWithTimeout(ctx, s.timeout, s.authorize, metadataCode, func(ctx context.Context) (*pb.UpdateChatMetadataResponse, error) {
		record, err := s.data.Patch(ctx, req)
		return &pb.UpdateChatMetadataResponse{Chat: record}, err
	})
}

func (s *Metadata) authorize(ctx context.Context) error {
	md := incomingMetadata(ctx)
	if gatewayauth.AuthorizeBearer(ctx, md, s.token) {
		return nil
	}
	if _, ok := gatewayauth.Authenticate(ctx, md, s.gateway); ok {
		return nil
	}
	return servicekit.Status(codes.Unauthenticated)
}

func metadataCode(err error) codes.Code {
	if errors.Is(err, store.ErrInvalid) {
		return codes.InvalidArgument
	}
	return servicekit.ForgeCode(err)
}
