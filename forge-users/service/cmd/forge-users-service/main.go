// Command forge-users-service serves user authentication, OIDC/GitHub OAuth2
// browser login with hardened session cookies, first-admin bootstrap, and
// gRPC/REST user and access management APIs.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-users/library/users"
	"github.com/r59q/forge-tools/forge-users/service/api"
	"github.com/r59q/forge-tools/forge-users/service/authhttp"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
	"google.golang.org/grpc"
)

const httpWriteSlack = 5 * time.Second

type runtimeOptions struct {
	ready         func(grpcAddr, httpAddr net.Addr)
	now           func() time.Time
	getenv        func(string) string
	logOut        io.Writer
	pruneInterval time.Duration
}

func run(ctx context.Context, s settings, ready func(grpcAddr, httpAddr net.Addr)) error {
	return runWith(ctx, s, runtimeOptions{
		ready:         ready,
		getenv:        os.Getenv,
		logOut:        os.Stderr,
		pruneInterval: defaultPruneInterval,
	})
}

func runWith(ctx context.Context, s settings, opt runtimeOptions) error {
	getenv := opt.getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	token, err := servicekit.BearerToken(ctx, "service", s.TokenFile, s.TokenEnv)
	if err != nil {
		return err
	}

	store, err := openStore(ctx, s, getenv, opt.now)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	if generatedCode, ok := store.TakeBootstrapCode(); ok && opt.logOut != nil {
		_, _ = fmt.Fprintf(opt.logOut, "forge-users: first-admin bootstrap code (one-time use): %s\n", generatedCode)
	}

	apiSrv, rootMux, err := buildServers(ctx, store, token, s, opt.now)
	if err != nil {
		return err
	}

	pruneCtx, pruneCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	if opt.pruneInterval > 0 {
		wg.Go(func() { runPruneLoop(pruneCtx, store, opt.pruneInterval) })
	}
	defer wg.Wait()
	defer pruneCancel()

	return servicekit.Server{
		GRPCAddress:  s.GRPCAddress,
		HTTPAddress:  s.HTTPAddress,
		Register:     func(g *grpc.Server) { pb.RegisterUsersServiceServer(g, apiSrv) },
		Handler:      rootMux,
		WriteTimeout: s.Timeout + httpWriteSlack,
		Ready:        opt.ready,
	}.Run(ctx)
}

func openStore(ctx context.Context, s settings, getenv func(string) string, now func() time.Time) (*users.Store, error) {
	bootstrapCode, err := resolveOptionalSecret(
		getenv,
		"bootstrap code",
		s.bootstrapCodeFile,
		s.bootstrapCodeEnv,
		defaultBootstrapCodeEnv,
	)
	if err != nil {
		return nil, err
	}

	providers, err := buildProviders(s, getenv, now)
	if err != nil {
		return nil, err
	}

	store, err := users.Open(ctx, users.Config{
		DataDir:       s.dataDir,
		BootstrapCode: bootstrapCode,
		SessionTTL:    s.sessionTTL,
		InviteTTL:     s.inviteTTL,
		FlowTTL:       s.flowTTL,
		Providers:     providers,
		Now:           now,
	})
	if err != nil {
		return nil, errors.New("cannot open users store")
	}

	return store, nil
}

func buildServers(
	ctx context.Context,
	store *users.Store,
	token servicekit.Token,
	s settings,
	now func() time.Time,
) (*api.Server, *http.ServeMux, error) {
	apiSrv, err := api.New(store, token, s.Timeout)
	if err != nil {
		return nil, nil, errors.New("cannot initialize API")
	}

	restHandler, err := apiSrv.REST(ctx)
	if err != nil {
		return nil, nil, errors.New("cannot initialize REST API")
	}

	browserHandler, err := authhttp.New(authhttp.Config{
		Store:        store,
		PublicURL:    s.publicURL,
		CookieName:   s.cookieName,
		CookieSecure: s.cookieSecure,
		Now:          now,
	})
	if err != nil {
		return nil, nil, errors.New("cannot initialize browser auth handler")
	}

	rootMux := http.NewServeMux()
	rootMux.Handle("/auth/", browserHandler)
	rootMux.Handle("/v1/", restHandler)

	return apiSrv, rootMux, nil
}

func runPruneLoop(ctx context.Context, store *users.Store, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = store.PruneExpired(ctx)
		}
	}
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
