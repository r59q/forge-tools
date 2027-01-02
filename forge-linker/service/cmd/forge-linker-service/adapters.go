package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/r59q/forge-tools/forge-actions/service/actionspb"
	"github.com/r59q/forge-tools/forge-changes/service/changespb"
	"github.com/r59q/forge-tools/forge-checkouts/service/checkoutspb"
	"github.com/r59q/forge-tools/forge-code/service/codepb"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
	"github.com/r59q/forge-tools/forge-linker/service/adapters"
	"github.com/r59q/forge-tools/forge-linker/service/api"
	"github.com/r59q/forge-tools/forge-linker/service/syncer"
	"github.com/r59q/forge-tools/forge-reactor/service/reactorpb"
	"github.com/r59q/forge-tools/forge-repositories/service/repositoriespb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	copiesDir                  = "copies"
	defaultReactorPollInterval = "5s"
)

type upstreamSettings struct {
	name      string
	envPrefix string
	addr      string
	rawInsec  string
	insecure  bool
	tokenFile string
	tokenEnv  string
}

func (u *upstreamSettings) register(fs *flag.FlagSet, env servicekit.Env, name, envPrefix string) {
	u.name = name
	u.envPrefix = envPrefix
	fs.StringVar(&u.addr, name+"-addr", env(envPrefix+"_ADDR", ""), "optional forge-"+name+" gRPC address")
	fs.StringVar(&u.rawInsec, name+"-insecure", env(envPrefix+"_INSECURE", "false"),
		"reach forge-"+name+" without TLS (true or false)")
	fs.StringVar(&u.tokenFile, name+"-token-file", env(envPrefix+"_TOKEN_FILE", ""),
		"file containing the forge-"+name+" service token")
	fs.StringVar(&u.tokenEnv, name+"-token-env", env(envPrefix+"_TOKEN_ENV", ""),
		"forge-"+name+" token variable name (default FORGE_LINKER_"+envPrefix+"_TOKEN)")
}

func (u *upstreamSettings) validate() error {
	var err error
	if u.insecure, err = strconv.ParseBool(u.rawInsec); err != nil {
		return fmt.Errorf("invalid %s-insecure setting", u.name)
	}
	if u.addr == "" {
		return nil
	}
	if u.tokenFile != "" && u.tokenEnv != "" {
		return fmt.Errorf("choose one %s token source", u.name)
	}
	if u.tokenFile == "" && u.tokenEnv == "" {
		u.tokenEnv = "FORGE_LINKER_" + u.envPrefix + "_TOKEN"
	}
	return nil
}

type upstreamConn struct {
	conn  *grpc.ClientConn
	token forgeauth.Credentials
}

func (u upstreamSettings) connect(ctx context.Context) (upstreamConn, error) {
	if u.addr == "" {
		return upstreamConn{}, nil
	}
	token, err := servicekit.BearerToken(ctx, u.name, u.tokenFile, u.tokenEnv)
	if err != nil {
		return upstreamConn{}, err
	}
	transport := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if u.insecure {
		transport = insecure.NewCredentials()
	}
	conn, err := grpc.NewClient(u.addr, grpc.WithTransportCredentials(transport))
	if err != nil {
		return upstreamConn{}, fmt.Errorf("invalid %s address", u.name)
	}
	return upstreamConn{conn: conn, token: token}, nil
}

type adapterSettings struct {
	repositories        upstreamSettings
	issues              upstreamSettings
	checkouts           upstreamSettings
	changes             upstreamSettings
	code                upstreamSettings
	actions             upstreamSettings
	reactor             upstreamSettings
	checkoutsDataDir    string
	checkoutsReported   string
	checkoutRoot        adapters.CheckoutRoot
	rawSymbolParses     string
	symbolParses        int
	rawReactorInterval  string
	reactorPollInterval time.Duration
}

func (a *adapterSettings) register(fs *flag.FlagSet, env servicekit.Env) {
	a.repositories.register(fs, env, "repositories", "REPOSITORIES")
	a.issues.register(fs, env, "issues", "ISSUES")
	a.checkouts.register(fs, env, "checkouts", "CHECKOUTS")
	a.changes.register(fs, env, "changes", "CHANGES")
	a.code.register(fs, env, "code", "CODE")
	a.actions.register(fs, env, "actions", "ACTIONS")
	a.reactor.register(fs, env, "reactor", "REACTOR")

	fs.StringVar(&a.checkoutsDataDir, "checkouts-data-dir", env("CHECKOUTS_DATA_DIR", ""),
		"forge-checkouts data directory mounted read-only (enables checkout/symbol/concept/evidence adapters)")
	fs.StringVar(&a.checkoutsReported, "checkouts-reported-data-dir", env("CHECKOUTS_REPORTED_DATA_DIR", ""),
		"absolute forge-checkouts data directory as forge-checkouts reports it when mounted elsewhere")
	fs.StringVar(&a.rawSymbolParses, "symbol-parses", env("SYMBOL_PARSES", strconv.Itoa(adapters.DefaultMaxSymbolParses)),
		"maximum files parsed concurrently for symbols")
	fs.StringVar(&a.rawReactorInterval, "reactor-poll-interval", env("REACTOR_POLL_INTERVAL", defaultReactorPollInterval),
		"interval between forge-reactor event polls when reactor-addr is configured")
}

func (a *adapterSettings) validate() error {
	for _, u := range []*upstreamSettings{
		&a.repositories, &a.issues, &a.checkouts, &a.changes, &a.code, &a.actions, &a.reactor,
	} {
		if err := u.validate(); err != nil {
			return err
		}
	}
	var err error
	if a.checkoutRoot, err = resolveCheckoutRoot(a.checkoutsDataDir, a.checkoutsReported); err != nil {
		return err
	}
	if a.symbolParses, err = strconv.Atoi(a.rawSymbolParses); err != nil || a.symbolParses <= 0 {
		return errors.New("invalid symbol-parses")
	}
	if a.reactorPollInterval, err = time.ParseDuration(a.rawReactorInterval); err != nil || a.reactorPollInterval <= 0 {
		return errors.New("invalid reactor-poll-interval")
	}
	return nil
}

func resolveCheckoutRoot(data, reported string) (adapters.CheckoutRoot, error) {
	if data == "" {
		if reported != "" {
			return adapters.CheckoutRoot{}, errors.New("checkouts-reported-data-dir requires checkouts-data-dir")
		}
		return adapters.CheckoutRoot{}, nil
	}
	local, err := filepath.Abs(data)
	if err != nil {
		return adapters.CheckoutRoot{}, errors.New("invalid checkouts-data-dir")
	}
	root := adapters.CheckoutRoot{Local: filepath.Join(local, copiesDir)}
	if reported != "" {
		if !filepath.IsAbs(reported) {
			return adapters.CheckoutRoot{}, errors.New("checkouts-reported-data-dir must be absolute")
		}
		root.Reported = filepath.Join(reported, copiesDir)
	}
	return root, nil
}

type wiredAdapters struct {
	sourceAdapters []syncer.Adapter
	onDemand       api.OnDemandResolver
	reactorConn    upstreamConn
	reactorClient  reactorpb.ReactorServiceClient
	symbolsAdapter *adapters.SymbolsAdapter
	conns          []*grpc.ClientConn
}

func (w *wiredAdapters) close(ctx context.Context) error {
	var firstErr error
	if w.symbolsAdapter != nil {
		if err := w.symbolsAdapter.Close(ctx); err != nil {
			firstErr = err
		}
	}
	for _, conn := range w.conns {
		if conn != nil {
			_ = conn.Close()
		}
	}
	return firstErr
}

func (a adapterSettings) wire(
	ctx context.Context,
	engine *linker.Engine,
	ctxStore contextstore.Store,
) (*wiredAdapters, error) {
	w := &wiredAdapters{}
	onDemandCfg := adapters.OnDemandConfig{Engine: engine}
	cleanupOnErr := func(err error) (*wiredAdapters, error) {
		_ = w.close(ctx)
		return nil, err
	}

	var repoLister adapters.RepoLister
	reposConn, err := a.repositories.connect(ctx)
	if err != nil {
		return cleanupOnErr(err)
	}
	if reposConn.conn != nil {
		w.conns = append(w.conns, reposConn.conn)
		repoAdapter := adapters.NewRepositories(adapters.RepositoriesConfig{
			Client: repositoriespb.NewRepositoriesServiceClient(reposConn.conn),
			Token:  reposConn.token,
		})
		repoLister = repoAdapter
		onDemandCfg.Repos = repoAdapter
		w.sourceAdapters = append(w.sourceAdapters, repoAdapter)
	}

	if err := a.wireIssueAndChangeAdapters(ctx, w, repoLister, &onDemandCfg); err != nil {
		return cleanupOnErr(err)
	}
	if err := a.wireCodeAndActionsAdapters(ctx, w, repoLister, &onDemandCfg); err != nil {
		return cleanupOnErr(err)
	}
	if err := a.wireCheckoutAdapters(ctx, w, ctxStore, &onDemandCfg); err != nil {
		return cleanupOnErr(err)
	}

	reactorConn, err := a.reactor.connect(ctx)
	if err != nil {
		return cleanupOnErr(err)
	}
	if reactorConn.conn != nil {
		w.conns = append(w.conns, reactorConn.conn)
		w.reactorConn = reactorConn
		w.reactorClient = reactorpb.NewReactorServiceClient(reactorConn.conn)
	}

	if hasOnDemandUpstreams(onDemandCfg) {
		w.onDemand = adapters.NewOnDemandResolver(onDemandCfg)
	}
	return w, nil
}

func (a adapterSettings) wireIssueAndChangeAdapters(
	ctx context.Context,
	w *wiredAdapters,
	repos adapters.RepoLister,
	onDemandCfg *adapters.OnDemandConfig,
) error {
	issuesConn, err := a.issues.connect(ctx)
	if err != nil {
		return err
	}
	if issuesConn.conn != nil {
		w.conns = append(w.conns, issuesConn.conn)
		client := issuespb.NewIssuesServiceClient(issuesConn.conn)
		onDemandCfg.Issues = client
		onDemandCfg.IssuesToken = issuesConn.token
		w.sourceAdapters = append(w.sourceAdapters, adapters.NewIssues(adapters.IssuesConfig{
			Client: client,
			Token:  issuesConn.token,
			Repos:  repos,
		}))
	}

	changesConn, err := a.changes.connect(ctx)
	if err != nil {
		return err
	}
	if changesConn.conn != nil {
		w.conns = append(w.conns, changesConn.conn)
		client := changespb.NewChangesServiceClient(changesConn.conn)
		onDemandCfg.Changes = client
		onDemandCfg.ChangesToken = changesConn.token
		w.sourceAdapters = append(w.sourceAdapters, adapters.NewChanges(adapters.ChangesConfig{
			Client: client,
			Token:  changesConn.token,
			Repos:  repos,
		}))
	}
	return nil
}

func (a adapterSettings) wireCodeAndActionsAdapters(
	ctx context.Context,
	w *wiredAdapters,
	repos adapters.RepoLister,
	onDemandCfg *adapters.OnDemandConfig,
) error {
	codeConn, err := a.code.connect(ctx)
	if err != nil {
		return err
	}
	if codeConn.conn != nil {
		w.conns = append(w.conns, codeConn.conn)
		onDemandCfg.Code = codepb.NewCodeServiceClient(codeConn.conn)
		onDemandCfg.CodeToken = codeConn.token
	}

	actionsConn, err := a.actions.connect(ctx)
	if err != nil {
		return err
	}
	if actionsConn.conn != nil {
		w.conns = append(w.conns, actionsConn.conn)
		client := actionspb.NewActionsServiceClient(actionsConn.conn)
		onDemandCfg.Actions = client
		onDemandCfg.ActionsToken = actionsConn.token
		w.sourceAdapters = append(w.sourceAdapters, adapters.NewPipelines(adapters.PipelinesConfig{
			Client: client,
			Token:  actionsConn.token,
			Repos:  repos,
		}))
	}
	return nil
}

func (a adapterSettings) wireCheckoutAdapters(
	ctx context.Context,
	w *wiredAdapters,
	ctxStore contextstore.Store,
	onDemandCfg *adapters.OnDemandConfig,
) error {
	if a.checkoutRoot.Local == "" || a.checkouts.addr == "" {
		return nil
	}
	chkConn, err := a.checkouts.connect(ctx)
	if err != nil {
		return err
	}
	w.conns = append(w.conns, chkConn.conn)
	lister := &adapters.RemoteCheckouts{
		Client: checkoutspb.NewCheckoutsServiceClient(chkConn.conn),
		Token:  chkConn.token,
		Root:   a.checkoutRoot,
	}
	onDemandCfg.Checkouts = lister
	sym := adapters.NewSymbols(adapters.SymbolsConfig{
		Checkouts: lister,
		MaxParses: a.symbolParses,
	})
	w.symbolsAdapter = sym
	w.sourceAdapters = append(w.sourceAdapters,
		adapters.NewCheckouts(adapters.CheckoutsConfig{Checkouts: lister}),
		sym,
		adapters.NewConcepts(adapters.ConceptsConfig{Checkouts: lister, ContextStore: ctxStore}),
		adapters.NewEvidence(adapters.EvidenceConfig{Checkouts: lister}),
	)
	return nil
}

func hasOnDemandUpstreams(cfg adapters.OnDemandConfig) bool {
	return cfg.Code != nil || cfg.Actions != nil || cfg.Issues != nil ||
		cfg.Changes != nil || cfg.Checkouts != nil
}

func (w *wiredAdapters) startReactor(
	ctx context.Context,
	coord *syncer.Coordinator,
	engine *linker.Engine,
	interval time.Duration,
) *adapters.ReactorPoller {
	if w.reactorClient == nil {
		return nil
	}
	handler := adapters.NewReactorHandler(adapters.ReactorConfig{
		Coordinator: coord,
		Engine:      engine,
	})
	poller := adapters.NewReactorPoller(adapters.ReactorPollerConfig{
		Client:       w.reactorClient,
		Token:        w.reactorConn.token,
		Handler:      handler,
		PollInterval: interval,
	})
	poller.Start(ctx)
	return poller
}
