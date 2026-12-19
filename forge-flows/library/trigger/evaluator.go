package trigger

import (
	"context"
	"fmt"
	"time"

	"github.com/r59q/forge-tools/forge-actions/library/actions"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/glob"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
	"github.com/r59q/forge-tools/forge-repositories/library/repositories"
)

// Evaluator matches incoming pipeline events and discovers failed pipeline runs
// against blueprint.TriggerConfig using connector-backed forge-repositories
// and forge-actions clients.
//
// Evaluator is immutable after construction and safe for concurrent use when
// its SourceProvider is concurrency-safe.
type Evaluator struct {
	sources        SourceProvider
	trustedSources map[string]TrustedSource
	limits         logLimits
}

var _ stage.TriggerStage = (*Evaluator)(nil)

// New validates opts and returns an Evaluator.
func New(opts Options) (*Evaluator, error) {
	if opts.Sources == nil {
		return nil, fmt.Errorf("%w: source provider is required", ErrInvalid)
	}
	if opts.MaxLogJobs < 0 || opts.MaxJobLogBytes < 0 || opts.MaxTotalLogBytes < 0 {
		return nil, fmt.Errorf("%w: log limits must not be negative", ErrInvalid)
	}

	trusted, err := validateTrustedSources(opts.TrustedSources)
	if err != nil {
		return nil, err
	}

	limits := logLimits{
		maxJobs:       defaultInt(opts.MaxLogJobs, DefaultMaxLogJobs),
		maxJobBytes:   defaultInt(opts.MaxJobLogBytes, DefaultMaxJobLogBytes),
		maxTotalBytes: defaultInt(opts.MaxTotalLogBytes, DefaultMaxTotalLogBytes),
	}

	return &Evaluator{
		sources:        opts.Sources,
		trustedSources: trusted,
		limits:         limits,
	}, nil
}

type eventCandidate struct {
	eventID       string
	eventType     string
	origin        string
	sourceID      string
	connection    string
	expectedForge forgeauth.Kind
	eventForge    forgeauth.Kind
	repository    string
	allowedRepos  []string
	subject       string
	occurredAt    time.Time
	data          PipelineEventData
	nodeID        string
}

// Evaluate checks one forge-reactor event against cfg using trusted
// configuration, forge-repositories default-branch lookup and forge-actions
// pipeline verification.
//
// Nonmatches and unverifiable events return (Result{Matched: false}, nil)
// without requesting job logs. Configuration errors wrap ErrInvalid, and
// connector/forge failures are returned as errors.
func (e *Evaluator) Evaluate(
	ctx context.Context,
	cfg blueprint.TriggerConfig,
	event reactor.Event,
) (Result, error) {
	if err := validateTriggerConfig(cfg); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	cand, reject := e.precheckReactorEvent(cfg, event)
	if reject != nil {
		return *reject, nil
	}

	return e.evaluateCandidate(ctx, cfg, cand)
}

// Resolve implements stage.TriggerStage by verifying req.Event against
// req.Config and authoritative forge data before collecting jobs and logs.
// Nonmatches return an error wrapping ErrNoMatch without requesting logs.
func (e *Evaluator) Resolve(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	if err := validateTriggerConfig(req.Config); err != nil {
		return stage.TriggerContext{}, err
	}
	if err := ctx.Err(); err != nil {
		return stage.TriggerContext{}, err
	}

	cand, reject := precheckStageEvent(req)
	if reject != nil {
		return stage.TriggerContext{}, fmt.Errorf("%w: %s: %s", ErrNoMatch, reject.Reason, reject.Detail)
	}

	res, err := e.evaluateCandidate(ctx, req.Config, cand)
	if err != nil {
		return stage.TriggerContext{}, err
	}
	if !res.Matched {
		return stage.TriggerContext{}, fmt.Errorf("%w: %s: %s", ErrNoMatch, res.Reason, res.Detail)
	}

	return *res.Context, nil
}

func (e *Evaluator) evaluateCandidate(
	ctx context.Context,
	cfg blueprint.TriggerConfig,
	cand eventCandidate,
) (Result, error) {
	src, found, err := e.findSource(ctx, cand.connection)
	if err != nil {
		return Result{}, err
	}
	if !found {
		return nonMatch(ReasonUnverifiable, fmt.Sprintf("connection %q is not available in connector scope", cand.connection)), nil
	}
	if cand.expectedForge != "" && src.Session.Kind != cand.expectedForge {
		return nonMatch(ReasonUnverifiable, fmt.Sprintf("connector kind %q does not match trusted forge %q",
			src.Session.Kind, cand.expectedForge)), nil
	}
	if cand.eventForge != "" && src.Session.Kind != cand.eventForge {
		return nonMatch(ReasonUnverifiable, fmt.Sprintf("event forge %q does not match connector kind %q",
			cand.eventForge, src.Session.Kind)), nil
	}

	repoClient, actClient, supportsDefs, err := newClients(src)
	if err != nil {
		return Result{}, err
	}

	repo, err := repoClient.Get(ctx, repositories.Ref{Source: src.ID, Path: cand.repository})
	if err != nil {
		return Result{}, fmt.Errorf("trigger: lookup repository %q: %w", cand.repository, err)
	}
	if !glob.MatchAny(cand.allowedRepos, repo.Path, true) || !glob.MatchAny(cfg.Filter.Repositories, repo.Path, true) {
		return nonMatch(ReasonRepositoryMismatch, fmt.Sprintf("canonical repository %q does not match filter", repo.Path)), nil
	}

	repoRef := actions.RepositoryRef{Source: src.ID, Repository: repo.Path}
	p, err := actClient.GetPipeline(ctx, actions.Ref{RepositoryRef: repoRef, ID: cand.data.PipelineID})
	if err != nil {
		return Result{}, fmt.Errorf("trigger: lookup pipeline %s: %w", cand.data.PipelineID, err)
	}

	return e.verifyAndCollect(ctx, cfg, actClient, repoRef, repo, p, cand, supportsDefs)
}

func (e *Evaluator) verifyAndCollect(
	ctx context.Context,
	cfg blueprint.TriggerConfig,
	actClient *actions.Client,
	repoRef actions.RepositoryRef,
	repo repositories.Repository,
	p actions.Pipeline,
	cand eventCandidate,
	supportsDefs bool,
) (Result, error) {
	if p.ID == "" || !isTrimmedPrintable(p.Commit) {
		return nonMatch(ReasonUnverifiable, "forge pipeline is missing verified id or tested commit"), nil
	}

	branch, ok := normalizeBranchRef(p.Branch)
	if !ok {
		return nonMatch(ReasonUnverifiable, fmt.Sprintf("forge pipeline ref %q is not a branch", p.Branch)), nil
	}

	defCache := &definitionLookup{}
	if cand.data.PipelineID != "" {
		mismatch, err := verifyEventClaims(ctx, actClient, repoRef, cand.data, cand.subject, p, branch, supportsDefs, defCache)
		if err != nil {
			return Result{}, fmt.Errorf("trigger: verify event claims: %w", err)
		}
		if mismatch != "" {
			return nonMatch(ReasonUnverifiable, mismatch), nil
		}
	}

	if reject := verifyPipelineStatusAndBranch(cfg.Filter, repo.DefaultBranch, p, branch); reject != nil {
		return *reject, nil
	}

	matchedName, matched, err := matchPipeline(ctx, actClient, repoRef, p, cfg.Filter.Pipelines, supportsDefs, defCache)
	if err != nil {
		return Result{}, fmt.Errorf("trigger: match pipeline %s: %w", p.ID, err)
	}
	if !matched {
		return nonMatch(ReasonPipelineMismatch, fmt.Sprintf("pipeline %q does not match configured pipelines",
			firstNonEmpty(p.Name, p.DefinitionID, p.ID))), nil
	}

	jobs, evidence, report, err := collectEvidence(ctx, actClient, repoRef, p, cfg.Collect, cand.nodeID, e.limits)
	if err != nil {
		return Result{}, err
	}

	return buildMatchedResult(cand, repo, p, branch, matchedName, jobs, evidence, report), nil
}

func verifyPipelineStatusAndBranch(
	filter blueprint.EventFilter,
	defaultBranch string,
	p actions.Pipeline,
	branch string,
) *Result {
	if p.Status.Phase != phaseFinished {
		r := nonMatch(ReasonNotFinished, fmt.Sprintf("pipeline %s is in phase %q", p.ID, p.Status.Phase))
		return &r
	}
	if p.Status.Result == "" || p.Status.Result == resultUnknown {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("pipeline %s finished with unverifiable result %q", p.ID, p.Status.Result))
		return &r
	}
	if !matchExact(filter.Results, p.Status.Result) {
		r := nonMatch(ReasonResultMismatch, fmt.Sprintf("pipeline %s finished with result %q", p.ID, p.Status.Result))
		return &r
	}

	isDefault := defaultBranch != "" && branch == defaultBranch
	if filter.DefaultBranchOnly && !isDefault {
		r := nonMatch(ReasonBranchMismatch, fmt.Sprintf("branch %q is not default branch %q", branch, defaultBranch))
		return &r
	}
	if !filter.DefaultBranchOnly && !glob.MatchAny(filter.Branches, branch, false) {
		r := nonMatch(ReasonBranchMismatch, fmt.Sprintf("branch %q does not match configured branches", branch))
		return &r
	}

	return nil
}

func buildMatchedResult(
	cand eventCandidate,
	repo repositories.Repository,
	p actions.Pipeline,
	branch string,
	matchedName string,
	jobs []stage.JobSummary,
	evidence []stage.Evidence,
	report EvidenceReport,
) Result {
	isDefault := repo.DefaultBranch != "" && branch == repo.DefaultBranch
	subject := cand.subject
	if subject == "" {
		subject = refsHeads + branch
	}

	occurredAt := cand.occurredAt
	if occurredAt.IsZero() {
		occurredAt = firstNonZeroTime(p.FinishedAt, p.UpdatedAt, p.CreatedAt)
	}

	pipelineName := sanitizeSingleLine(firstNonEmpty(matchedName, p.Name, p.DefinitionID))
	triggerCtx := &stage.TriggerContext{
		EventID:       cand.eventID,
		EventType:     cand.eventType,
		Origin:        cand.origin,
		Connection:    cand.connection,
		Repository:    repo.Path,
		Branch:        branch,
		DefaultBranch: isDefault,
		Commit:        p.Commit,
		Subject:       subject,
		OccurredAt:    occurredAt,
		Pipeline: &stage.PipelineContext{
			ID:     p.ID,
			Name:   pipelineName,
			Phase:  p.Status.Phase,
			Result: p.Status.Result,
			WebURL: sanitizeWebURL(p.WebURL),
			Jobs:   jobs,
		},
		Evidence: evidence,
	}

	return Result{
		Matched: true,
		Reason:  ReasonMatched,
		Identity: Identity{
			EventID:      cand.eventID,
			Source:       cand.sourceID,
			Connection:   cand.connection,
			Repository:   repo.Path,
			Branch:       branch,
			Commit:       p.Commit,
			PipelineID:   p.ID,
			PipelineName: pipelineName,
			DefinitionID: p.DefinitionID,
			Attempt:      p.Attempt,
			DeliveryKey:  cand.eventID,
		},
		Context:  triggerCtx,
		Evidence: report,
	}
}

func (e *Evaluator) findSource(ctx context.Context, connID string) (Source, bool, error) {
	sources, err := e.sources(ctx)
	if err != nil {
		return Source{}, false, fmt.Errorf("trigger: load connector sources: %w", err)
	}

	for _, s := range sources {
		if s.ID == connID {
			if s.Session == nil || s.Session.Client == nil {
				return Source{}, false, fmt.Errorf("%w: source %q has no open session", ErrInvalid, connID)
			}
			return s, true, nil
		}
	}

	return Source{}, false, nil
}

func newClients(src Source) (*repositories.Client, *actions.Client, bool, error) {
	repoClient, err := repositories.New(repositories.Source{ID: src.ID, Session: src.Session})
	if err != nil {
		return nil, nil, false, fmt.Errorf("trigger: create repositories client: %w", err)
	}

	actClient, err := actions.New(actions.Source{ID: src.ID, Session: src.Session})
	if err != nil {
		return nil, nil, false, fmt.Errorf("trigger: create actions client: %w", err)
	}

	supportsDefs := false
	for _, info := range actClient.Sources() {
		if info.ID == src.ID {
			supportsDefs = info.Capabilities.Definitions
			break
		}
	}

	return repoClient, actClient, supportsDefs, nil
}

func defaultInt(v, fallback int) int {
	if v == 0 {
		return fallback
	}

	return v
}

func firstNonZeroTime(times ...time.Time) time.Time {
	for _, t := range times {
		if !t.IsZero() {
			return t.UTC()
		}
	}

	return time.Time{}
}
