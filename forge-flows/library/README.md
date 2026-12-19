# forge-flows library

Go module: `github.com/r59q/forge-tools/forge-flows/library`.

Defines reusable, credential-free workflow blueprints, the minimal stage
contracts shared between stage implementations and a runner, an event-driven
in-memory scheduler (`runner`), a connector-backed failed-pipeline event
trigger (`trigger`) and an isolated compute sandbox stage (`sandbox`).

`blueprint`, `stage` and `runner` never contact a forge or import other
forge-tools. `trigger` combines `forge-reactor` events, `forge-repositories`
default-branch lookups, `forge-actions` pipeline/job/log reads and
`forge-connector` sessions while keeping domain ownership in each tool.
`sandbox` coordinates `forge-environments` compute sandboxes with
credential-free Git staging through `forge-checkouts` and `forge-connector`,
keeping vendor provider implementations and credentials outside `forge-flows`.

## Packages

| Package     | Use                                                                                     |
| ----------- | --------------------------------------------------------------------------------------- |
| `blueprint` | Acyclic flow graph model, typed input/output ports, YAML/JSON codec and validation.     |
| `stage`     | Shared contracts for run identity, trigger context, evidence, sandboxes, fixes and PRs. |
| `runner`    | Event-driven blueprint matching, scheduling, context inheritance and run state.         |
| `trigger`   | Failed-pipeline event matching, discovery, default-branch verification and log bounds.  |
| `sandbox`   | Process-isolated workspace provisioning, readiness checks, revision verification and release. |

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

## Event trigger and evidence collection (`trigger`)

`trigger.Evaluator` evaluates `blueprint.TriggerConfig` filters without
handling forge credentials or requiring a running scheduler:

- **Default-branch lookup**: delegated to `forge-repositories` (`Get`), so
  repositories whose default branch is not `main` (for example `trunk` or
  `production`) are verified against forge metadata.
- **Pipeline, job and log reads**: delegated to `forge-actions`
  (`GetPipeline`, `ListPipelines`, `ListDefinitions`, `ListJobs`, `ReadJobLog`).
- **Forge access**: supplied through `forge-connector` sessions via
  `trigger.FromConnector(connClient)` (or `trigger.StaticSources` for
  pre-opened sessions and local fakes).

### Supported input paths

`forge-reactor` currently normalizes branch-update and pull-request-opened
webhooks and permits published events. `trigger` supports two real input paths:

1. **Published `forge-reactor` event (`Evaluate`)** with
   `type: "forge.pipeline.completed"`, `origin: "published"` and
   `trigger.PipelineEventData` in `data` (only `pipeline_id` is required; any
   optional fields are cross-checked against forge data and never trusted over
   the forge):

   ```json
   {
     "id": "evt-deploy-fail-9001",
     "type": "forge.pipeline.completed",
     "origin": "published",
     "source": "ci-publisher",
     "connection": "gh-prod",
     "repository": "acme/app",
     "data": {"pipeline_id": "9001"}
   }
   ```

2. **`forge-actions` discovery (`Discover`)** for a trusted
   `trigger.DiscoveryTarget{Connection, Repository}`: scans recent finished
   runs, applies the same default-branch and pipeline checks, and assigns a
   deterministic `EventID` (`forge-actions:<conn>:<repo>:pipeline:<id>[:attempt:<n>]`)
   so repeated scans deduplicate cleanly on redelivery.

`Evaluator` also implements `stage.TriggerStage` (`Resolve`) so a `runner`
cannot be tricked by unverified `TriggerContext` claims (such as a forged
`DefaultBranch: true`).

See [trigger/example_test.go](trigger/example_test.go) for runnable examples of
both `Evaluate` and `Discover`.

### Verification, bounded logs and untrusted data

- Nonmatches (unrelated events, other branches or pipelines, successful or
  unfinished runs, and unverifiable or conflicting identities) return
  `Result{Matched: false, Reason: ...}` without requesting job logs or
  scheduling work.
- Matched runs preserve `EventID` and `Identity.DeliveryKey` for redelivery
  handling, identify the verified repository, branch, run and tested commit,
  and populate `stage.TriggerContext.Pipeline.Jobs` plus bounded log evidence.
- Job logs are treated as untrusted external data: ANSI escapes, control
  characters and Unicode bidirectional overrides are stripped, excerpts are
  tail-bounded per job and across the run (`DefaultMaxLogJobs`,
  `DefaultMaxJobLogBytes`, `DefaultMaxTotalLogBytes`), and every log line in
  `stage.Evidence.Summary` is prefixed with `| ` under an explicit untrusted
  banner.
- `Result.Evidence` and `stage.TriggerContext.Evidence` distinguish
  **complete** logs, **truncated** logs (`Truncated: true` for either
  forge-actions' 1 MiB cap or local byte bounds) and **missing** data (404,
  410 expired, proxy-blocked redirect `ErrUnsupported`, empty logs, empty job
  lists or budget omissions). Upstream connector or forge errors (such as 5xx
  or 429) are returned as errors.

### Owning-tool capability gaps

Observed gaps are scoped to their owning tools independently of `forge-flows`:

- **`forge-reactor`**: Native webhook normalization currently covers only
  `forge.branch.updated` and `forge.pull_request.opened`, and polling covers
  Forgejo branch heads. Adding native pipeline-completion webhook normalization
  (GitHub/Forgejo `workflow_run`, GitLab pipeline hooks) or pipeline-run
  polling would let any consumer subscribe to completed pipeline events without
  an external publisher or separate discovery loop.
- **`forge-actions`**:
  - GitHub `decodePipeline` currently populates `Pipeline.Name` from
    `display_title` (often a commit message) ahead of workflow `name`, and
    `ListDefinitions` is implemented only for GitHub (`ErrUnsupported` on
    GitLab and Forgejo). Exposing workflow/definition name separately from run
    title and adding definition listing for Forgejo/GitLab would let callers
    match configured pipelines across forges without extra lookups.
  - `ListJobs` and `ReadJobLog` read the latest pipeline attempt. Supporting
    attempt-scoped job and log reads would let callers retrieve evidence for a
    failed attempt even after a newer re-run starts.
  - `ReadJobLog` reads from the start up to 1 MiB and reports proxy-blocked
    external log redirects as `ErrUnsupported`. Supporting tail-bounded log
    reads or distinguishing redirect-blocked errors would help log consumers
    retrieve failure tails reliably.

## Isolated sandbox provisioning (`sandbox`)

`sandbox.Provisioner` implements `stage.SandboxStage` (`Prepare` and `Release`)
by combining `forge-environments` rented compute with credential-free Git
revision staging so untrusted agent runs execute inside a dedicated,
process-isolated sandbox at the exact triggered commit.

### Isolation boundary and provider requirements

`forge-checkouts` provides isolated Git metadata on one host, not OS or process
isolation. A detached checkout alone is rejected: `sandbox.Provisioner` requires
a `forge-environments` `Broker` (or compatible `EnvironmentBroker`) backed by a
vendor provider registered outside `forge-flows`:

- **Capabilities**: the selected vendor must support `Create`, `Inspect`,
  `Delete` and `Workload` (`environments.WorkloadRunner`).
- **Declared process isolation**: `Inspect` must report a recognized isolation
  boundary in `Details["class"]` or `Details["isolation"]`:
  - container/namespace isolation: `container`, `sysbox` or `sandbox`
    (`IsolationContainer`),
  - VM/microVM isolation: `vm`, `linux-vm`, `microvm`, `hardware-vm`,
    `firecracker` or `kata` (`IsolationVM`).
  Undeclared, host-local, detached, worktree or conflicting metadata fails
  `Prepare` with `sandbox.ErrMissingIsolation` and deletes the created resource.
  Set `Options.RequiredIsolation = sandbox.IsolationVM` when container
  isolation is insufficient.
- **Sandbox image/snapshot**: must include `git` and POSIX `sh` and permit
  writing under `Options.WorkDirRoot` (default `forge-flows/runs` under the
  sandbox working directory).
- **Boundary enforcement**: vendor provider packages (such as
  `forge-environments/library/daytona`) and provider API keys stay outside
  `forge-flows`, enforced by `.golangci.yml`.

### Required setup and credential-free revision transfer

Wire `forge-environments` and a `sandbox.RevisionSource` in the calling host or
service:

1. **Connected repositories (production)**: construct a `checkouts.Manager`
   with `sandbox.ResolveFromConnector(connClient)` and wrap it in
   `sandbox.NewCheckoutsSource(mgr)`. On `Prepare`, `CheckoutsSource` fetches
   the triggered revision through `forge-connector`'s authenticated Git proxy
   into a short-lived `checkouts.Isolated` staging copy, verifies the exact
   commit SHA, packages a credential-free Git bundle with host Git hooks and
   global config disabled, and immediately removes the staging copy.
2. **Local repositories (tests and local dev)**: pass
   `sandbox.NewLocalSource(map[string]string{"owner/repo": path})`, which reads
   commits via a disposable shared bare clone without modifying the caller's
   repository.

`Provisioner.Prepare` uploads the bundle via `Broker.RunWorkload`, initializes a
fresh remote-free Git repository inside a run-specific directory, checks out
detached `HEAD` at `Trigger.Commit`, deletes the staged bundle, and verifies
`git rev-parse --verify HEAD` matches `Trigger.Commit` (`ErrRevisionMismatch`
otherwise). Neither `SandboxRef` nor the sandbox `.git/config` or environment
ever receives forge credentials or connector URLs.

See [sandbox/example_test.go](sandbox/example_test.go) for a runnable example
using `fakeprovider` and a disposable local repository.

### Handle lifetime, ownership and cleanup

- **Concurrent separation**: every `Prepare` allocates its own compute resource
  and run-specific workspace path (`<WorkDirRoot>/<run>-<node>-<id>`).
- **Readiness and partial failure**: `Prepare` polls `Broker.Inspect` until the
  resource is `running` and verified isolated (bounded by `ReadyTimeout`), then
  runs in-sandbox checkout/probe checks. Any failure or cancellation after
  `Broker.Create` deletes only that partially provisioned resource with
  `context.WithoutCancel` and returns a zero `SandboxRef`.
- **Keep-alive and release**: a prepared sandbox stays valid until the caller
  (or `runner.Runner` on run completion, failure or cancellation) calls
  `Release(ctx, run, ref)`. `Release` verifies `forge-flows/run-id` ownership
  (both in memory and against `Broker.Get` labels after restarts), is
  idempotent, and refuses to delete sandboxes owned by other runs or unrelated
  broker resources (`ErrOwnershipMismatch`).
- **Tool ownership**: `forge-connector` owns forge auth and Git proxy routes;
  `forge-checkouts` owns host-side bare caches and staging copies;
  `forge-environments` (`Broker` and `Reclaimer`) owns vendor rentals, failed
  creation recovery and TTL expiration; `forge-flows/sandbox` owns run-scoped
  coordination, isolation checks, exact-revision checkout and explicit release.

### Independent provider limitations

- **`forge-environments` staged file limit**: `WorkloadInput.Files` is capped
  at `environments.MaxWorkloadFileBytes` (16 MiB). Repositories whose Git
  bundle exceeds that limit fail with `sandbox.ErrBundleTooLarge` until
  `forge-environments` supports larger or streaming artifact transfer.
- **`forge-environments` Daytona provider**: rejects non-empty `Spec.Profile`
  (sizes come from `Image`/snapshot), reserves `forge-tools/`, `daytona.io/`
  and `daytona/` label prefixes (which `sandbox` avoids by using
  `forge-flows/`), defaults to Sysbox containers (use a `linux-vm` snapshot and
  `RequiredIsolation: sandbox.IsolationVM` if VMs are required), and auto-stops
  after 15 idle minutes unless `AutoStopMinutes: 0` is configured on the
  provider.
- **Git servers and `forge-checkouts`**: servers that reject raw commit SHA
  fetches require `Trigger.Branch` so `CheckoutsSource` can fetch
  `refs/heads/<branch>` and verify the exact commit from that history; commits
  no longer reachable from the branch fail with `ErrRevisionMismatch`.
  `forge-checkouts` keeps bare caches across staging removals and does not
  fetch submodules or Git LFS objects automatically.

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
