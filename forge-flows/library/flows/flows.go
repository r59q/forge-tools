package flows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
)

// EventOutcome reports the result of evaluating and optionally executing one
// registered blueprint for an incoming event or discovered pipeline run.
type EventOutcome struct {
	// BlueprintID is the ID of the evaluated blueprint.
	BlueprintID string
	// Matched reports whether the event matched the blueprint's trigger rules.
	Matched bool
	// Duplicate reports that (BlueprintID, EventID) already had a retained run,
	// so no extra forge evaluation or stage work was started.
	Duplicate bool
	// RunID identifies the started or existing deduplicated flow run.
	RunID string
	// Trigger carries the trigger evaluation result when evaluation ran.
	Trigger trigger.Result
	// Snapshot carries the resulting run snapshot when Matched is true.
	Snapshot *runner.RunSnapshot
}

// ConsumeSummary summarizes events processed by Runner.Consume.
type ConsumeSummary struct {
	// Events is the number of events read from the source and processed.
	Events int
	// Matched is the number of blueprint executions matched across all events
	// (excluding duplicate redeliveries).
	Matched int
	// Duplicates is the number of deduplicated redeliveries skipped.
	Duplicates int
	// Outcomes records every per-blueprint evaluation outcome in order.
	Outcomes []EventOutcome
}

type registeredBlueprint struct {
	id         string
	triggerID  string
	triggerCfg blueprint.TriggerConfig
}

// Runner connects an event source, blueprint definitions, the runner scheduler
// and the real trigger, sandbox, prompt and create_pr stage implementations.
//
// Callers register one or more reusable blueprints and feed events via
// ProcessEvent, Consume or Discover without manually advancing stages.
type Runner struct {
	scheduler    *runner.Runner
	trigger      *trigger.Evaluator
	triggerStage *verifiedTriggerStage
	sandbox      *sandbox.Provisioner
	prompt       *prompt.Stage
	createPR     *createpr.Stage

	mu         sync.RWMutex
	registered []registeredBlueprint
}

// New validates cfg and wires all configured stage implementations into a
// ready-to-use Runner.
func New(cfg Config) (*Runner, error) {
	provider, err := resolveSourceProvider(cfg)
	if err != nil {
		return nil, err
	}

	trigEval, err := buildTriggerStage(provider, cfg.Trigger)
	if err != nil {
		return nil, err
	}

	sbxProv, err := buildSandboxStage(cfg)
	if err != nil {
		return nil, err
	}

	promptStage, err := buildPromptStage(cfg)
	if err != nil {
		return nil, err
	}

	prStage, err := buildCreatePRStage(provider, cfg)
	if err != nil {
		return nil, err
	}

	trigWrapper := newVerifiedTriggerStage(trigEval)
	handlers := runner.Handlers{
		Trigger: trigWrapper,
	}
	if sbxProv != nil {
		handlers.Sandbox = sbxProv
	}
	if promptStage != nil {
		handlers.Prompt = promptStage
	}
	if prStage != nil {
		handlers.CreatePR = prStage
	}

	return &Runner{
		scheduler:    runner.New(handlers, cfg.Runner),
		trigger:      trigEval,
		triggerStage: trigWrapper,
		sandbox:      sbxProv,
		prompt:       promptStage,
		createPR:     prStage,
	}, nil
}

// Register validates and registers bp with the underlying scheduler.
func (r *Runner) Register(bp *blueprint.Blueprint) error {
	if err := r.scheduler.Register(bp); err != nil {
		return err
	}

	reg := extractRegisteredBlueprint(bp)

	r.mu.Lock()
	r.registered = append(r.registered, reg)
	r.mu.Unlock()

	return nil
}

// RegisterBytes parses a YAML or JSON blueprint from data and registers it.
func (r *Runner) RegisterBytes(data []byte) (*blueprint.Blueprint, error) {
	bp, err := blueprint.Parse(data)
	if err != nil {
		return nil, err
	}
	if err := r.Register(bp); err != nil {
		return nil, err
	}

	return bp, nil
}

// RegisterFile reads a YAML or JSON blueprint file from path and registers it.
func (r *Runner) RegisterFile(path string) (*blueprint.Blueprint, error) {
	clean := filepath.Clean(path)
	data, err := os.ReadFile(clean) //nolint:gosec // G304: callers explicitly supply the blueprint file path.
	if err != nil {
		return nil, fmt.Errorf("flows: read blueprint file %q: %w", path, err)
	}

	return r.RegisterBytes(data)
}

// RegisterDeploymentFailureFix loads and registers the reusable default-branch
// deployment failure autofix blueprint fixture without depending on the editor.
func (r *Runner) RegisterDeploymentFailureFix() (*blueprint.Blueprint, error) {
	bp, err := blueprint.DeploymentFailureFix()
	if err != nil {
		return nil, err
	}
	if err := r.Register(bp); err != nil {
		return nil, err
	}

	return bp, nil
}

// Blueprints returns isolated copies of all registered blueprints in
// registration order.
func (r *Runner) Blueprints() []*blueprint.Blueprint {
	return r.scheduler.Blueprints()
}

// Run returns an immutable snapshot of runID if retained.
func (r *Runner) Run(runID string) (runner.RunSnapshot, bool) {
	return r.scheduler.Run(runID)
}

// Runs returns immutable snapshots of all retained runs in creation order.
func (r *Runner) Runs() []runner.RunSnapshot {
	return r.scheduler.Runs()
}

// Wait blocks until runID reaches a terminal settled state or ctx is cancelled.
func (r *Runner) Wait(ctx context.Context, runID string) (runner.RunSnapshot, error) {
	return r.scheduler.Wait(ctx, runID)
}

// Cancel cancels an active run, stops in-flight stages and releases sandboxes.
func (r *Runner) Cancel(ctx context.Context, runID, reason string) (runner.TransitionResult, error) {
	return r.scheduler.Cancel(ctx, runID, reason)
}

// Forget removes a finished run and its deduplication record from memory.
func (r *Runner) Forget(runID string) error {
	return r.scheduler.Forget(runID)
}

// ClearCompleted removes every finished run and its deduplication record.
func (r *Runner) ClearCompleted() int {
	return r.scheduler.ClearCompleted()
}

// Scheduler returns the underlying runner.Runner scheduler.
func (r *Runner) Scheduler() *runner.Runner {
	return r.scheduler
}

// Trigger returns the configured trigger.Evaluator.
func (r *Runner) Trigger() *trigger.Evaluator {
	return r.trigger
}

// Sandbox returns the configured sandbox.Provisioner, or nil if unconfigured.
func (r *Runner) Sandbox() *sandbox.Provisioner {
	return r.sandbox
}

// Prompt returns the configured prompt.Stage, or nil if unconfigured.
func (r *Runner) Prompt() *prompt.Stage {
	return r.prompt
}

// CreatePR returns the configured createpr.Stage, or nil if unconfigured.
func (r *Runner) CreatePR() *createpr.Stage {
	return r.createPR
}

func (r *Runner) registeredBlueprints() []registeredBlueprint {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return slices.Clone(r.registered)
}

func extractRegisteredBlueprint(bp *blueprint.Blueprint) registeredBlueprint {
	for _, n := range bp.Nodes {
		if n.Kind == blueprint.KindTrigger && n.Trigger != nil {
			cfg := *n.Trigger
			cfg.Filter.Repositories = slices.Clone(cfg.Filter.Repositories)
			cfg.Filter.Branches = slices.Clone(cfg.Filter.Branches)
			cfg.Filter.Pipelines = slices.Clone(cfg.Filter.Pipelines)
			cfg.Filter.Results = slices.Clone(cfg.Filter.Results)
			cfg.Filter.Origins = slices.Clone(cfg.Filter.Origins)
			return registeredBlueprint{
				id:         bp.ID,
				triggerID:  n.ID,
				triggerCfg: cfg,
			}
		}
	}

	return registeredBlueprint{id: bp.ID}
}
