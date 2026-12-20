# forge-flows library

Go module: `github.com/r59q/forge-tools/forge-flows/library`.

Defines reusable, credential-free workflow blueprints, the minimal stage
contracts shared between stage implementations and a runner, a runnable Go
entry point (`flows`) that wires every stage together, an event-driven
in-memory scheduler (`runner`), a connector-backed failed-pipeline event
trigger (`trigger`), an isolated compute sandbox stage (`sandbox`), a
`forge-agents`-backed prompt stage (`prompt`) and a pull request creation
stage (`createpr`).

`blueprint`, `stage` and `runner` never contact a forge or import other
forge-tools. `trigger` combines `forge-reactor` events, `forge-repositories`
default-branch lookups, `forge-actions` pipeline/job/log reads and
`forge-connector` sessions while keeping domain ownership in each tool.
`sandbox` coordinates `forge-environments` compute sandboxes with
credential-free Git staging through `forge-checkouts` and `forge-connector`,
keeping vendor provider implementations and credentials outside `forge-flows`.
`prompt` runs prepared instructions through `forge-agents` in a supplied
sandbox workspace, waits for the full agent tree to settle, and verifies the
resulting fix while keeping agent execution, credentials, permissions and
delegation in `forge-agents` and pull request creation separate in `create_pr`.
`createpr` extracts verified workspace changes without running host Git inside
untrusted copies, publishes them onto a distinct source branch through
`forge-code`, and opens a pull request through `forge-changes` using
`forge-connector` access without ever merging.

## Packages

| Package     | Use                                                                                     |
| ----------- | --------------------------------------------------------------------------------------- |
| `flows`     | Runnable Go entry point wiring event sources, blueprints, scheduler and all stages.     |
| `blueprint` | Acyclic flow graph model, typed input/output ports, YAML/JSON codec and shared fixture. |
| `stage`     | Shared contracts for run identity, trigger context, evidence, sandboxes, fixes and PRs. |
| `runner`    | Event-driven blueprint matching, scheduling, context inheritance and run state.         |
| `trigger`   | Failed-pipeline event matching, discovery, default-branch verification and log bounds.  |
| `sandbox`   | Process-isolated workspace provisioning, readiness checks, revision verification and release. |
| `prompt`    | Prepared prompt execution through `forge-agents`, full-tree waiting and fix verification. |
| `createpr`  | Verified fix handoff via `forge-code` branch writes and `forge-changes` PR creation.    |

## Running a flow (`flows`)

`flows.Runner` wires the scheduler (`runner`), failed-pipeline trigger
(`trigger`), isolated sandbox provisioner (`sandbox`), agent prompt stage
(`prompt`) and pull request stage (`createpr`) into one consumable Go entry
point. Register a blueprint once and feed incoming events without manually
advancing stages:

```go
// 1. Supply forge access via forge-connector (or flows.StaticSources offline).
coMgr, err := checkouts.New(ctx, checkoutRoot, checkoutStore, sandbox.ResolveFromConnector(connClient))

// 2. Construct the runner with caller-owned broker, checkouts and agent manager.
//    Vendor providers (such as Daytona) are registered on envBroker outside forge-flows.
flowRunner, err := flows.New(flows.Config{
	Connector: connClient,
	Broker:    envBroker,    // *environments.Broker with process-isolated vendor providers
	Checkouts: coMgr,        // *checkouts.Manager (or set Revisions for local/custom Git sources)
	Agents:    agentManager, // *agent.Manager (or set SandboxBinder for remote sandboxes)
	Trigger: flows.TriggerConfig{
		TrustedSources: []trigger.TrustedSource{
			{ID: "gh-webhooks", Connection: "gh-prod", Forge: forgeauth.GitHub},
		},
	},
	Sandbox: flows.SandboxConfig{
		RequiredIsolation: sandbox.IsolationContainer,
	},
	Runner: runner.Options{
		Observer: runner.ObserverFunc(func(ev runner.Event) {
			log.Printf("run=%s stage=%s kind=%s status=%s", ev.Run.ID, ev.NodeID, ev.Kind, ev.RunStatus)
		}),
	},
})

// 3. Load the shared deployment-failure-fix fixture (or RegisterFile / RegisterBytes).
if _, err := flowRunner.RegisterDeploymentFailureFix(); err != nil {
	return err
}

// 4. Process events from any EventSource (for example a forge-reactor consumer),
//    a single reactor.Event via ProcessEvent, or forge-actions via Discover.
summary, err := flowRunner.Consume(ctx, eventSource)
```

When `Config.Broker` is provided, `flows.New` automatically defaults:

- `prompt` fix inspection to `prompt.NewWorkloadGitInspector(cfg.Broker, ...)`
  so workspace Git inspection runs inside the sandbox rather than on the host,
- `createpr` change extraction to `createpr.NewWorkloadExtractor(cfg.Broker, ...)`
  so host Git never runs against untrusted copies, and
- `createpr` agent-tree verification to `createpr.NewAgentTreeVerifier(cfg.Agents)`
  when `Config.Agents` is supplied.

### Reproducible offline invocation

[flows/example_test.go](flows/example_test.go) runs the unmodified shared
`deployment-failure-fix.yaml` blueprint through all real stage implementations
with fakes only at the external forge HTTP/Git, compute vendor and agent CLI
boundaries. From `forge-flows/library/`:

```sh
go test -v ./flows -run ExampleRunner
go test -race ./flows
```

No live forge accounts, provider tokens, model keys or running services are
required.

### Tool boundaries

`forge-flows` owns only blueprint definitions, stage contracts and run
coordination. Every other tool keeps ownership of its domain, clients and
credentials:

| Tool                 | Owned responsibility                                                              |
| -------------------- | --------------------------------------------------------------------------------- |
| `forge-connector`    | Forge authentication, REST sessions and Git smart-HTTP proxy routes.              |
| `forge-reactor`      | Durable event ingestion, webhook/poll normalization and delivery to consumers.    |
| `forge-repositories` | Canonical repository lookup and authoritative default-branch metadata.            |
| `forge-actions`      | Pipeline run verification, job overviews and job log reads.                       |
| `forge-checkouts`    | Host bare caches and short-lived isolated staging checkouts.                      |
| `forge-environments` | Compute sandbox rentals, vendor providers, workload execution and reclamation.    |
| `forge-agents`       | Agent CLI adapters, credentials, transcripts, permissions and MCP sub-agents.     |
| `forge-code`         | Commit creation and compare-and-swap branch ref updates over smart HTTP.          |
| `forge-changes`      | Pull/merge request listing and creation (never merging).                          |

### Provider and fixture limitations

Running the shared [deployment-failure-fix.yaml](blueprint/testdata/deployment-failure-fix.yaml)
fixture against live providers requires noting these boundaries:

- **Event origin (`forge-reactor`)**: the fixture sets `origins: [webhook, poll]`,
  which matches `flows.Runner.Discover` (`poll`) and future native pipeline
  webhooks (`webhook`). Until `forge-reactor` normalizes native pipeline
  completion webhooks, published `forge-reactor` events (`origin: published`)
  require adding `"published"` to `filter.origins` (or omitting `filter.origins`).
- **Daytona sandbox config (`forge-environments`)**: the fixture sets
  `vendor: daytona` and `profile: standard`. The Daytona provider rejects
  non-empty `Spec.Profile` (sizes come from `Image`/snapshot) and auto-stops
  after 15 idle minutes unless `AutoStopMinutes: 0` is configured; clear
  `profile` on the loaded blueprint copy before registering against live Daytona.
- **Remote agent execution (`forge-agents`)**: `executor.Local` and
  `workspace.Local` run on the host. Executing agent CLIs inside remote
  `forge-environments` sandboxes requires a sandbox-scoped `prompt.SandboxBinder`.
- **Transfer and write limits**: Git bundles into sandboxes are capped at
  16 MiB (`environments.MaxWorkloadFileBytes`), extracted single-file blobs at
  700 KiB (`createpr.MaxWorkloadBlobBytes` under the 1 MiB stdout cap), and
  `forge-code` writes support unsigned SHA-1 commits on same-repository branches.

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

## Prepared prompt execution and full-tree waiting (`prompt`)

`prompt.Stage` implements `stage.PromptStage` (`Execute`) and also provides
non-blocking `Start` / `Execution` (`Poll`, `Wait`, `Cancel`) so callers can
drive a prompt stage either synchronously, asynchronously with `runner.Pending`
and `CompleteStage`/`FailStage`, or standalone with a supplied `stage.SandboxRef`
and fake `forge-agents` sessions independently of `runner.Runner`.

### `forge-agents` integration and untrusted evidence

- **Ownership**: `forge-agents` owns client CLI invocation, credentials,
  transcripts, permission enforcement (`read_only`, `edit`, `full`), `ask_user`
  input waits and MCP child delegation (`spawn_agent`, `wait_agents`,
  `stop_agent`). `prompt` never spawns CLIs directly, never stores credentials
  and never opens pull requests.
- **Trusted configuration only**: `agent.Spec` (`Client`, `Model`, `Effort`,
  `Policy`, `AllowedModels`, `Workspace`) is resolved strictly from
  `blueprint.PromptConfig`, `prompt.Options` and the supplied `stage.SandboxRef`
  (or `SandboxBinder`). Trigger metadata, job summaries, logs and inherited
  evidence cannot alter permissions, model selection or workspace boundaries.
- **Untrusted evidence framing**: `prompt.RenderPrompt` places trusted workspace
  context and the authored prompt ahead of an explicit
  `BEGIN/END UNTRUSTED TRIGGER AND EVIDENCE DATA` block. ANSI escape sequences,
  control characters and Unicode bidirectional overrides are stripped, single-line
  metadata fields collapse line breaks, and every evidence summary line is
  prefixed with `| ` so untrusted text cannot forge closing delimiters. Rendered
  prompts are bounded by `Options.MaxPromptBytes` (default `192 KiB`, below
  `agent.DefaultMaxEventBytes`).

### Whole-tree completion and duplicate safety

`prompt.Execution` decides completion from the full agent tree (`Get`, `List` by
root and root `Transcript`), not from partial messages or a bare `idle` state:

- **Pending phases**: stays `StatePending` while the root is `created`,
  `running`, `waiting_input` or `waiting_children`, while any awaited descendant
  is `running`, `waiting_input` or `waiting_children`, and during automatic
  parent continuation turns.
- **Idle-with-error and non-success results**: an `idle` root with
  `ResultStatus` of `error`, `limit` or empty fails with `prompt.ErrAgentFailed`;
  `timeout` or tree time-budget exhaustion fails with `prompt.ErrTimeout`;
  `cancelled`, `stopped`, root deletion or a cancelled parent continuation
  (`waiting_children` → `idle` without a new turn, or child work finishing after
  the root's last `result` event) settles with `prompt.ErrCancelled` /
  `prompt.ErrAgentFailed` and stops remaining descendants.
- **Timeouts and cancellation**: stage timeouts (`TimeoutMinutes` /
  `Options.DefaultTimeout`) and caller context cancellation call
  `AgentManager.Stop` on the root agent (which cascades to all descendants)
  before returning `ErrTimeout` or `ErrCancelled` (wrapping `context.Canceled`
  so `runner.Runner` marks the run `RunCancelled` and skips `create_pr`).
- **Idempotent settlement**: concurrent or repeated `Poll` notifications execute
  `FixInspector.Inspect` at most once and return the cached terminal `Status`
  with `Duplicate == true`.

### Required workspace capabilities and fix verification

To execute a prompt stage inside a provisioned sandbox:

1. **Workspace binding (`SandboxBinder` or `Options.Agents`)**:
   - The `forge-agents` `workspace.Provider` must accept `workspace.KindPath`
     for `stage.SandboxRef.WorkDir` (an absolute directory path inside the
     sandbox). For `workspace.Local`, `WorkDir` must fall under `Local.Roots`.
   - The sandbox must contain the configured agent CLI binary, write permissions
     for `edit`/`full` modes, a writable `RunDir` for per-turn MCP/settings
     files, and loopback connectivity to `forge-agents`'s scoped MCP server.
   - Child delegation workspace modes map onto the sandbox workspace: `shared`
     reuses `SandboxRef.WorkDir`, `none` requires scratch-directory support on
     `workspace.Provider`, and `checkout` requires `workspace.Checkouts`
     configured against the sandbox repository.
2. **Fix inspection (`FixInspector`)**:
   - After the agent tree succeeds, `prompt` verifies that the sandbox workspace
     remains descended from `SandboxRef.BaseCommit` and produced a usable fix
     tied to `SandboxRef.ID` and `SandboxRef.WorkDir` (`ErrFixInvalid` when
     unmodified or on an unrelated revision).
   - `prompt.NewLocalGitInspector` inspects host-accessible Git sandboxes
     directly with hooks and global Git config disabled;
     `prompt.NewWorkloadGitInspector(broker, prefix)` runs the same Git check
     inside remote `forge-environments` sandboxes via `Broker.RunWorkload`.
   - Because `forge-agents` never commits or pushes and `policy_mode: edit`
     forbids shell commands, both built-in inspectors capture uncommitted edits
     or detached-`HEAD` / base-branch commits onto a local fix branch (never
     pushing or accessing remotes) and emit a `stage.EvidenceWorkspace` entry
     referencing `HeadCommit` and `WorkDir`.

See [prompt/example_test.go](prompt/example_test.go) for a standalone example
using simulated agent sessions with no model account.

### Current `forge-agents` integration limits

- **Per-agent sub-agent limits**: `forge-agents` currently enforces
  `MaxChildren`, `MaxTreeAgents` and `MaxDepth` on `agent.Bounds`
  (manager-wide) rather than `agent.Limits` (per-agent). Hosts enforcing
  blueprint `PromptConfig.MaxSubagents` configure those bounds per sandbox
  through `SandboxBinder`.
- **Remote sandbox execution bridge**: `forge-agents/library/executor.Local` and
  `workspace.Local` execute processes on the local host. Driving CLIs inside
  remote `forge-environments` containers or VMs requires a sandbox-scoped
  `executor.Executor` and `workspace.Provider` (or a sandbox-hosted
  `forge-agents` manager) supplied via `SandboxBinder`.

## Pull request creation and fix handoff (`createpr`)

`createpr.Stage` implements `stage.CreatePRStage` (`Create`) and also provides
`CreateFromPrompt(ctx, req, prompt.Status)` to enforce completed agent-tree
checks directly against a `prompt` outcome before touching the forge. No merge
is ever requested.

### Trusted handoff and safety guarantees

- **No host Git in untrusted copies**: `createpr` never runs host Git against a
  sandbox or isolated checkout. `createpr.NewWorkloadExtractor(broker, ...)`
  reads the verified `base..head` tree diff and blobs **inside** the isolated
  `forge-environments` sandbox via `Broker.RunWorkload`, parses the output
  strictly as data, and hands validated `[]code.FileChange` entries to
  `forge-code` (`CreateCommit`). Callers whose commit was already transferred
  onto the forge via another trusted path can return
  `ExtractedFix{PublishedOnForge: true}` to publish the branch ref via
  `forge-code` (`UpdateRefs`) after verifying ancestry and a non-empty diff.
- **Verification before writes**: absent, empty (`HeadCommit == BaseCommit` or
  empty diff), unfinished, failed, timed-out or cancelled fixes
  (`ErrFixNotReady`, `ErrEmptyFix`), live unfinished agent trees
  (`NewAgentTreeVerifier`), mismatched repositories, missing target branches,
  missing base revisions, forged default-branch claims and mismatched
  `ChangedFiles` or workspace evidence (`ErrMismatch`) all fail before any
  branch write or PR call.
- **Target branch protection**: the published source branch must be valid and
  distinct from both the target branch and the triggering branch. All branch
  creates use compare-and-swap with `Old: code.ZeroOID`, so existing target,
  default or unrelated branches are never overwritten (`ErrBranchConflict`).
- **Branch-before-PR gating**: rejected pushes (`ErrBranchRejected` /
  `code.ErrRejected`), missing write capabilities (`ErrUnsupported`), proxy
  push denials (`forgehttp.ErrNotFound`), branch conflicts (`ErrBranchConflict`)
  and uncertain branch pushes (`ErrBranchUncertain`) all stop before
  `forge-changes` is called.
- **Idempotency and error identity**: deterministic branch names, commit
  timestamps, and `Forge-Flows-*` commit trailers allow retries after repeated
  delivery or uncertain push/PR failures to detect a matching already-landed
  branch and reuse an existing open PR for `(source, target)` without blindly
  creating duplicate proposals. Every branch or proposal failure returns a
  `*createpr.PublishError` preserving `Connection`, `Repository`,
  `SourceBranch`, `BranchRef`, `TargetBranch`, `BaseCommit`, `HeadCommit`,
  `ExistingCommit`, `BranchCreated` and `BranchUncertain` so operators can
  inspect any branch already created.

See [createpr/example_test.go](createpr/example_test.go) for a runnable example
using a local Git fixture and fake forge APIs.

### Required capabilities and unsupported cases

To publish fixes with `createpr`:

- **`forge-connector`**: the triggering `Connection` must supply both an open
  `Session` (for `forge-code` reads and `forge-changes` list/create) and a
  `Git` remote (`Source.Git != nil`) with proxy `AllowGitPush` enabled; missing
  `Source.Git` fails with `ErrUnsupported` and disabled proxy push fails with
  `forgehttp.ErrNotFound` at the branch step.
- **`forge-code`**: requires SHA-1 repositories (SHA-256 commits fail with
  `ErrUnsupported`), rebuildable base directory trees on the forge, content
  within `MaxWriteBytes` (default 64 MiB), and repositories that allow unsigned
  branch pushes (signed-commit branch rules or hook refusals fail with
  `ErrBranchRejected` / `code.ErrRejected`).
- **`forge-changes`**: supports same-repository proposals on GitHub, GitLab and
  Forgejo (`List` and `Create`). Cross-repository/fork PRs are not supported.
- **`forge-environments` (`WorkloadExtractor`)**: the sandbox must remain
  available until `create_pr` finishes extracting changes (guaranteed by
  `runner.Runner`), include `git`, `sh` and `base64`, and keep individual file
  blobs within `MaxWorkloadBlobBytes` (700 KiB per file after base64 overhead
  under `environments.MaxWorkloadOutputBytes`).

### Independent owning-tool capability gaps

Observed gaps belong to their owning tools independently of `forge-flows`:

- **`forge-code`**: `CreateCommit` builds one unsigned SHA-1 commit from
  `[]FileChange`, and `UpdateRefs` only updates refs to commits already on the
  forge. Preserving multi-commit local histories, commit signatures or SHA-256
  repositories would require a dedicated object/pack/bundle push capability and
  SHA-256 write support in `forge-code`.
- **`forge-environments`**: `WorkloadResult.Stdout` is capped at
  `environments.MaxWorkloadOutputBytes` (1 MiB) with no streaming file or
  artifact download API on `Broker`. Extracting larger files or Git bundles
  from remote sandboxes requires a streaming artifact read API in
  `forge-environments`.
- **`forge-checkouts`**: isolated copies intentionally exclude pushing and
  forbid running host Git in the copy; its shadow reader exposes `Inspect` and
  `ReadDiff` (capped at 8 MiB, excluding untracked files and committed tree
  exports) rather than a trusted commit/bundle transfer into a host-owned
  repository.
- **`forge-changes`**: `List` filters by `State`, `Author` and `Draft`, not by
  `SourceBranch` or `TargetBranch` server-side, so idempotent open-PR lookups
  page through open proposals on the repository.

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
