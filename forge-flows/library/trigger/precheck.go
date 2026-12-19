package trigger

import (
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/glob"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

type trustedBinding struct {
	connection    string
	repository    string
	expectedForge forgeauth.Kind
	allowedRepos  []string
}

func (e *Evaluator) precheckReactorEvent(cfg blueprint.TriggerConfig, event reactor.Event) (eventCandidate, *Result) {
	if event.Type != cfg.Event {
		r := nonMatch(ReasonEventTypeMismatch, fmt.Sprintf("event type %q does not match %q", event.Type, cfg.Event))
		return eventCandidate{}, &r
	}
	if !isTrimmedPrintable(event.ID) {
		r := nonMatch(ReasonUnverifiable, "event id is required")
		return eventCandidate{}, &r
	}
	if !isKnownOrigin(string(event.Origin)) {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("unknown event origin %q", event.Origin))
		return eventCandidate{}, &r
	}
	if !matchExact(cfg.Filter.Origins, string(event.Origin)) {
		r := nonMatch(ReasonOriginMismatch, fmt.Sprintf("origin %q is not allowed", event.Origin))
		return eventCandidate{}, &r
	}

	binding, reject := e.applyTrustedSource(event)
	if reject != nil {
		return eventCandidate{}, reject
	}

	data, err := parsePipelineEventData(event.Data)
	if err != nil {
		r := nonMatch(ReasonUnverifiable, err.Error())
		return eventCandidate{}, &r
	}

	cand := eventCandidate{
		eventID:       event.ID,
		eventType:     event.Type,
		origin:        string(event.Origin),
		sourceID:      event.Source,
		connection:    binding.connection,
		expectedForge: binding.expectedForge,
		eventForge:    event.Forge,
		repository:    binding.repository,
		allowedRepos:  binding.allowedRepos,
		subject:       event.Subject,
		occurredAt:    event.OccurredAt,
		data:          data,
	}

	if reject := precheckCandidateFilters(cfg, cand); reject != nil {
		return eventCandidate{}, reject
	}

	return cand, nil
}

func (e *Evaluator) applyTrustedSource(event reactor.Event) (trustedBinding, *Result) {
	binding := trustedBinding{
		connection: event.Connection,
		repository: event.Repository,
	}

	if len(e.trustedSources) > 0 {
		ts, ok := e.trustedSources[event.Source]
		if !ok {
			r := nonMatch(ReasonUnverifiable, fmt.Sprintf("untrusted event source %q", event.Source))
			return trustedBinding{}, &r
		}
		var reject *Result
		binding, reject = bindTrustedSource(ts, event)
		if reject != nil {
			return trustedBinding{}, reject
		}
	}

	if !isTrimmedPrintable(binding.connection) {
		r := nonMatch(ReasonUnverifiable, "connection id is required")
		return trustedBinding{}, &r
	}
	cleanRepo, ok := forgerest.CleanPath(binding.repository)
	if !ok {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("invalid repository path %q", binding.repository))
		return trustedBinding{}, &r
	}
	binding.repository = cleanRepo

	return binding, nil
}

func bindTrustedSource(ts TrustedSource, event reactor.Event) (trustedBinding, *Result) {
	if len(ts.Origins) > 0 && !matchExact(ts.Origins, string(event.Origin)) {
		r := nonMatch(ReasonOriginMismatch, fmt.Sprintf("origin %q is not permitted for source %q", event.Origin, ts.ID))
		return trustedBinding{}, &r
	}

	connID, ok := resolvePinnedExact(event.Connection, ts.Connection)
	if !ok {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("event connection %q conflicts with trusted source %q", event.Connection, ts.ID))
		return trustedBinding{}, &r
	}

	if ts.Forge != "" && event.Forge != "" && event.Forge != ts.Forge {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("event forge %q conflicts with trusted source %q", event.Forge, ts.ID))
		return trustedBinding{}, &r
	}

	repoPath, ok := resolvePinnedRepo(event.Repository, ts.Repository)
	if !ok {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("event repository %q conflicts with trusted source %q", event.Repository, ts.ID))
		return trustedBinding{}, &r
	}

	return trustedBinding{
		connection:    connID,
		repository:    repoPath,
		expectedForge: ts.Forge,
		allowedRepos:  ts.Repositories,
	}, nil
}

func resolvePinnedExact(actual, pinned string) (string, bool) {
	if pinned == "" {
		return actual, true
	}
	if actual != "" && actual != pinned {
		return "", false
	}

	return pinned, true
}

func resolvePinnedRepo(actual, pinned string) (string, bool) {
	if pinned == "" {
		return actual, true
	}
	if actual != "" && !strings.EqualFold(actual, pinned) {
		return "", false
	}

	return pinned, true
}

func precheckStageEvent(req stage.TriggerRequest) (eventCandidate, *Result) {
	ev := req.Event
	if ev.EventType != req.Config.Event {
		r := nonMatch(ReasonEventTypeMismatch, fmt.Sprintf("event type %q does not match %q", ev.EventType, req.Config.Event))
		return eventCandidate{}, &r
	}
	if !isTrimmedPrintable(ev.EventID) {
		r := nonMatch(ReasonUnverifiable, "event id is required")
		return eventCandidate{}, &r
	}
	if ev.Origin != "" && !isKnownOrigin(ev.Origin) {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("unknown event origin %q", ev.Origin))
		return eventCandidate{}, &r
	}
	if !matchExact(req.Config.Filter.Origins, ev.Origin) {
		r := nonMatch(ReasonOriginMismatch, fmt.Sprintf("origin %q is not allowed", ev.Origin))
		return eventCandidate{}, &r
	}
	if !isTrimmedPrintable(ev.Connection) {
		r := nonMatch(ReasonUnverifiable, "connection id is required")
		return eventCandidate{}, &r
	}
	cleanRepo, ok := forgerest.CleanPath(ev.Repository)
	if !ok {
		r := nonMatch(ReasonUnverifiable, fmt.Sprintf("invalid repository path %q", ev.Repository))
		return eventCandidate{}, &r
	}
	if ev.Pipeline == nil || !validPositiveID(ev.Pipeline.ID) {
		r := nonMatch(ReasonUnverifiable, "valid pipeline id is required")
		return eventCandidate{}, &r
	}

	cand := eventCandidate{
		eventID:    ev.EventID,
		eventType:  ev.EventType,
		origin:     ev.Origin,
		connection: ev.Connection,
		repository: cleanRepo,
		subject:    ev.Subject,
		occurredAt: ev.OccurredAt,
		nodeID:     req.NodeID,
		data: PipelineEventData{
			PipelineID: ev.Pipeline.ID,
			Pipeline:   ev.Pipeline.Name,
			Branch:     ev.Branch,
			Commit:     ev.Commit,
			Phase:      ev.Pipeline.Phase,
			Result:     ev.Pipeline.Result,
		},
	}

	if reject := precheckCandidateFilters(req.Config, cand); reject != nil {
		return eventCandidate{}, reject
	}

	return cand, nil
}

func precheckCandidateFilters(cfg blueprint.TriggerConfig, cand eventCandidate) *Result {
	if !glob.MatchAny(cand.allowedRepos, cand.repository, true) {
		r := nonMatch(ReasonRepositoryMismatch, fmt.Sprintf("repository %q is not permitted by trusted source", cand.repository))
		return &r
	}
	if !glob.MatchAny(cfg.Filter.Repositories, cand.repository, true) {
		r := nonMatch(ReasonRepositoryMismatch, fmt.Sprintf("repository %q does not match filter", cand.repository))
		return &r
	}
	if cand.data.Phase != "" && cand.data.Phase != phaseFinished {
		r := nonMatch(ReasonNotFinished, fmt.Sprintf("event reports pipeline phase %q", cand.data.Phase))
		return &r
	}
	if cand.data.Result != "" && !matchExact(cfg.Filter.Results, cand.data.Result) {
		r := nonMatch(ReasonResultMismatch, fmt.Sprintf("event reports pipeline result %q", cand.data.Result))
		return &r
	}
	if cand.data.Branch != "" {
		b, ok := normalizeBranchRef(cand.data.Branch)
		if !ok {
			r := nonMatch(ReasonUnverifiable, fmt.Sprintf("event branch %q is not a branch ref", cand.data.Branch))
			return &r
		}
		if !cfg.Filter.DefaultBranchOnly && !glob.MatchAny(cfg.Filter.Branches, b, false) {
			r := nonMatch(ReasonBranchMismatch, fmt.Sprintf("event branch %q does not match filter", b))
			return &r
		}
	}

	return nil
}
