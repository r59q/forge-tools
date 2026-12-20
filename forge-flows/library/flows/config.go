// Package flows provides the runnable Go entry point for forge-flows, wiring
// blueprint loading, the runner scheduler, pipeline trigger evaluation,
// isolated sandbox provisioning, agent prompt execution and pull request
// creation against caller-supplied forge-tools integrations.
//
// Coordination lives here while every other forge tool retains ownership of
// its own data, clients, credentials and operations.
package flows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
)

// ErrInvalid reports malformed flows configuration or arguments.
var ErrInvalid = errors.New("flows: invalid configuration")

// Source pairs a logical forge-connector connection ID with an authenticated
// REST session and optional Git HTTP remote. Callers obtain sources from
// forge-connector so forge-flows never handles forge credentials directly.
type Source struct {
	// ID is the logical forge-connector connection ID.
	ID string
	// Session supplies authenticated forge REST API access.
	Session *forgeauth.Session
	// Git supplies authenticated Git smart-HTTP access for checkouts and branch writes.
	Git *forgeauth.GitRemote
}

// SourceProvider returns the connector-backed forge sources available to flow
// stages. Querying on demand lets added, rotated or revoked connector
// connections take effect immediately.
type SourceProvider func(ctx context.Context) ([]Source, error)

// FromConnector returns a SourceProvider backed by a forge-connector client.
func FromConnector(client *connector.Client) SourceProvider {
	if client == nil {
		return func(context.Context) ([]Source, error) {
			return nil, fmt.Errorf("%w: connector client is nil", ErrInvalid)
		}
	}

	load := createpr.FromConnector(client)
	return func(ctx context.Context) ([]Source, error) {
		conns, err := load(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]Source, len(conns))
		for i, c := range conns {
			out[i] = Source{ID: c.ID, Session: c.Session, Git: c.Git}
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

// ResolveGitFromSources adapts a SourceProvider to checkouts.Resolve so
// forge-checkouts can fetch revisions through the same source configuration
// supplied to flows.Config.
func ResolveGitFromSources(provider SourceProvider) checkouts.Resolve {
	return func(ctx context.Context, sourceID string) (*forgeauth.GitRemote, error) {
		if provider == nil {
			return nil, fmt.Errorf("%w: source provider is nil", ErrInvalid)
		}
		if strings.TrimSpace(sourceID) == "" {
			return nil, fmt.Errorf("%w: connection id is required", ErrInvalid)
		}

		sources, err := provider(ctx)
		if err != nil {
			return nil, fmt.Errorf("flows: load sources for checkout: %w", err)
		}
		for _, src := range sources {
			if src.ID == sourceID {
				if src.Git == nil {
					return nil, fmt.Errorf("%w: connection %q has no git remote", ErrInvalid, sourceID)
				}
				return src.Git, nil
			}
		}

		return nil, fmt.Errorf("%w: connection %q is not available", checkouts.ErrNotFound, sourceID)
	}
}

// TriggerConfig configures optional trigger evaluation settings.
type TriggerConfig struct {
	// TrustedSources restricts incoming reactor events to explicit trusted
	// source bindings.
	TrustedSources []trigger.TrustedSource
	// MaxLogJobs caps how many failed jobs have logs collected per run.
	MaxLogJobs int
	// MaxJobLogBytes caps sanitized inline bytes kept per job log excerpt.
	MaxJobLogBytes int
	// MaxTotalLogBytes caps combined sanitized inline bytes across job logs.
	MaxTotalLogBytes int
}

// SandboxConfig configures optional sandbox provisioning settings.
type SandboxConfig struct {
	// DefaultVendor selects the forge-environments vendor when a blueprint
	// node leaves SandboxConfig.Vendor empty.
	DefaultVendor string
	// RequiredIsolation sets the minimum process isolation boundary accepted
	// during sandbox readiness inspection.
	RequiredIsolation sandbox.IsolationLevel
	// WorkDirRoot sets the base directory inside each sandbox for run workspaces.
	WorkDirRoot string
	// DefaultTTL sets the on-demand expiration duration when TTLMinutes is zero.
	DefaultTTL time.Duration
	// PollInterval sets the wait between readiness inspections.
	PollInterval time.Duration
	// ReadyTimeout bounds how long Prepare waits for sandbox readiness.
	ReadyTimeout time.Duration
	// CleanupTimeout bounds partial-failure resource deletion.
	CleanupTimeout time.Duration
	// MaxBundleBytes caps Git bundle transfers into sandboxes.
	MaxBundleBytes int
	// Now returns the current UTC time for deterministic tests.
	Now func() time.Time
	// Wait pauses between readiness polls for deterministic tests.
	Wait func(ctx context.Context, d time.Duration) error
}

// PromptConfig configures optional agent prompt stage settings.
type PromptConfig struct {
	// Inspector overrides fix verification after the agent tree completes.
	// When nil and Config.Broker is set, Runner defaults to
	// prompt.NewWorkloadGitInspector so Git runs inside the sandbox.
	Inspector prompt.FixInspector
	// DefaultClient selects the forge-agents client when PromptConfig.Client is empty.
	DefaultClient string
	// DefaultModel selects the model when PromptConfig.Model is empty.
	DefaultModel string
	// DefaultEffort selects the reasoning effort when PromptConfig.Effort is empty.
	DefaultEffort string
	// DefaultPolicyMode selects the permission mode when PromptConfig.PolicyMode is empty.
	DefaultPolicyMode string
	// PolicyAsk sets adapter.Policy.Ask on created root agents.
	PolicyAsk bool
	// AllowedModels configures the descendant client/model allowlist.
	AllowedModels []agent.Model
	// CredentialSource selects the forge-agents credential source for root agents.
	CredentialSource credential.Source
	// TurnTimeout caps each individual forge-agents turn.
	TurnTimeout time.Duration
	// DefaultTimeout bounds overall prompt execution when TimeoutMinutes is zero.
	DefaultTimeout time.Duration
	// PollInterval sets the fallback tree polling interval while waiting.
	PollInterval time.Duration
	// StopTimeout bounds Stop calls when halting an agent subtree.
	StopTimeout time.Duration
	// MaxPromptBytes caps the rendered prompt size sent to forge-agents.
	MaxPromptBytes int
	// BranchPrefix prefixes local fix branches created by built-in inspectors.
	BranchPrefix string
	// Now returns the current UTC time for deterministic tests.
	Now func() time.Time
	// Wait pauses between tree polls for deterministic tests.
	Wait func(ctx context.Context, d time.Duration) error
}

// CreatePRConfig configures optional pull request creation settings.
type CreatePRConfig struct {
	// Extractor overrides how verified changes are read from a completed fix.
	// When nil and Config.Broker is set, Runner defaults to
	// createpr.NewWorkloadExtractor so host Git never runs in untrusted copies.
	Extractor createpr.ChangeExtractor
	// WorkloadExtractor configures the default WorkloadExtractor when Extractor is nil.
	WorkloadExtractor createpr.WorkloadExtractorOptions
	// TreeVerifier overrides upstream agent-tree verification before writes.
	// When nil and Config.Agents is set, Runner defaults to
	// createpr.NewAgentTreeVerifier(Config.Agents).
	TreeVerifier createpr.TreeVerifier
	// Author sets the fallback commit author for forge-code CreateCommit.
	Author code.Signature
	// Committer sets the commit committer for forge-code CreateCommit.
	Committer code.Signature
	// DefaultBranchPrefix prefixes generated head branch names when a blueprint
	// node leaves BranchPrefix empty.
	DefaultBranchPrefix string
	// MaxWriteBytes caps total file content bytes in one published commit.
	MaxWriteBytes int64
	// MaxDescriptionBytes caps the rendered pull request body size.
	MaxDescriptionBytes int
	// Now returns the current UTC time for fallback commit timestamps.
	Now func() time.Time
}

// Config wires configured forge-tools integrations into a runnable Runner.
//
// Set either Connector or Sources for forge access. Supply Broker, Checkouts
// (or Revisions) and Agents (or SandboxBinder) to run full repair blueprints
// through sandbox, prompt and create_pr stages. Missing optional integrations
// leave those handlers unwired; Register rejects any blueprint requiring an
// unconfigured stage handler with runner.ErrMissingHandler.
type Config struct {
	// Connector supplies forge REST sessions and Git remotes through
	// forge-connector. Mutually exclusive with Sources.
	Connector *connector.Client
	// Sources supplies forge REST sessions and Git remotes directly (for
	// pre-opened sessions or offline fakes). Mutually exclusive with Connector.
	Sources SourceProvider
	// Trigger configures failed-pipeline trigger evaluation.
	Trigger TriggerConfig

	// Broker manages process-isolated sandboxes through forge-environments.
	// Vendor providers are registered on Broker outside forge-flows.
	Broker sandbox.EnvironmentBroker
	// Checkouts fetches connected repository commits into short-lived isolated
	// staging copies via forge-checkouts. Mutually exclusive with Revisions.
	Checkouts sandbox.CheckoutManager
	// Revisions supplies a custom sandbox.RevisionSource (such as
	// sandbox.NewLocalSource). Mutually exclusive with Checkouts.
	Revisions sandbox.RevisionSource
	// Sandbox configures sandbox provisioning options.
	Sandbox SandboxConfig

	// Agents executes prepared prompts and delegated sub-agents via forge-agents.
	Agents prompt.AgentManager
	// SandboxBinder resolves a sandbox-scoped AgentManager, Workspace and
	// FixInspector per prompt execution.
	SandboxBinder prompt.SandboxBinder
	// Prompt configures prompt stage options.
	Prompt PromptConfig

	// CreatePR configures pull request handoff options.
	CreatePR CreatePRConfig
	// Runner configures scheduler options (observer, clock, ID generator, retention).
	Runner runner.Options
}

func resolveSourceProvider(cfg Config) (SourceProvider, error) {
	if cfg.Connector != nil && cfg.Sources != nil {
		return nil, fmt.Errorf("%w: set either Connector or Sources, not both", ErrInvalid)
	}
	if cfg.Connector != nil {
		return FromConnector(cfg.Connector), nil
	}
	if cfg.Sources != nil {
		return cfg.Sources, nil
	}

	return nil, fmt.Errorf("%w: Connector or Sources is required", ErrInvalid)
}

func adaptTriggerSources(provider SourceProvider) trigger.SourceProvider {
	return func(ctx context.Context) ([]trigger.Source, error) {
		sources, err := provider(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]trigger.Source, len(sources))
		for i, src := range sources {
			out[i] = trigger.Source{ID: src.ID, Session: src.Session}
		}

		return out, nil
	}
}

func adaptCreatePRSources(provider SourceProvider) createpr.SourceProvider {
	return func(ctx context.Context) ([]createpr.Source, error) {
		sources, err := provider(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]createpr.Source, len(sources))
		for i, src := range sources {
			out[i] = createpr.Source{ID: src.ID, Session: src.Session, Git: src.Git}
		}

		return out, nil
	}
}

func buildTriggerStage(provider SourceProvider, cfg TriggerConfig) (*trigger.Evaluator, error) {
	return trigger.New(trigger.Options{
		Sources:          adaptTriggerSources(provider),
		TrustedSources:   cfg.TrustedSources,
		MaxLogJobs:       cfg.MaxLogJobs,
		MaxJobLogBytes:   cfg.MaxJobLogBytes,
		MaxTotalLogBytes: cfg.MaxTotalLogBytes,
	})
}

func buildSandboxStage(cfg Config) (*sandbox.Provisioner, error) {
	if cfg.Checkouts != nil && cfg.Revisions != nil {
		return nil, fmt.Errorf("%w: set either Checkouts or Revisions, not both", ErrInvalid)
	}
	if cfg.Broker == nil {
		return nil, nil
	}

	revisions := cfg.Revisions
	if revisions == nil && cfg.Checkouts != nil {
		src, err := sandbox.NewCheckoutsSource(cfg.Checkouts)
		if err != nil {
			return nil, err
		}
		revisions = src
	}

	return sandbox.New(sandbox.Options{
		Broker:            cfg.Broker,
		Revisions:         revisions,
		DefaultVendor:     cfg.Sandbox.DefaultVendor,
		RequiredIsolation: cfg.Sandbox.RequiredIsolation,
		WorkDirRoot:       cfg.Sandbox.WorkDirRoot,
		DefaultTTL:        cfg.Sandbox.DefaultTTL,
		PollInterval:      cfg.Sandbox.PollInterval,
		ReadyTimeout:      cfg.Sandbox.ReadyTimeout,
		CleanupTimeout:    cfg.Sandbox.CleanupTimeout,
		MaxBundleBytes:    cfg.Sandbox.MaxBundleBytes,
		Now:               cfg.Sandbox.Now,
		Wait:              cfg.Sandbox.Wait,
	})
}

func buildPromptStage(cfg Config) (*prompt.Stage, error) {
	if cfg.Agents == nil && cfg.SandboxBinder == nil {
		return nil, nil
	}

	inspector := cfg.Prompt.Inspector
	if inspector == nil && cfg.Broker != nil {
		wi, err := prompt.NewWorkloadGitInspector(cfg.Broker, cfg.Prompt.BranchPrefix)
		if err != nil {
			return nil, err
		}
		inspector = wi
	}

	return prompt.New(prompt.Options{
		Agents:            cfg.Agents,
		Binder:            cfg.SandboxBinder,
		Inspector:         inspector,
		DefaultClient:     cfg.Prompt.DefaultClient,
		DefaultModel:      cfg.Prompt.DefaultModel,
		DefaultEffort:     cfg.Prompt.DefaultEffort,
		DefaultPolicyMode: cfg.Prompt.DefaultPolicyMode,
		PolicyAsk:         cfg.Prompt.PolicyAsk,
		AllowedModels:     cfg.Prompt.AllowedModels,
		CredentialSource:  cfg.Prompt.CredentialSource,
		TurnTimeout:       cfg.Prompt.TurnTimeout,
		DefaultTimeout:    cfg.Prompt.DefaultTimeout,
		PollInterval:      cfg.Prompt.PollInterval,
		StopTimeout:       cfg.Prompt.StopTimeout,
		MaxPromptBytes:    cfg.Prompt.MaxPromptBytes,
		BranchPrefix:      cfg.Prompt.BranchPrefix,
		Now:               cfg.Prompt.Now,
		Wait:              cfg.Prompt.Wait,
	})
}

func buildCreatePRStage(provider SourceProvider, cfg Config) (*createpr.Stage, error) {
	extractor := cfg.CreatePR.Extractor
	if extractor == nil {
		if cfg.Broker == nil {
			return nil, nil
		}
		we, err := createpr.NewWorkloadExtractor(cfg.Broker, cfg.CreatePR.WorkloadExtractor)
		if err != nil {
			return nil, err
		}
		extractor = we
	}

	verifier := cfg.CreatePR.TreeVerifier
	if verifier == nil && cfg.Agents != nil {
		tv, err := createpr.NewAgentTreeVerifier(cfg.Agents)
		if err != nil {
			return nil, err
		}
		verifier = tv
	}

	return createpr.New(createpr.Options{
		Sources:             adaptCreatePRSources(provider),
		Extractor:           extractor,
		TreeVerifier:        verifier,
		Author:              cfg.CreatePR.Author,
		Committer:           cfg.CreatePR.Committer,
		DefaultBranchPrefix: cfg.CreatePR.DefaultBranchPrefix,
		MaxWriteBytes:       cfg.CreatePR.MaxWriteBytes,
		MaxDescriptionBytes: cfg.CreatePR.MaxDescriptionBytes,
		Now:                 cfg.CreatePR.Now,
	})
}
