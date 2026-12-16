// Command forge-environments-service serves rented compute and native forge
// environments over REST and gRPC. Native repository environments optionally
// use sessions from forge-connector.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/native"
	"github.com/r59q/forge-tools/forge-environments/service/api"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc"
)

const httpWriteSlack = 5 * time.Second

type runtimeOptions struct {
	ready   func(grpcAddr, httpAddr net.Addr)
	now     func() time.Time
	wait    func(context.Context, time.Duration) error
	onPass  func(environments.ReclaimReport)
	onError func(environments.ReclaimFailure)
	logOut  io.Writer
}

// connectorSources asks the connector for its connections on every native RPC
// and opens a native environments client from the returned sessions. The
// service never handles forge credentials.
func connectorSources(conn *connector.Client) api.Sources {
	return func(ctx context.Context) (*native.Client, error) {
		conns, err := conn.Connections(ctx)
		if err != nil {
			return nil, err
		}

		list := make([]native.Source, len(conns))
		for i, c := range conns {
			list[i] = native.Source{ID: string(c.ID), Session: c.Session}
		}

		return native.New(list...)
	}
}

// nativeSources returns connector-backed native sources, or an empty client
// when no connector URL is configured.
func nativeSources(ctx context.Context, s settings) (api.Sources, error) {
	if s.ConnectorURL == "" {
		empty, err := native.New()
		if err != nil {
			return nil, errors.New("cannot initialize native environments client")
		}

		return api.Fixed(empty), nil
	}

	token, err := servicekit.BearerToken(ctx, "connector", s.ConnectorTokenFile, s.ConnectorTokenEnv)
	if err != nil {
		return nil, err
	}

	conn, err := connector.New(connector.Config{URL: s.ConnectorURL, Credentials: token})
	if err != nil {
		return nil, errors.New("connector URL must be an http or https URL")
	}

	return connectorSources(conn), nil
}

func reclaimErrorHandler(logOut io.Writer, hook func(environments.ReclaimFailure)) func(environments.ReclaimFailure) {
	return func(f environments.ReclaimFailure) {
		if logOut != nil {
			// Log only opaque IDs, never raw provider or transport error text.
			if f.ResourceID == "" {
				_, _ = fmt.Fprintln(logOut, "forge-environments: expiration cleanup scan failed")
			} else {
				_, _ = fmt.Fprintf(logOut, "forge-environments: expiration cleanup failed for resource %s\n", f.ResourceID)
			}
		}
		if hook != nil {
			hook(f)
		}
	}
}

func run(ctx context.Context, s settings, ready func(grpcAddr, httpAddr net.Addr)) error {
	return runWith(ctx, s, runtimeOptions{
		ready:  ready,
		logOut: os.Stderr,
	})
}

func runWith(ctx context.Context, s settings, opt runtimeOptions) error {
	token, err := servicekit.BearerToken(ctx, "service", s.TokenFile, s.TokenEnv)
	if err != nil {
		return err
	}

	srcs, err := nativeSources(ctx, s)
	if err != nil {
		return err
	}

	provs, err := buildProviders(ctx, s, opt.now)
	if err != nil {
		return err
	}

	store, err := environments.OpenFileStore(ctx, s.dataDirectory)
	if err != nil {
		return errors.New("cannot open environments data directory")
	}

	broker, err := environments.New(ctx, environments.Config{
		Store:     store,
		Providers: provs,
		Now:       opt.now,
	})
	if err != nil {
		return errors.New("cannot initialize environments broker")
	}
	defer func() { _ = broker.Close() }()

	reclaimer, err := environments.NewReclaimer(broker, environments.ReclaimConfig{
		PollInterval:    s.reclaim.pollInterval,
		RetryInterval:   s.reclaim.retryInterval,
		ShutdownTimeout: s.reclaim.shutdownTimeout,
		Wait:            opt.wait,
		OnPass:          opt.onPass,
		OnError:         reclaimErrorHandler(opt.logOut, opt.onError),
	})
	if err != nil {
		return errors.New("cannot initialize expiration cleanup")
	}

	service, err := api.New(broker, srcs, token, s.Timeout)
	if err != nil {
		return errors.New("cannot initialize API")
	}

	handler, err := service.REST(ctx)
	if err != nil {
		return errors.New("cannot initialize REST API")
	}

	reclaimCtx, reclaimCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { _ = reclaimer.Run(reclaimCtx) })
	defer wg.Wait()
	defer reclaimCancel()

	return servicekit.Server{
		GRPCAddress:  s.GRPCAddress,
		HTTPAddress:  s.HTTPAddress,
		Register:     func(g *grpc.Server) { pb.RegisterEnvironmentsServiceServer(g, service) },
		Handler:      handler,
		WriteTimeout: s.Timeout + httpWriteSlack,
		Ready:        opt.ready,
	}.Run(ctx)
}

func main() {
	servicekit.Main(func(ctx context.Context) error {
		s, err := parse(os.Args[1:], os.Getenv, os.Stdout)
		if err != nil {
			return err
		}

		return run(ctx, s, nil)
	})
}
