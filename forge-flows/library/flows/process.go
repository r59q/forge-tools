package flows

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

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
