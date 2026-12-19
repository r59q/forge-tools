# forge-flows library

Go module: `github.com/r59q/forge-tools/forge-flows/library`.

Defines reusable, credential-free workflow blueprints, the minimal stage
contracts shared between stage implementations and a runner, and an
event-driven in-memory scheduler (`runner`) that invokes caller-supplied stage
handlers. Its only external dependency is `go.yaml.in/yaml/v3`; it never
contacts a forge or imports other forge-tools.

## Packages

| Package     | Use                                                                                     |
| ----------- | --------------------------------------------------------------------------------------- |
| `blueprint` | Acyclic flow graph model, typed input/output ports, YAML/JSON codec and validation.     |
| `stage`     | Shared contracts for run identity, trigger context, evidence, sandboxes, fixes and PRs. |
| `runner`    | Event-driven blueprint matching, scheduling, context inheritance and run state.         |

## Blueprints and capabilities

Built-in stage kinds reference capabilities owned by existing forge-tools
without reversing dependencies onto `forge-flows`:

- `trigger` (`forge-reactor.events`, optional `forge-actions.pipeline-logs`)
- `sandbox` (`forge-environments.sandbox`)
- `prompt` (`forge-agents.prompt`)
- `create_pr` (`forge-changes.pull-request`, optional `forge-evidence.entries`)
- `custom` (extensible nodes with explicit typed ports for future stages such as scripts and joins)

Nodes declare distinct named input and output ports, allowing multiple outputs
(for example `logs` and `workspace` evidence) and multiple inputs of the same
kind (for example two `log` inputs on a join node).

See [deployment-failure-fix.yaml](blueprint/testdata/deployment-failure-fix.yaml)
for the credential-free default-branch deployment failure → sandbox → prompt →
PR blueprint fixture.

## Supported execution shapes

`runner.Register` and `runner.ValidateBlueprint` check each blueprint before
any stage side effects occur.

Supported shapes:

- Acyclic graphs with **one** `trigger` node and every other node reachable
  from that trigger.
- Built-in stages only (`trigger`, `sandbox`, `prompt`, `create_pr`) using
  their canonical ports, including:
  - linear flows (`trigger → sandbox → prompt → create_pr`, or prefixes such
    as `trigger → sandbox`),
  - optional explicit `trigger.context → prompt.trigger` and
    `trigger.context → create_pr.trigger` wires, and
  - single-trigger fan-out trees where each non-trigger stage consumes one
    primary upstream output.

Rejected before execution (future work):

- Invalid blueprints (`blueprint.ErrInvalid`), invalid glob patterns
  (`runner.ErrInvalid`) and missing required stage handlers
  (`runner.ErrMissingHandler`).
- `custom` nodes (such as scripts and joins), extra non-canonical ports
  (multi-input joins), zero or multiple trigger nodes and disconnected nodes
  (`runner.ErrUnsupported`).

## Context inheritance and isolation

- Each stage receives its connected upstream output plus the resolved trigger
  context and inherited evidence by default (`sandbox` receives trigger
  evidence; `prompt` inherits trigger context and evidence unless
  `inherit_trigger_context: false` without an explicit `trigger` wire;
  `create_pr` inherits trigger context and receives trigger evidence followed
  by fix evidence).
- `runner.Register` deep-clones blueprints, and every stage request, output and
  run snapshot is deep-cloned. Separate runs of the same blueprint cannot see
  one another's context or mutate the saved definition.

## Supplying handlers and observing runs

Implement `stage.TriggerStage`, `stage.SandboxStage`, `stage.PromptStage` and
`stage.CreatePRStage` (only handlers for stage kinds used by registered
blueprints are required), then pass them to `runner.New`:

```go
bp, err := blueprint.Parse(data)
if err != nil {
	return err
}

r := runner.New(runner.Handlers{
	Trigger:  triggerHandler,
	Sandbox:  sandboxHandler,
	Prompt:   promptHandler,
	CreatePR: prHandler,
}, runner.Options{
	Observer: runner.ObserverFunc(func(ev runner.Event) {
		log.Printf("run=%s stage=%s kind=%s status=%s", ev.Run.ID, ev.NodeID, ev.Kind, ev.RunStatus)
	}),
})

if err := r.Register(bp); err != nil {
	return err
}

results, err := r.Deliver(ctx, incomingEvent)
```

### Delayed completion, failure and cancellation

- **Synchronous stages** return their typed contract value directly and advance
  immediately to ready successors.
- **Pending stages** (for example, a prompt waiting for a root agent and its
  sub-agents to finish) return `runner.ErrPending` or `runner.Pending(reason)`.
  The stage enters `StageWaiting`, the run enters `RunWaiting`, and downstream
  stages stay `StagePending`.
- Call `r.CompleteStage(ctx, runID, nodeID, output)` when the stage finishes.
  Completion advances downstream stages once even if the signal repeats
  (`TransitionResult.Duplicate == true`).
- Call `r.FailStage(ctx, runID, nodeID, cause)` or `r.Cancel(ctx, runID, reason)`
  to halt an active run. Downstream stages (including `create_pr`) are marked
  `StageSkipped` and never invoked, `RunSnapshot.AffectedStage` identifies the
  failed or cancelled stage, and provisioned sandboxes are released once
  in-flight handlers stop.

### Observing runs

- **Pull inspection**: `Deliver`, `CompleteStage`, `FailStage`, `Cancel`,
  `r.Run(runID)`, `r.Runs()` and `r.Wait(ctx, runID)` return immutable
  `runner.RunSnapshot` values with per-stage status, outputs, errors,
  `AffectedStage`, `CleanupErrors` and helper accessors `Stage`, `Trigger` and
  `Proposal`.
- **Push events**: supply `Options.Observer` (or `runner.ObserverFunc`) to
  receive `EventRunStarted`, `EventStageStarted`, `EventStageWaiting`,
  `EventStageSucceeded`, `EventStageFailed`, `EventStageCancelled`,
  `EventStageSkipped`, `EventSandboxReleased` and `EventRunFinished`. Observers
  are always called without holding internal locks, so they may safely call
  `r.Run` or `r.Cancel`.

## Run state lifetime and repeated delivery

`runner.Runner` keeps run state in memory with no hosted service, durable store
or time-based scheduling:

- **Active runs** (`RunRunning`, `RunWaiting`) stay retained until they finish
  (`RunSucceeded`, `RunFailed` or `RunCancelled`). Active runs are never
  evicted and cannot be removed with `Forget`.
- **Completed runs** stay retained in memory for inspection and delivery
  deduplication up to `Options.MaxCompletedRuns` (default
  `DefaultMaxCompletedRuns = 1000`; negative values disable automatic
  eviction). When the limit is exceeded, the oldest completed run is evicted
  first. Call `r.Forget(runID)` or `r.ClearCompleted()` to discard finished
  runs explicitly.
- **Repeated delivery**: while a run for `(blueprintID, event.EventID)` is
  retained (whether active or completed), delivering the same event again
  returns `DeliveryResult.Duplicate == true` with the existing `RunSnapshot`
  without starting another run or re-invoking stages. Once a completed run is
  evicted, forgotten or lost on process restart, its deduplication record ends
  and delivering that event starts a new run.

## Build and test

Requires Go 1.27 or newer. From this directory:

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```

## License

[MIT](../../LICENSE)
