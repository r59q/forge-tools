// Package trigger evaluates failed pipeline events and discovers failed runs
// against blueprint.TriggerConfig using connector-backed forge-repositories
// and forge-actions reads.
//
// Matching and trust checks live here; default-branch lookup stays in
// forge-repositories and pipeline/job/log reads stay in forge-actions. Callers
// supply connector-backed sessions so this package never handles forge
// credentials and never requires a running scheduler.
package trigger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// EventPipelineCompleted is the dotted forge-reactor event type for completed
// pipeline runs, including published events when a forge lacks a native
// forge-reactor webhook.
const EventPipelineCompleted = "forge.pipeline.completed"

const (
	// DefaultMaxLogJobs is the default maximum number of failed jobs whose logs
	// are collected for one matched run.
	DefaultMaxLogJobs = 5
	// DefaultMaxJobLogBytes is the default maximum byte size kept per job log
	// excerpt after sanitization.
	DefaultMaxJobLogBytes = 32 << 10
	// DefaultMaxTotalLogBytes is the default maximum combined byte size across
	// all collected job log excerpts in one trigger result.
	DefaultMaxTotalLogBytes = 128 << 10
	// DefaultDiscoveryMaxPages is the default number of pipeline listing pages
	// inspected during Discover.
	DefaultDiscoveryMaxPages = 1
	// MaxDiscoveryPages is the upper bound on pages inspected during Discover.
	MaxDiscoveryPages = 20
	// DefaultDiscoveryLimit is the default maximum number of matched runs
	// collected during one Discover call.
	DefaultDiscoveryLimit = 10
)

var (
	// ErrInvalid reports malformed evaluator options, trigger configuration or
	// discovery target arguments.
	ErrInvalid = errors.New("trigger: invalid argument")
	// ErrNoMatch reports that a trigger stage request did not verify as a
	// matching event.
	ErrNoMatch = errors.New("trigger: event did not match trigger")
)

// Source pairs a logical forge-connector connection ID with an authenticated
// forgeauth session. Callers obtain sources from forge-connector so trigger
// evaluation never handles forge credentials directly.
type Source struct {
	// ID is the logical forge-connector connection ID.
	ID string
	// Session supplies authenticated forge API requests.
	Session *forgeauth.Session
}

// SourceProvider returns the connector-backed forge sources available for an
// evaluation. Calling it on demand lets added, rotated or revoked connector
// connections take effect immediately.
type SourceProvider func(ctx context.Context) ([]Source, error)

// FromConnector returns a SourceProvider backed by a forge-connector proxy client.
func FromConnector(client *connector.Client) SourceProvider {
	return func(ctx context.Context) ([]Source, error) {
		if client == nil {
			return nil, fmt.Errorf("%w: connector client is nil", ErrInvalid)
		}

		conns, err := client.Connections(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]Source, len(conns))
		for i, c := range conns {
			out[i] = Source{ID: string(c.ID), Session: c.Session}
		}

		return out, nil
	}
}

// StaticSources returns a SourceProvider backed by a fixed set of sources.
func StaticSources(sources ...Source) SourceProvider {
	cloned := slices.Clone(sources)
	return func(context.Context) ([]Source, error) {
		return slices.Clone(cloned), nil
	}
}

// TrustedSource binds an allowed forge-reactor event source ID to trusted
// connection, forge, origin and repository constraints.
type TrustedSource struct {
	// ID matches reactor.Event.Source.
	ID string
	// Connection pins the logical forge-connector connection ID for this source.
	// When set, incoming events must either match Connection or leave
	// reactor.Event.Connection empty.
	Connection string
	// Forge optionally pins the expected forge kind for this source.
	Forge forgeauth.Kind
	// Repository optionally supplies a default repository path when published
	// events leave reactor.Event.Repository empty. When set and an event also
	// sets Repository, they must match case-insensitively.
	Repository string
	// Repositories optionally restricts allowed repositories (exact paths or globs).
	Repositories []string
	// Origins optionally restricts allowed reactor origins (webhook, poll, published).
	Origins []string
}

// Options configures an Evaluator. Zero limits use package defaults.
type Options struct {
	// Sources supplies connector-backed forge sessions. Required.
	Sources SourceProvider
	// TrustedSources optionally restricts incoming reactor events to explicit
	// trusted source bindings. When empty, incoming events must still carry a
	// verifiable Connection that exists in Sources.
	TrustedSources []TrustedSource
	// MaxLogJobs caps how many failed jobs have logs fetched per matched run.
	// Zero uses DefaultMaxLogJobs.
	MaxLogJobs int
	// MaxJobLogBytes caps sanitized inline bytes kept per job log excerpt.
	// Zero uses DefaultMaxJobLogBytes.
	MaxJobLogBytes int
	// MaxTotalLogBytes caps combined sanitized inline bytes across all job log
	// excerpts in one result. Zero uses DefaultMaxTotalLogBytes.
	MaxTotalLogBytes int
}

// PipelineEventData is the documented JSON payload carried in
// reactor.Event.Data for EventPipelineCompleted events.
//
// Only PipelineID is required. Optional fields are never trusted over forge
// data; when present, they are cross-checked against the forge pipeline run
// and mismatches reject the event as unverifiable.
type PipelineEventData struct {
	// PipelineID is the native forge-actions pipeline run ID (positive decimal string).
	PipelineID string `json:"pipeline_id"`
	// Pipeline optionally names the expected pipeline or workflow.
	Pipeline string `json:"pipeline,omitempty"`
	// DefinitionID optionally names the native workflow definition ID or path.
	DefinitionID string `json:"definition_id,omitempty"`
	// Branch optionally names the expected branch or refs/heads/<branch>.
	Branch string `json:"branch,omitempty"`
	// Commit optionally names the expected tested commit SHA.
	Commit string `json:"commit,omitempty"`
	// Phase optionally states the expected lifecycle phase (such as "finished").
	Phase string `json:"phase,omitempty"`
	// Result optionally states the expected pipeline outcome (such as "failure").
	Result string `json:"result,omitempty"`
	// Attempt optionally names the expected 1-based run attempt number.
	Attempt int64 `json:"attempt,omitempty"`
}

// DiscoveryTarget identifies a trusted connector connection and repository to
// inspect for matching completed pipeline runs via forge-actions.
type DiscoveryTarget struct {
	// Connection is the trusted forge-connector connection ID.
	Connection string
	// Repository is the repository path (owner/name or GitLab group/sub/project).
	Repository string
	// MaxPages bounds how many listing pages are scanned. Zero uses
	// DefaultDiscoveryMaxPages; values above MaxDiscoveryPages fail with ErrInvalid.
	MaxPages int
	// Limit bounds how many matching runs are collected. Zero uses DefaultDiscoveryLimit.
	Limit int
}

// MatchReason explains why an event matched or was rejected.
type MatchReason string

// Match and rejection reasons.
const (
	// ReasonMatched means all trusted configuration and forge checks passed.
	ReasonMatched MatchReason = "matched"
	// ReasonEventTypeMismatch means the event type does not match TriggerConfig.Event.
	ReasonEventTypeMismatch MatchReason = "event_type_mismatch"
	// ReasonOriginMismatch means the event origin is not allowed by configuration.
	ReasonOriginMismatch MatchReason = "origin_mismatch"
	// ReasonRepositoryMismatch means the repository does not match filter rules.
	ReasonRepositoryMismatch MatchReason = "repository_mismatch"
	// ReasonBranchMismatch means the verified branch does not match the branch or default-branch filter.
	ReasonBranchMismatch MatchReason = "branch_mismatch"
	// ReasonPipelineMismatch means the verified pipeline does not match TriggerConfig.Filter.Pipelines.
	ReasonPipelineMismatch MatchReason = "pipeline_mismatch"
	// ReasonNotFinished means the verified pipeline run is still queued, running or waiting.
	ReasonNotFinished MatchReason = "not_finished"
	// ReasonResultMismatch means the finished pipeline outcome does not match TriggerConfig.Filter.Results.
	ReasonResultMismatch MatchReason = "result_mismatch"
	// ReasonUnverifiable means identity, source, repository or forge run data was missing or inconsistent.
	ReasonUnverifiable MatchReason = "unverifiable_identity"
)

// EvidenceStatus classifies whether requested trigger evidence was collected
// completely, truncated, missing or not requested.
type EvidenceStatus string

// Evidence collection outcomes.
const (
	// EvidenceComplete means all requested evidence was collected without truncation.
	EvidenceComplete EvidenceStatus = "complete"
	// EvidenceTruncated means evidence was collected but truncated by forge or local bounds.
	EvidenceTruncated EvidenceStatus = "truncated"
	// EvidenceMissing means requested evidence was unavailable, empty or omitted by budget limits.
	EvidenceMissing EvidenceStatus = "missing"
	// EvidenceNotRequested means TriggerCollect did not request this evidence.
	EvidenceNotRequested EvidenceStatus = "not_requested"
)

// JobLogEvidence records the collection outcome for one failed job's log.
type JobLogEvidence struct {
	// JobID is the native job ID.
	JobID string `json:"job_id"`
	// JobName is the sanitized job display name.
	JobName string `json:"job_name"`
	// Status distinguishes complete, truncated and missing job log data.
	Status EvidenceStatus `json:"status"`
	// Reason explains truncation or unavailability (for example "not_found",
	// "expired", "unsupported", "empty", "truncated_upstream" or "truncated_to_limit").
	Reason string `json:"reason,omitempty"`
	// Excerpt holds the sanitized, bounded untrusted log excerpt when available.
	Excerpt string `json:"excerpt,omitempty"`
	// ByteLength is the byte length of Excerpt.
	ByteLength int `json:"byte_length,omitempty"`
	// Truncated reports whether log content was truncated upstream or locally.
	Truncated bool `json:"truncated,omitempty"`
	// Untrusted marks log text as untrusted external data.
	Untrusted bool `json:"untrusted"`
	// WebURL is the sanitized forge page for the job, if available.
	WebURL string `json:"web_url,omitempty"`
}

// EvidenceReport summarizes collected, truncated and missing evidence for a
// matched pipeline run.
type EvidenceReport struct {
	// JobsStatus reports whether the jobs overview was complete, missing or not requested.
	JobsStatus EvidenceStatus `json:"jobs_status"`
	// JobsCount is the number of jobs returned in the overview.
	JobsCount int `json:"jobs_count"`
	// LogsStatus reports the aggregate status of failed job log collection.
	LogsStatus EvidenceStatus `json:"logs_status"`
	// JobLogs holds per-job collection results for failed jobs.
	JobLogs []JobLogEvidence `json:"job_logs,omitempty"`
	// MissingReasons lists concise reasons for any missing jobs or logs.
	MissingReasons []string `json:"missing_reasons,omitempty"`
}

// Identity preserves the verified event and forge run identity for downstream
// inspection and redelivery deduplication.
type Identity struct {
	// EventID is the stable event ID preserved from reactor.Event.ID or
	// deterministically derived during forge-actions discovery.
	EventID string `json:"event_id"`
	// Source is the reactor event source ID, if any.
	Source string `json:"source,omitempty"`
	// Connection is the verified forge-connector connection ID.
	Connection string `json:"connection"`
	// Repository is the canonical repository path verified via forge-repositories.
	Repository string `json:"repository"`
	// Branch is the verified branch name from forge-actions.
	Branch string `json:"branch"`
	// Commit is the verified tested commit SHA from forge-actions.
	Commit string `json:"commit"`
	// PipelineID is the native forge-actions pipeline run ID.
	PipelineID string `json:"pipeline_id"`
	// PipelineName is the verified pipeline or workflow name.
	PipelineName string `json:"pipeline_name,omitempty"`
	// DefinitionID is the native workflow definition ID or path, when available.
	DefinitionID string `json:"definition_id,omitempty"`
	// Attempt is the native run attempt number, when reported by the forge.
	Attempt int64 `json:"attempt,omitempty"`
	// DeliveryKey is the stable deduplication key preserved across redeliveries.
	DeliveryKey string `json:"delivery_key"`
}

// Result is the outcome of evaluating one event or discovered pipeline run.
// When Matched is false, Context is nil and no job logs were requested.
type Result struct {
	// Matched reports whether all trusted configuration and forge checks passed.
	Matched bool `json:"matched"`
	// Reason explains the match or rejection outcome.
	Reason MatchReason `json:"reason"`
	// Detail gives a short diagnostic message for nonmatches.
	Detail string `json:"detail,omitempty"`
	// Identity preserves verified event and run identity when Matched is true.
	Identity Identity `json:"identity,omitzero"`
	// Context carries the normalized stage.TriggerContext ready for downstream
	// stages or runner.Deliver when Matched is true.
	Context *stage.TriggerContext `json:"context,omitempty"`
	// Evidence distinguishes complete, truncated and missing jobs and logs.
	Evidence EvidenceReport `json:"evidence,omitzero"`
}

func nonMatch(reason MatchReason, detail string) Result {
	return Result{
		Matched: false,
		Reason:  reason,
		Detail:  strings.TrimSpace(detail),
	}
}
