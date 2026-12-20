package flows

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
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

type pendingMatch struct {
	outcomeIdx int
	bpID       string
	res        trigger.Result
}

// ProcessEvent evaluates one incoming forge-reactor event against every
// registered blueprint, skips duplicate deliveries without extra forge or stage
// work, and automatically executes every stage of each matching flow.
func (r *Runner) ProcessEvent(ctx context.Context, event reactor.Event) ([]EventOutcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	plans := r.registeredBlueprints()
	if len(plans) == 0 {
		return nil, nil
	}

	outcomes, matched, err := r.evaluateEventPlans(ctx, plans, event)
	if err != nil || len(matched) == 0 {
		return outcomes, err
	}

	if err := r.deliverMatchedPlans(ctx, event.ID, outcomes, matched); err != nil {
		return outcomes, err
	}

	return outcomes, nil
}

func (r *Runner) evaluateEventPlans(
	ctx context.Context,
	plans []registeredBlueprint,
	event reactor.Event,
) ([]EventOutcome, []pendingMatch, error) {
	outcomes := make([]EventOutcome, 0, len(plans))
	var matched []pendingMatch

	for _, reg := range plans {
		if snap, dup := r.findRetainedRun(reg.id, event.ID); dup {
			cp := snap
			outcomes = append(outcomes, EventOutcome{
				BlueprintID: reg.id,
				Matched:     true,
				Duplicate:   true,
				RunID:       snap.Run.ID,
				Snapshot:    &cp,
			})
			continue
		}

		res, err := r.trigger.Evaluate(ctx, reg.triggerCfg, event)
		if err != nil {
			return nil, nil, fmt.Errorf("flows: evaluate blueprint %q: %w", reg.id, err)
		}
		if !res.Matched {
			outcomes = append(outcomes, EventOutcome{
				BlueprintID: reg.id,
				Matched:     false,
				Trigger:     res,
			})
			continue
		}

		idx := len(outcomes)
		outcomes = append(outcomes, EventOutcome{
			BlueprintID: reg.id,
			Matched:     true,
			Trigger:     res,
		})
		matched = append(matched, pendingMatch{outcomeIdx: idx, bpID: reg.id, res: res})
	}

	return outcomes, matched, nil
}

func (r *Runner) deliverMatchedPlans(
	ctx context.Context,
	eventID string,
	outcomes []EventOutcome,
	matched []pendingMatch,
) error {
	keys := make([]verifiedKey, 0, len(matched))
	for _, m := range matched {
		key := verifiedKey{blueprintID: m.bpID, eventID: m.res.Context.EventID}
		r.triggerStage.store(key, *m.res.Context)
		keys = append(keys, key)
	}
	defer r.triggerStage.clear(keys...)

	delivered := make(map[string]runner.DeliveryResult, len(matched))
	for _, m := range matched {
		dr, ok := delivered[m.bpID]
		if !ok {
			results, err := r.scheduler.Deliver(ctx, *m.res.Context)
			if err != nil {
				return fmt.Errorf("flows: deliver event %q for blueprint %q: %w", eventID, m.bpID, err)
			}
			for _, item := range results {
				if _, exists := delivered[item.BlueprintID]; !exists {
					delivered[item.BlueprintID] = item
				}
			}
			dr, ok = delivered[m.bpID]
		}
		if ok {
			snap := dr.Snapshot
			outcomes[m.outcomeIdx].Duplicate = dr.Duplicate
			outcomes[m.outcomeIdx].RunID = dr.RunID
			outcomes[m.outcomeIdx].Snapshot = &snap
		}
	}

	return nil
}

// Consume reads events from src until io.EOF (or context cancellation) and
// processes each event through ProcessEvent without manually advancing stages.
func (r *Runner) Consume(ctx context.Context, src EventSource) (ConsumeSummary, error) {
	if src == nil {
		return ConsumeSummary{}, fmt.Errorf("%w: event source is required", ErrInvalid)
	}

	var summary ConsumeSummary
	for {
		ev, err := src.Next(ctx)
		if errors.Is(err, io.EOF) {
			return summary, nil
		}
		if err != nil {
			return summary, err
		}

		outcomes, err := r.ProcessEvent(ctx, ev)
		summary.Events++
		for _, out := range outcomes {
			if out.Matched {
				if out.Duplicate {
					summary.Duplicates++
				} else {
					summary.Matched++
				}
			}
		}
		summary.Outcomes = append(summary.Outcomes, outcomes...)
		if err != nil {
			return summary, err
		}
	}
}

// Discover scans target via forge-actions for each registered blueprint, skips
// runs already retained in memory, and executes every matching run automatically.
func (r *Runner) Discover(ctx context.Context, target trigger.DiscoveryTarget) ([]EventOutcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	plans := r.registeredBlueprints()
	if len(plans) == 0 {
		return nil, nil
	}

	var outcomes []EventOutcome
	for _, reg := range plans {
		matches, err := r.trigger.Discover(ctx, reg.triggerCfg, target)
		if err != nil {
			return outcomes, fmt.Errorf("flows: discover blueprint %q: %w", reg.id, err)
		}

		for _, res := range matches {
			out, err := r.deliverVerified(ctx, reg.id, res)
			if err != nil {
				return outcomes, err
			}
			outcomes = append(outcomes, out)
		}
	}

	return outcomes, nil
}

func (r *Runner) deliverVerified(ctx context.Context, bpID string, res trigger.Result) (EventOutcome, error) {
	if snap, dup := r.findRetainedRun(bpID, res.Context.EventID); dup {
		cp := snap
		return EventOutcome{
			BlueprintID: bpID,
			Matched:     true,
			Duplicate:   true,
			RunID:       snap.Run.ID,
			Trigger:     res,
			Snapshot:    &cp,
		}, nil
	}

	key := verifiedKey{blueprintID: bpID, eventID: res.Context.EventID}
	r.triggerStage.store(key, *res.Context)
	defer r.triggerStage.clear(key)

	results, err := r.scheduler.Deliver(ctx, *res.Context)
	if err != nil {
		return EventOutcome{}, fmt.Errorf("flows: deliver discovered event %q: %w", res.Context.EventID, err)
	}

	out := EventOutcome{
		BlueprintID: bpID,
		Matched:     true,
		Trigger:     res,
	}
	for _, dr := range results {
		if dr.BlueprintID == bpID {
			snap := dr.Snapshot
			out.Duplicate = dr.Duplicate
			out.RunID = dr.RunID
			out.Snapshot = &snap
			break
		}
	}

	return out, nil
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

func (r *Runner) findRetainedRun(bpID, eventID string) (runner.RunSnapshot, bool) {
	if eventID == "" {
		return runner.RunSnapshot{}, false
	}

	for _, snap := range r.scheduler.Runs() {
		if snap.Run.BlueprintID == bpID && snap.EventID == eventID {
			return snap, true
		}
	}

	return runner.RunSnapshot{}, false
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

type verifiedKey struct {
	blueprintID string
	eventID     string
}

type verifiedTriggerStage struct {
	eval *trigger.Evaluator

	mu       sync.Mutex
	verified map[verifiedKey]stage.TriggerContext
}

var _ stage.TriggerStage = (*verifiedTriggerStage)(nil)

func newVerifiedTriggerStage(eval *trigger.Evaluator) *verifiedTriggerStage {
	return &verifiedTriggerStage{
		eval:     eval,
		verified: make(map[verifiedKey]stage.TriggerContext),
	}
}

func (v *verifiedTriggerStage) store(key verifiedKey, ctx stage.TriggerContext) {
	v.mu.Lock()
	v.verified[key] = ctx
	v.mu.Unlock()
}

func (v *verifiedTriggerStage) clear(keys ...verifiedKey) {
	v.mu.Lock()
	for _, key := range keys {
		delete(v.verified, key)
	}
	v.mu.Unlock()
}

func (v *verifiedTriggerStage) take(key verifiedKey) (stage.TriggerContext, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()

	ctx, ok := v.verified[key]
	if ok {
		delete(v.verified, key)
	}

	return ctx, ok
}

func (v *verifiedTriggerStage) Resolve(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	key := verifiedKey{blueprintID: req.Run.BlueprintID, eventID: req.Event.EventID}
	if preverified, ok := v.take(key); ok {
		return stampEvidenceSourceNode(preverified, req.NodeID), nil
	}

	return v.eval.Resolve(ctx, req)
}

func stampEvidenceSourceNode(tc stage.TriggerContext, nodeID string) stage.TriggerContext {
	if nodeID == "" || len(tc.Evidence) == 0 {
		return tc
	}

	ev := slices.Clone(tc.Evidence)
	for i := range ev {
		if ev[i].SourceNode == "" {
			ev[i].SourceNode = nodeID
		}
	}
	tc.Evidence = ev

	return tc
}
