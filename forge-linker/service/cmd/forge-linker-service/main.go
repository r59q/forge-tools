// Command forge-linker-service exposes forge-linker and forge-context's link web
// over authenticated gRPC and REST endpoints. It runs standalone without upstream
// forge services configured, using inline mode, manual catalogs, and local SQLite storage.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/library/sqlite"
	"github.com/r59q/forge-tools/forge-linker/service/api"
	pb "github.com/r59q/forge-tools/forge-linker/service/linkerpb"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"google.golang.org/grpc"
)

const (
	httpReadTimeout  = 15 * time.Second
	catalogDBName    = "catalogs.db"
	contextDBName    = "context.db"
	defaultDataDir   = "./linker-data"
	defaultGRPCAddr  = "127.0.0.1:9111"
	defaultHTTPAddr  = "127.0.0.1:8101"
	defaultReqTimout = "30s"
)

type settings struct {
	servicekit.Settings
	dataDir         string
	defaultCatalog  string
	syncTimeout     time.Duration
	syncInterval    time.Duration
	syncConcurrency int
	maxCatalogs     int
	adapters        adapterSettings
}

func parse(args []string, getenv func(string) string, help io.Writer) (settings, error) {
	var s settings
	var syncTimeout, syncInterval, syncConcurrency, maxCatalogs string

	extra := func(fs *flag.FlagSet, env servicekit.Env) {
		fs.StringVar(&s.dataDir, "data-dir", env("DATA_DIR", defaultDataDir),
			"private directory storing catalog and forge-context SQLite databases")
		fs.StringVar(&s.defaultCatalog, "default-catalog", env("DEFAULT_CATALOG", ""),
			"optional catalog name created on startup if absent")
		fs.StringVar(&syncTimeout, "sync-timeout", env("SYNC_TIMEOUT", "5m"),
			"maximum duration for one catalog sync run")
		fs.StringVar(&syncInterval, "sync-interval", env("SYNC_INTERVAL", "0s"),
			"periodic background sync interval (0 disables periodic refresh)")
		fs.StringVar(&syncConcurrency, "sync-concurrency", env("SYNC_CONCURRENCY", strconv.Itoa(syncer.DefaultMaxConcurrent)),
			"maximum concurrent catalog sync operations")
		fs.StringVar(&maxCatalogs, "max-catalogs", env("MAX_CATALOGS", strconv.Itoa(api.DefaultMaxCatalogs)),
			"maximum number of named catalogs")
		s.adapters.register(fs, env)
	}

	shared, err := servicekit.Parse(args, getenv, help, servicekit.Options{
		Name:       "forge-linker-service",
		Prefix:     "FORGE_LINKER",
		GRPCListen: defaultGRPCAddr,
		HTTPListen: defaultHTTPAddr,
		Timeout:    defaultReqTimout,
	}, extra)
	if err != nil {
		return settings{}, err
	}
	s.Settings = shared

	if s.syncTimeout, err = time.ParseDuration(syncTimeout); err != nil || s.syncTimeout <= 0 {
		return settings{}, errors.New("invalid sync-timeout")
	}
	if s.syncInterval, err = time.ParseDuration(syncInterval); err != nil || s.syncInterval < 0 {
		return settings{}, errors.New("invalid sync-interval")
	}
	if s.syncConcurrency, err = strconv.Atoi(syncConcurrency); err != nil || s.syncConcurrency <= 0 {
		return settings{}, errors.New("invalid sync-concurrency")
	}
	if s.maxCatalogs, err = strconv.Atoi(maxCatalogs); err != nil || s.maxCatalogs <= 0 {
		return settings{}, errors.New("invalid max-catalogs")
	}
	if s.dataDir == "" {
		return settings{}, errors.New("invalid data-dir")
	}
	if err := s.adapters.validate(); err != nil {
		return settings{}, err
	}
	return s, nil
}

func prepareDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("cannot create data directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("cannot open data directory")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("data directory must not be accessible to group or others (mode %v)", info.Mode().Perm())
	}
	return nil
}

type storageHandles struct {
	catalogs *sqlite.Store
	contexts *contextstore.SQLiteStore
}

func (h storageHandles) close() error {
	var firstErr error
	if h.catalogs != nil {
		if err := h.catalogs.Close(); err != nil {
			firstErr = errors.New("cannot close catalog storage")
		}
	}
	if h.contexts != nil {
		if err := h.contexts.Close(); err != nil && firstErr == nil {
			firstErr = errors.New("cannot close context storage")
		}
	}
	return firstErr
}

func openStores(ctx context.Context, dataDir string) (storageHandles, error) {
	if err := prepareDataDir(dataDir); err != nil {
		return storageHandles{}, err
	}
	catalogStore, err := sqlite.Open(ctx, filepath.Join(dataDir, catalogDBName))
	if err != nil {
		return storageHandles{}, errors.New("cannot open catalog storage")
	}
	ctxStore, err := contextstore.OpenSQLite(ctx, filepath.Join(dataDir, contextDBName))
	if err != nil {
		_ = catalogStore.Close()
		return storageHandles{}, errors.New("cannot open context storage")
	}
	return storageHandles{catalogs: catalogStore, contexts: ctxStore}, nil
}

func run(ctx context.Context, s settings, ready func(grpcAddr, httpAddr net.Addr)) (err error) {
	token, err := servicekit.BearerToken(ctx, "service", s.TokenFile, s.TokenEnv)
	if err != nil {
		return err
	}
	stores, err := openStores(ctx, s.dataDir)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := stores.close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	engine := linker.NewEngine(linker.EngineOptions{Store: stores.catalogs, ContextStore: stores.contexts})
	if s.defaultCatalog != "" {
		if createErr := engine.CreateCatalog(ctx, s.defaultCatalog); createErr != nil && !errors.Is(createErr, linker.ErrExists) {
			return errors.New("cannot initialize default catalog")
		}
	}

	wired, err := s.adapters.wire(ctx, engine, stores.contexts)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := wired.close(context.WithoutCancel(ctx)); err == nil && closeErr != nil {
			err = errors.New("cannot close source adapters")
		}
	}()

	coord, err := syncer.New(syncer.Config{
		Engine:          engine,
		Adapters:        wired.sourceAdapters,
		MaxConcurrent:   s.syncConcurrency,
		SyncTimeout:     s.syncTimeout,
		RefreshInterval: s.syncInterval,
	})
	if err != nil {
		return errors.New("cannot initialize sync coordinator")
	}
	coord.Start(ctx)
	defer coord.Stop()

	if poller := wired.startReactor(ctx, coord, engine, s.adapters.reactorPollInterval); poller != nil {
		defer poller.Stop()
	}

	srv, err := api.New(api.Config{
		Engine:       engine,
		Store:        stores.catalogs,
		ContextStore: stores.contexts,
		Coordinator:  coord,
		OnDemand:     wired.onDemand,
		Token:        token,
		Timeout:      s.Timeout,
		SyncTimeout:  s.syncTimeout,
		MaxCatalogs:  s.maxCatalogs,
	})
	if err != nil {
		return errors.New("cannot initialize API")
	}
	handler, err := srv.REST(ctx)
	if err != nil {
		return errors.New("cannot initialize REST API")
	}

	return servicekit.Server{
		GRPCAddress:  s.GRPCAddress,
		HTTPAddress:  s.HTTPAddress,
		Register:     func(g *grpc.Server) { pb.RegisterLinkerServiceServer(g, srv) },
		GRPCOptions:  srv.GRPCOptions(),
		Handler:      handler,
		WriteTimeout: max(s.Timeout, s.syncTimeout) + httpReadTimeout,
		Ready:        ready,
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
