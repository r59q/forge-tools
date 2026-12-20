package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type deliveryKey struct {
	blueprintID string
	eventID     string
}

type matchedDelivery struct {
	plan      *flowPlan
	rs        *runState
	duplicate bool
}

// Runner schedules and executes registered blueprints when matching trigger
// events arrive. Run state lives in memory for the lifetime of the Runner
// instance (subject to MaxCompletedRuns, Forget and ClearCompleted) without
// assuming a hosted service or time-based scheduling.
type Runner struct {
	handlers         Handlers
	observer         Observer
	clock            func() time.Time
	idGen            func(blueprintID, eventID string) string
	maxCompletedRuns int

	mu             sync.Mutex
	plans          []*flowPlan
	plansByID      map[string]*flowPlan
	runsByID       map[string]*runState
	runsByDelivery map[deliveryKey]*runState
	runOrder       []string
	completedOrder []string
	nextSeq        int64
}

// New creates a Runner backed by the supplied stage handlers and options.
func New(handlers Handlers, opts Options) *Runner {
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}

	maxCompleted := opts.MaxCompletedRuns
	if maxCompleted == 0 {
		maxCompleted = DefaultMaxCompletedRuns
	}

	return &Runner{
		handlers:         handlers,
		observer:         opts.Observer,
		clock:            clock,
		idGen:            opts.IDGenerator,
		maxCompletedRuns: maxCompleted,
		plansByID:        make(map[string]*flowPlan),
		runsByID:         make(map[string]*runState),
		runsByDelivery:   make(map[deliveryKey]*runState),
	}
}

// Register validates bp against the supported execution shapes and required
// stage handlers, then stores a deep-cloned copy of bp. Invalid or unsupported
// blueprints fail immediately before any stage side effects.
func (r *Runner) Register(bp *blueprint.Blueprint) error {
	plan, err := compilePlan(bp)
	if err != nil {
		return err
	}
	if err := validateHandlersForPlan(plan, r.handlers); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.plansByID[plan.blueprint.ID]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateBlueprint, plan.blueprint.ID)
	}

	r.plans = append(r.plans, plan)
	r.plansByID[plan.blueprint.ID] = plan
	return nil
}

// Blueprints returns isolated copies of all registered blueprints in
// registration order.
func (r *Runner) Blueprints() []*blueprint.Blueprint {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]*blueprint.Blueprint, len(r.plans))
	for i, plan := range r.plans {
		out[i] = cloneBlueprint(plan.blueprint)
	}

	return out
}

// Deliver evaluates event against all registered blueprints in registration
// order, starts one isolated run per matching flow and advances each run until
// it finishes or pauses on a waiting stage.
//
// Repeated deliveries of the same (blueprint ID, event ID) while that run is
// retained return Duplicate=true and the existing run snapshot without
// starting another run or re-invoking stages.
func (r *Runner) Deliver(ctx context.Context, event stage.TriggerContext) ([]DeliveryResult, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	matched, err := r.prepareDeliveries(cloneTriggerContext(event), "")
	if err != nil {
		return nil, err
	}

	return r.executeDeliveries(ctx, matched), nil
}

// DeliverTo evaluates event against the single registered blueprint identified
// by blueprintID without delivering it to other registered blueprints.
//
// It returns ErrBlueprintNotFound when blueprintID is not registered, and
// (DeliveryResult{}, false, nil) when event does not match the blueprint's
// trigger filter. Repeated deliveries of the same (blueprintID, event.EventID)
// while that run is retained return Duplicate=true with the existing snapshot.
func (r *Runner) DeliverTo(
	ctx context.Context,
	blueprintID string,
	event stage.TriggerContext,
) (DeliveryResult, bool, error) {
	if err := event.Validate(); err != nil {
		return DeliveryResult{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return DeliveryResult{}, false, err
	}
	if strings.TrimSpace(blueprintID) == "" {
		return DeliveryResult{}, false, fmt.Errorf("%w: blueprint id is required", ErrInvalid)
	}

	matched, err := r.prepareDeliveries(cloneTriggerContext(event), blueprintID)
	if err != nil {
		return DeliveryResult{}, false, err
	}
	if len(matched) == 0 {
		return DeliveryResult{}, false, nil
	}

	results := r.executeDeliveries(ctx, matched)
	return results[0], true, nil
}

func (r *Runner) executeDeliveries(ctx context.Context, matched []matchedDelivery) []DeliveryResult {
	results := make([]DeliveryResult, 0, len(matched))
	for _, m := range matched {
		if !m.duplicate {
			r.emit(Event{
				Kind:      EventRunStarted,
				Run:       m.rs.run,
				RunStatus: RunRunning,
				At:        m.rs.run.StartedAt,
			})
			r.advance(ctx, m.rs)
		}

		results = append(results, DeliveryResult{
			BlueprintID: m.plan.blueprint.ID,
			RunID:       m.rs.id,
			Duplicate:   m.duplicate,
			Snapshot:    m.rs.snapshot(),
		})
	}

	return results
}

func (r *Runner) prepareDeliveries(event stage.TriggerContext, targetBlueprintID string) ([]matchedDelivery, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	plans := r.plans
	if targetBlueprintID != "" {
		plan, ok := r.plansByID[targetBlueprintID]
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrBlueprintNotFound, targetBlueprintID)
		}
		plans = []*flowPlan{plan}
	}

	var matched []matchedDelivery
	var pendingNew []matchedDelivery
	reservedIDs := make(map[string]bool)

	for _, plan := range plans {
		triggerNode := plan.nodes[plan.triggerID]
		if !MatchEvent(*triggerNode.Trigger, event) {
			continue
		}

		key := deliveryKey{blueprintID: plan.blueprint.ID, eventID: event.EventID}
		if existing, ok := r.runsByDelivery[key]; ok {
			matched = append(matched, matchedDelivery{plan: plan, rs: existing, duplicate: true})
			continue
		}

		runID, err := r.allocateRunIDLocked(plan.blueprint.ID, event.EventID, reservedIDs)
		if err != nil {
			return nil, err
		}
		reservedIDs[runID] = true

		run := stage.Run{
			ID:               runID,
			BlueprintID:      plan.blueprint.ID,
			BlueprintVersion: plan.blueprint.Version,
			Attempt:          1,
			StartedAt:        r.now(),
		}
		rs := newRunState(run, plan, cloneTriggerContext(event))
		entry := matchedDelivery{plan: plan, rs: rs}
		matched = append(matched, entry)
		pendingNew = append(pendingNew, entry)
	}

	for _, entry := range pendingNew {
		key := deliveryKey{blueprintID: entry.plan.blueprint.ID, eventID: event.EventID}
		r.runsByID[entry.rs.id] = entry.rs
		r.runsByDelivery[key] = entry.rs
		r.runOrder = append(r.runOrder, entry.rs.id)
	}

	return matched, nil
}

func (r *Runner) allocateRunIDLocked(blueprintID, eventID string, reserved map[string]bool) (string, error) {
	var runID string
	if r.idGen != nil {
		runID = strings.TrimSpace(r.idGen(blueprintID, eventID))
	} else {
		r.nextSeq++
		runID = fmt.Sprintf("run-%d", r.nextSeq)
	}

	if runID == "" {
		return "", fmt.Errorf("%w: generated run id is empty", ErrInvalid)
	}
	if reserved[runID] || r.runsByID[runID] != nil {
		return "", fmt.Errorf("%w: duplicate run id %q", ErrInvalid, runID)
	}

	return runID, nil
}

// Run returns an immutable snapshot of runID if it is currently retained.
func (r *Runner) Run(runID string) (RunSnapshot, bool) {
	rs, ok := r.lookupRun(runID)
	if !ok {
		return RunSnapshot{}, false
	}

	return rs.snapshot(), true
}

// Runs returns immutable snapshots of all retained runs in creation order.
func (r *Runner) Runs() []RunSnapshot {
	r.mu.Lock()
	list := make([]*runState, 0, len(r.runOrder))
	for _, id := range r.runOrder {
		if rs, ok := r.runsByID[id]; ok {
			list = append(list, rs)
		}
	}
	r.mu.Unlock()

	out := make([]RunSnapshot, len(list))
	for i, rs := range list {
		out[i] = rs.snapshot()
	}

	return out
}

// Wait blocks until runID reaches a terminal settled state (all in-flight
// stages stopped and sandboxes released) or ctx is cancelled.
func (r *Runner) Wait(ctx context.Context, runID string) (RunSnapshot, error) {
	rs, ok := r.lookupRun(runID)
	if !ok {
		return RunSnapshot{}, fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}

	select {
	case <-rs.done:
		return rs.snapshot(), nil
	case <-ctx.Done():
		return rs.snapshot(), ctx.Err()
	}
}

// Forget removes a finished run and its deduplication record from memory.
// Active runs cannot be forgotten and return ErrRunActive.
func (r *Runner) Forget(runID string) error {
	rs, ok := r.lookupRun(runID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}
	if !rs.isSettled() {
		return fmt.Errorf("%w: %q", ErrRunActive, runID)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	cur, ok := r.runsByID[runID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrRunNotFound, runID)
	}

	r.removeRunLocked(cur)
	return nil
}

// ClearCompleted removes every finished run and its deduplication record from
// memory while retaining active runs. It returns the number of runs removed.
func (r *Runner) ClearCompleted() int {
	r.mu.Lock()
	candidates := make([]*runState, 0, len(r.runOrder))
	for _, id := range r.runOrder {
		if rs, ok := r.runsByID[id]; ok {
			candidates = append(candidates, rs)
		}
	}
	r.mu.Unlock()

	settled := make([]*runState, 0, len(candidates))
	for _, rs := range candidates {
		if rs.isSettled() {
			settled = append(settled, rs)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	removed := 0
	for _, rs := range settled {
		if _, ok := r.runsByID[rs.id]; ok {
			r.removeRunLocked(rs)
			removed++
		}
	}

	return removed
}

func (r *Runner) lookupRun(runID string) (*runState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rs, ok := r.runsByID[runID]
	return rs, ok
}

func (r *Runner) recordCompleted(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.runsByID[runID]; !ok {
		return
	}

	r.completedOrder = append(r.completedOrder, runID)
	if r.maxCompletedRuns < 0 {
		return
	}

	for len(r.completedOrder) > r.maxCompletedRuns {
		evictID := r.completedOrder[0]
		if rs, ok := r.runsByID[evictID]; ok {
			r.removeRunLocked(rs)
		} else {
			r.completedOrder = r.completedOrder[1:]
		}
	}
}

func (r *Runner) removeRunLocked(rs *runState) {
	delete(r.runsByID, rs.id)

	key := deliveryKey{blueprintID: rs.plan.blueprint.ID, eventID: rs.event.EventID}
	if cur, ok := r.runsByDelivery[key]; ok && cur == rs {
		delete(r.runsByDelivery, key)
	}

	r.runOrder = deleteString(r.runOrder, rs.id)
	r.completedOrder = deleteString(r.completedOrder, rs.id)
}

func deleteString(items []string, target string) []string {
	idx := slices.Index(items, target)
	if idx < 0 {
		return items
	}

	return slices.Delete(items, idx, idx+1)
}

func (r *Runner) now() time.Time {
	return r.clock().UTC()
}

func (r *Runner) emit(ev Event) {
	if r.observer != nil {
		r.observer.Observe(ev)
	}
}

func (r *Runner) emitAll(events []Event) {
	if r.observer == nil {
		return
	}
	for _, ev := range events {
		r.observer.Observe(ev)
	}
}
