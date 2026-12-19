package trigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/r59q/forge-tools/forge-actions/library/actions"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/internal/glob"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

const (
	phaseFinished = "finished"
	resultFailure = "failure"
	resultUnknown = "unknown"
	refsHeads     = "refs/heads/"
	refsPrefix    = "refs/"
	maxTitleLen   = 200
)

func validateTriggerConfig(cfg blueprint.TriggerConfig) error {
	if !reactor.ValidType(cfg.Event) {
		return fmt.Errorf("%w: invalid trigger event type %q", ErrInvalid, cfg.Event)
	}

	f := cfg.Filter
	if f.DefaultBranchOnly && len(f.Branches) > 0 {
		return fmt.Errorf("%w: filter.branches cannot be combined with filter.default_branch_only", ErrInvalid)
	}
	if err := validateGlobList("repositories", f.Repositories); err != nil {
		return err
	}
	if err := validateGlobList("branches", f.Branches); err != nil {
		return err
	}
	for i, name := range f.Pipelines {
		if !isTrimmedPrintable(name) {
			return fmt.Errorf("%w: filter.pipelines[%d] must be non-empty trimmed printable text", ErrInvalid, i)
		}
	}
	for i, res := range f.Results {
		if !isKnownResult(res) {
			return fmt.Errorf("%w: filter.results[%d] unknown pipeline result %q", ErrInvalid, i, res)
		}
	}
	for i, origin := range f.Origins {
		if !isKnownOrigin(origin) {
			return fmt.Errorf("%w: filter.origins[%d] unknown event origin %q", ErrInvalid, i, origin)
		}
	}

	return nil
}

func validateGlobList(field string, patterns []string) error {
	for i, pat := range patterns {
		if !isTrimmedPrintable(pat) {
			return fmt.Errorf("%w: filter.%s[%d] must be non-empty trimmed printable text", ErrInvalid, field, i)
		}
		if err := glob.Validate(pat); err != nil {
			return fmt.Errorf("%w: filter.%s[%d] invalid glob %q: %w", ErrInvalid, field, i, pat, err)
		}
	}

	return nil
}

func validateTrustedSources(sources []TrustedSource) (map[string]TrustedSource, error) {
	if len(sources) == 0 {
		return nil, nil
	}

	out := make(map[string]TrustedSource, len(sources))
	for i, ts := range sources {
		if err := validateTrustedSource(ts, i); err != nil {
			return nil, err
		}
		if _, dup := out[ts.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate trusted source %q", ErrInvalid, ts.ID)
		}

		out[ts.ID] = TrustedSource{
			ID:           ts.ID,
			Connection:   ts.Connection,
			Forge:        ts.Forge,
			Repository:   ts.Repository,
			Repositories: slices.Clone(ts.Repositories),
			Origins:      slices.Clone(ts.Origins),
		}
	}

	return out, nil
}

func validateTrustedSource(ts TrustedSource, idx int) error {
	if !isTrimmedPrintable(ts.ID) {
		return fmt.Errorf("%w: trusted_sources[%d].id is required", ErrInvalid, idx)
	}
	if ts.Connection != "" && !isTrimmedPrintable(ts.Connection) {
		return fmt.Errorf("%w: trusted_sources[%d].connection must be trimmed printable text", ErrInvalid, idx)
	}
	if ts.Forge != "" && !isKnownForge(ts.Forge) {
		return fmt.Errorf("%w: trusted_sources[%d].forge %q is unsupported", ErrInvalid, idx, ts.Forge)
	}
	if ts.Repository != "" {
		if _, ok := forgerest.CleanPath(ts.Repository); !ok {
			return fmt.Errorf("%w: trusted_sources[%d].repository %q is invalid", ErrInvalid, idx, ts.Repository)
		}
	}
	if err := validateGlobList("trusted_source.repositories", ts.Repositories); err != nil {
		return err
	}
	for _, origin := range ts.Origins {
		if !isKnownOrigin(origin) {
			return fmt.Errorf("%w: trusted_sources[%d].origins unknown origin %q", ErrInvalid, idx, origin)
		}
	}

	return nil
}

func parsePipelineEventData(raw json.RawMessage) (PipelineEventData, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed[0] != '{' {
		return PipelineEventData{}, fmt.Errorf("event data must be a JSON object")
	}

	var data PipelineEventData
	if err := json.Unmarshal(raw, &data); err != nil {
		return PipelineEventData{}, fmt.Errorf("invalid event data JSON")
	}
	if !validPositiveID(data.PipelineID) {
		return PipelineEventData{}, fmt.Errorf("pipeline_id must be a positive decimal ID")
	}
	if data.Attempt < 0 {
		return PipelineEventData{}, fmt.Errorf("attempt must not be negative")
	}
	for _, field := range []string{data.Pipeline, data.DefinitionID, data.Branch, data.Commit, data.Phase, data.Result} {
		if field != "" && !isTrimmedPrintable(field) {
			return PipelineEventData{}, fmt.Errorf("event data fields must be trimmed printable text")
		}
	}

	return data, nil
}

func validPositiveID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func normalizeBranchRef(raw string) (string, bool) {
	if !isTrimmedPrintable(raw) {
		return "", false
	}
	if strings.HasPrefix(raw, refsHeads) {
		branch := strings.TrimPrefix(raw, refsHeads)
		return branch, branch != "" && !strings.HasPrefix(branch, "/")
	}
	if strings.HasPrefix(raw, refsPrefix) {
		return "", false
	}

	return raw, true
}

func matchExact(allowed []string, value string) bool {
	if len(allowed) == 0 {
		return true
	}
	if value == "" {
		return false
	}

	return slices.Contains(allowed, value)
}

type definitionLookup struct {
	loaded bool
	found  bool
	def    actions.Definition
}

func resolvePipelineDefinition(
	ctx context.Context,
	actClient *actions.Client,
	repoRef actions.RepositoryRef,
	definitionID string,
	supportsDefinitions bool,
	cache *definitionLookup,
) (actions.Definition, bool, error) {
	if cache.loaded {
		return cache.def, cache.found, nil
	}

	cache.loaded = true
	if definitionID == "" || !supportsDefinitions {
		return actions.Definition{}, false, nil
	}

	defs, err := actClient.ListDefinitions(ctx, repoRef)
	if err != nil {
		if errors.Is(err, actions.ErrUnsupported) {
			return actions.Definition{}, false, nil
		}
		return actions.Definition{}, false, err
	}

	for _, d := range defs {
		if d.ID == definitionID {
			cache.def = d
			cache.found = true
			return d, true, nil
		}
	}

	return actions.Definition{}, false, nil
}

func matchPipeline(
	ctx context.Context,
	actClient *actions.Client,
	repoRef actions.RepositoryRef,
	p actions.Pipeline,
	allowed []string,
	supportsDefinitions bool,
	cache *definitionLookup,
) (string, bool, error) {
	if len(allowed) == 0 {
		return firstNonEmpty(p.Name, p.DefinitionID), true, nil
	}
	if p.Name != "" && slices.Contains(allowed, p.Name) {
		return p.Name, true, nil
	}
	if p.DefinitionID != "" && slices.Contains(allowed, p.DefinitionID) {
		return p.DefinitionID, true, nil
	}

	def, found, err := resolvePipelineDefinition(ctx, actClient, repoRef, p.DefinitionID, supportsDefinitions, cache)
	if err != nil || !found {
		return "", false, err
	}

	for _, candidate := range []string{def.Name, def.Path, def.ID} {
		if candidate != "" && slices.Contains(allowed, candidate) {
			return candidate, true, nil
		}
	}

	return "", false, nil
}

func verifyEventClaims(
	ctx context.Context,
	actClient *actions.Client,
	repoRef actions.RepositoryRef,
	data PipelineEventData,
	subject string,
	p actions.Pipeline,
	branch string,
	supportsDefinitions bool,
	cache *definitionLookup,
) (string, error) {
	if msg := verifyDirectClaims(data, subject, p, branch); msg != "" {
		return msg, nil
	}
	if data.Pipeline == "" {
		return "", nil
	}
	if data.Pipeline == p.Name || data.Pipeline == p.DefinitionID {
		return "", nil
	}

	def, found, err := resolvePipelineDefinition(ctx, actClient, repoRef, p.DefinitionID, supportsDefinitions, cache)
	if err != nil {
		return "", err
	}
	if found && (data.Pipeline == def.Name || data.Pipeline == def.Path || data.Pipeline == def.ID) {
		return "", nil
	}

	return fmt.Sprintf("event pipeline %q does not match forge run", data.Pipeline), nil
}

func verifyDirectClaims(data PipelineEventData, subject string, p actions.Pipeline, branch string) string {
	if data.Commit != "" && data.Commit != p.Commit {
		return fmt.Sprintf("event commit %q does not match forge commit %q", data.Commit, p.Commit)
	}
	if data.Branch != "" {
		claimedBranch, ok := normalizeBranchRef(data.Branch)
		if !ok || claimedBranch != branch {
			return fmt.Sprintf("event branch %q does not match forge branch %q", data.Branch, branch)
		}
	}
	if data.Attempt > 0 && p.Attempt > 0 && data.Attempt != p.Attempt {
		return fmt.Sprintf("event attempt %d does not match forge attempt %d", data.Attempt, p.Attempt)
	}
	if data.DefinitionID != "" && p.DefinitionID != "" && data.DefinitionID != p.DefinitionID {
		return fmt.Sprintf("event definition_id %q does not match forge definition %q", data.DefinitionID, p.DefinitionID)
	}
	if data.Phase != "" && data.Phase != p.Status.Phase {
		return fmt.Sprintf("event phase %q does not match forge phase %q", data.Phase, p.Status.Phase)
	}
	if data.Result != "" && data.Result != p.Status.Result {
		return fmt.Sprintf("event result %q does not match forge result %q", data.Result, p.Status.Result)
	}

	return verifySubjectClaim(subject, p.ID, branch)
}

func verifySubjectClaim(subject, pipelineID, branch string) string {
	if subject == "" {
		return ""
	}
	if strings.HasPrefix(subject, refsHeads) {
		if strings.TrimPrefix(subject, refsHeads) != branch {
			return fmt.Sprintf("event subject %q does not match forge branch %q", subject, branch)
		}
		return ""
	}
	if strings.HasPrefix(subject, refsPrefix) {
		return fmt.Sprintf("event subject %q is not a branch ref", subject)
	}
	if strings.HasPrefix(subject, "pipelines/") {
		if strings.TrimPrefix(subject, "pipelines/") != pipelineID {
			return fmt.Sprintf("event subject %q does not match pipeline %q", subject, pipelineID)
		}
	}

	return ""
}

func discoveryEventID(connection, repository, pipelineID string, attempt int64) string {
	base := fmt.Sprintf("forge-actions:%s:%s:pipeline:%s", connection, strings.ToLower(repository), pipelineID)
	if attempt > 0 {
		return fmt.Sprintf("%s:attempt:%d", base, attempt)
	}

	return base
}

func sanitizeWebURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}

	u.User = nil
	return u.String()
}

func sanitizeSingleLine(s string) string {
	cleaned := sanitizeLogText(s)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if len(cleaned) <= maxTitleLen {
		return cleaned
	}

	out, _ := boundHeadUTF8(cleaned, maxTitleLen)
	return out
}

func isTrimmedPrintable(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}

	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func isKnownResult(r string) bool {
	switch r {
	case "success", resultFailure, "cancelled", "skipped", "neutral":
		return true
	default:
		return false
	}
}

func isKnownOrigin(o string) bool {
	switch o {
	case string(reactor.OriginWebhook), string(reactor.OriginPoll), string(reactor.OriginPublished):
		return true
	default:
		return false
	}
}

func isKnownForge(k forgeauth.Kind) bool {
	switch k {
	case forgeauth.GitHub, forgeauth.GitLab, forgeauth.Forgejo:
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}
