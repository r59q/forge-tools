// Command forge-chat-service serves the chat app, its metadata and forge-agents
// forwarding routes.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/internal/workerlink"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc"
)

type settings struct {
	servicekit.Settings
	access                                        delegationFiles
	assets, data, agentsTokenFile, agentsTokenEnv string
	gatewayTokenFile, gatewayTokenEnv             string
	agentsURL, managementURL                      *url.URL
	streamTimeout                                 time.Duration
}

func parse(args []string, getenv func(string) string, help io.Writer) (settings, error) {
	var s settings
	var upstream, management, streamTimeout string
	extra := func(flags *flag.FlagSet, env servicekit.Env) {
		s.access.flags(flags, env)
		flags.StringVar(&s.assets, "assets", env("ASSETS", "../frontend/dist/web"), "directory of prebuilt app assets")
		flags.StringVar(&s.data, "data-dir", env("DATA_DIR", "./chat-data"), "directory for chat metadata, subscribers and machines")
		flags.StringVar(&upstream, "agents-url", env("AGENTS_URL", "http://127.0.0.1:8096"), "forge-agents REST base URL")
		flags.StringVar(&management, "checkout-management-url", env("CHECKOUT_MANAGEMENT_URL", ""), "internal Management REST URL")
		flags.StringVar(&s.agentsTokenFile, "agents-token-file", env("AGENTS_TOKEN_FILE", ""), "file containing the upstream bearer token")
		flags.StringVar(&s.agentsTokenEnv, "agents-token-env", env("AGENTS_TOKEN_ENV", ""), "name of the upstream token variable")
		flags.StringVar(&s.gatewayTokenFile, "gateway-token-file", env("GATEWAY_TOKEN_FILE", ""),
			"optional file containing the gateway bearer token")
		flags.StringVar(&s.gatewayTokenEnv, "gateway-token-env", env("GATEWAY_TOKEN_ENV", ""),
			"optional gateway token variable name")
		flags.StringVar(&streamTimeout, "stream-timeout", env("STREAM_TIMEOUT", "11m"), "maximum duration of a forwarded stream")
	}
	shared, err := servicekit.Parse(args, getenv, help, servicekit.Options{
		Name: "forge-chat-service", Prefix: "FORGE_CHAT", GRPCListen: "127.0.0.1:9107", HTTPListen: "127.0.0.1:8097", Timeout: "30s",
	}, extra)
	if err != nil {
		return settings{}, err
	}
	s.Settings = shared
	if s.agentsTokenEnv != "" && s.agentsTokenFile != "" {
		return settings{}, errors.New("choose one upstream token source")
	}
	if s.agentsTokenFile == "" && s.agentsTokenEnv == "" {
		s.agentsTokenEnv = "FORGE_CHAT_AGENTS_TOKEN"
	}
	if s.gatewayTokenFile != "" && s.gatewayTokenEnv != "" {
		return settings{}, errors.New("choose one gateway token source")
	}
	s.streamTimeout, err = time.ParseDuration(streamTimeout)
	if err != nil || s.streamTimeout <= 0 || s.assets == "" || s.data == "" {
		return settings{}, errors.New("invalid chat settings")
	}
	s.agentsURL, err = agentsURL(upstream)
	if err == nil && management != "" {
		s.managementURL, err = agentsURL(management)
		if err != nil {
			return settings{}, errors.New("invalid checkout management URL")
		}
	}
	return s, err
}

func agentsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("invalid forge-agents URL")
	}
	return u, nil
}

func run(ctx context.Context, s settings) error {
	return serve(ctx, s, nil)
}

func serve(ctx context.Context, s settings, ready func(grpcAddr, httpAddr net.Addr)) (err error) {
	token, err := servicekit.BearerToken(ctx, "chat service", s.TokenFile, s.TokenEnv)
	if err != nil {
		return err
	}
	upstream, err := servicekit.BearerToken(ctx, "forge-agents", s.agentsTokenFile, s.agentsTokenEnv)
	if err != nil {
		return err
	}
	assets, err := os.OpenRoot(s.assets)
	if err != nil {
		return errors.New("cannot open app assets")
	}
	defer func() { err = errors.Join(err, assets.Close()) }()
	data, err := store.Open(s.data)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, data.Close()) }()

	proxy := web.NewAgentProxy(s.agentsURL, upstream, s.Timeout, s.streamTimeout)
	proxy.Delegation, err = s.access.load(ctx, s.data)
	if err != nil {
		return err
	}
	if registry := proxy.Delegation.Subscribers; registry != nil {
		defer func() { err = errors.Join(err, registry.Close()) }()
	}
	gatewayToken, err := s.gatewayToken(ctx, token, upstream, proxy.Delegation.Operator, proxy.Delegation.Token)
	if err != nil {
		return err
	}
	var apiOpts []api.Option
	if gatewayToken != nil {
		proxy.Delegation.Gateway = gatewayToken
		apiOpts = append(apiOpts, api.WithGatewayToken(gatewayToken))
	}
	registry, err := openMachineRegistry(ctx, s.data, s.managementURL, proxy)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, registry.Close()) }()

	gateway := workerlink.NewGateway(registry)
	proxy.Dispatch = gateway.Dispatch
	proxy.DefaultEnabled = registry.DefaultEnabled
	proxy.CheckoutConnections = registry.CheckoutConnections
	proxy.ArchiveAgent = func(ctx context.Context, machineID, agentID string) {
		archived := true
		_, _ = data.Patch(ctx, &pb.UpdateChatMetadataRequest{MachineId: machineID, Id: agentID, Archived: &archived})
	}

	metadata := api.NewMetadata(data, token, s.Timeout, apiOpts...)
	machineOpts := append(slices.Clone(apiOpts), api.WithMachineSpecs(proxy.HostSpecs))
	machineAPI := api.NewMachines(registry, token, proxy.Delegation.Operator, s.Timeout, machineOpts...)
	rest, err := api.REST(ctx, metadata, machineAPI)
	if err != nil {
		return err
	}
	return (servicekit.Server{
		GRPCAddress: s.GRPCAddress,
		HTTPAddress: s.HTTPAddress,
		Register: func(g *grpc.Server) {
			pb.RegisterChatServiceServer(g, metadata)
			pb.RegisterMachineServiceServer(g, machineAPI)
		},
		Handler:      web.Handler(assets.FS(), gateway.Routes(rest), proxy, token),
		WriteTimeout: s.Timeout + 10*time.Second,
		Ready:        ready,
	}).Run(ctx)
}

func openMachineRegistry(
	ctx context.Context, dataDir string, managementURL *url.URL, proxy *web.AgentProxy,
) (*machines.Registry, error) {
	var grants machines.CheckoutGrants
	if managementURL != nil {
		mgmt, err := openCheckoutManagement(managementURL, proxy.Delegation.Operator)
		if err != nil {
			return nil, err
		}
		grants = mgmt
		proxy.Repositories = mgmt.Repositories
	}
	return machines.OpenWithCheckouts(ctx, dataDir, grants)
}

func main() {
	servicekit.Main(func(ctx context.Context) error {
		s, err := parse(os.Args[1:], os.Getenv, os.Stdout)
		if err != nil {
			return err
		}
		return run(ctx, s)
	})
}
