# forge-agents library

Runs headless agent sessions over the Antigravity, Claude Code, Codex and Gemini CLIs,
as a Go library. It has no dependencies beyond the standard library.

| Package      | What it holds                                                                           |
| ------------ | --------------------------------------------------------------------------------------- |
| `agent`      | The manager: agents, their trees and turns, input requests, bounds and the store.       |
| `adapter`    | The client interface, policies, and `agy`, `claude`, `codex` and `gemini` adapters.     |
| `transcript` | The events every adapter produces.                                                 |
| `workspace`  | Scratch, path and checkout workspaces, behind a provider interface.                |
| `credential` | Private client setup, provider hooks and per-turn credential selection.            |
| `executor`   | The executor interface and `Local`, which runs processes on this host.             |
| `mcp`        | The scoped MCP tool server for input requests and child sessions.                   |
| `redact`     | Masks credential values in events, raw output and errors.                          |

## Build and test

Requires Go 1.27 or newer. From this directory:

```sh
go vet ./...
go test -race ./...
```

No test calls a model. Adapter tests replay hand-built client output from
`adapter/testdata/<client>/*.jsonl` and compare the events with the
`.golden.json` files next to them; run `go test ./adapter -update` to
rewrite those. Manager tests run fake CLI scripts, including scripts that
make MCP calls.

## Use

```go
const claudePath = "/usr/local/bin/claude"
neutralEnv := []string{"PATH=" + os.Getenv("PATH")}
keys, err := credential.Open("/var/lib/agents/credentials", map[string]credential.Client{
	"claude": {KeyEnv: "ANTHROPIC_API_KEY", Provider: claude.NewProvider(claudePath, neutralEnv), AdapterEnv: []string{"MCP_TOOL_TIMEOUT"}},
}, os.Getenv)
if err != nil {
	return err
}
m, err := agent.Open(ctx, agent.Config{
	Credentials: keys,
	Store:       agent.NewMemoryStore(),
	Clients:     map[string]agent.Client{"claude": {Adapter: claude.Adapter{}, Path: claudePath}},
	Executor:    executor.Local{},
	Workspaces:  workspace.Local{ScratchDir: "/var/lib/agents/scratch"},
	Env:         neutralEnv,
	RunDir:      "/var/lib/agents/run",
})
a, err := m.Create(ctx, agent.Spec{Client: "claude", Policy: adapter.Policy{Mode: adapter.ModeEdit}})
a, err = m.Send(ctx, a.ID, "Write a haiku to haiku.txt")
err = m.Watch(ctx, a.ID, 0, func(e transcript.Event) error { fmt.Println(e.Kind, e.Text); return nil })
```

`Watch` sends the transcript from a sequence number, then each new event,
until the agent is stopped or failed or the context ends. `Transcript`
reads a page, and `Output` the raw output of one of the latest turns.

## Agents

An agent is created in `created`. Each `Send` starts a turn: the agent is
`running` while the client process runs, `waiting_input` while it waits
for an answer, and `idle` once the turn ends. A turn ends with a `result`
event whose status is `success`, `error`, `cancelled`, `timeout`, `stopped`
or `limit`. Errors and timeouts leave the agent `idle`, with `Error` set,
so the conversation can go on. `Cancel` kills the process and returns the
agent to `idle`; `Stop` kills it and stops the agent for good. An agent
whose transcript is full ends `failed`.

When the manager opens, it ends turns a previous run left in progress with
an `error` result and returns their agents to `idle`. A parent already
in `waiting_children` can continue with those results. See the
[delegation tools](../README.md#delegating-work).

## Clients

Each turn runs one client process in the workspace, with the prompt on
standard input. Later turns resume the session the client reported.

| Client      | Command                                                               | Permissions                                                                 |
| ----------- | --------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Antigravity | `agy --input-format text --output-format stream-json --conversation`  | Per-turn `--settings` rules and mode flags, decided up front                |
| Claude Code | `claude -p --output-format stream-json --resume`                      | `read_only`, `edit` or `full`; with `ask`, the user decides                 |
| Codex       | `codex exec --json`, then `codex exec resume`                         | The sandbox from the mode, decided up front                                 |
| Gemini CLI  | `gemini --output-format stream-json --resume`                         | The approval mode from the mode, decided up front                           |

Every client gets the `ask_user` tool over MCP, which records an
`input_request` and waits for `Manager.Answer`. With `Policy.Ask`, Claude
Code's permission prompts go to the `approve` tool the same way. Antigravity,
Codex and Gemini CLI cannot pause for permission headlessly, so they reject
`ask`. The MCP server listens on loopback, and each turn has its own token.

### Antigravity CLI (`agy`)

Verified against `agy` `1.5.31` (Google build `6688508300099584`).

- **Headless invocation and resume**: In `1.5.31`, `--print` (`-p`, `--prompt`)
  takes an inline prompt string and ignores standard input (`--print -` sends
  literal `"-"`). The adapter omits `--print` and runs
  `agy --input-format text --output-format stream-json --disable-slash-commands`
  so prompts are read verbatim from standard input without triggering slash
  commands. Resumed turns pass `--conversation <id>` (alias `--resume`) using
  the captured `conversation_id`; initial turns never pass `--conversation` or
  `--continue`, and unknown IDs fail instead of resuming another session.
- **Models and reasoning effort**: `--model` takes a model slug (empty uses
  the CLI default). `--effort` accepts `none`, `low`, `medium`, `high`, `xhigh`
  or `max` (empty uses the model default). Per-model effort availability depends
  on the active account or API catalog (for example, Orchestrator models have
  fixed effort); `agy` exits with an `ERROR` result on unsupported model/effort
  combinations.
- **Policies and limitations**: Headless `agy` auto-denies actions that need
  approval rather than pausing, so `Policy.Ask` is rejected. A per-turn
  `--settings` file merges over `$HOME/.gemini/antigravity-cli/settings.json`
  without saving to disk and pins `agentMode`, `toolPermission`,
  `allowNonWorkspaceAccess`, `enableTerminalSandbox: false` and explicit
  `permissions` rules:
  - `read_only`: `request-review` with `write_file(*)`, `command(*)`,
    `read_url(*)` and `execute_url(*)` denied.
  - `edit`: `--mode accept-edits` with `request-review`, non-workspace access
    disabled, and `command(*)`, `read_url(*)` and `execute_url(*)` denied.
    In `1.5.31`, `accept-edits` still permits file tools to write to the OS
    temp directory in addition to the workspace.
  - `full`: `--dangerously-skip-permissions` (`always-proceed`, non-workspace
    access enabled).
  - `agy 1.5.31` has no `--disallowedTools` flag for built-in tools such as
    `ask_question` or `search_web`. Headless `ask_question` immediately returns
    `"User Skipped"` without blocking, so supervisor questions go only through
    the scoped `forge-agents` MCP `ask_user` tool.
- **Scoped MCP**: `agy 1.5.31` has no `--mcp-config` flag and rejects
  `mcpServers` in `--settings`. The adapter writes the per-turn endpoint,
  bearer header, `timeoutSeconds` and eager tool allowlist (`ask_user` and
  child delegation tools, excluding `approve`) to
  `<runDir>/.agents/mcp_config.json` (mode `0600`), passes `--add-dir <runDir>`
  and denies `read_file(<runDir>)` in `--settings`. Under `full`, unsandboxed
  shell commands run as the same OS user and still inherit OS-level file
  visibility, matching the other adapters' run-directory files.
- **Stream events**: `stream-json` emits `init`, `step_update` and `result`
  lines and does not include model thinking text in `1.5.31`. Because
  `result.usage` is cumulative across turns in a conversation, the adapter
  sums per-step usage for the turn (including `cache_read_tokens` in
  `InputTokens`, as `agy` reports uncached input separately) and falls back to
  `result.usage` only on single-turn streams without step usage.

## Workspaces

`workspace.Local` prepares:

- `scratch`: a new empty directory, removed with the agent.
- `path`: an existing directory inside one of `Roots`.
- `checkout`: a new worktree from `Checkouts`, of a repository at a
  reference; an empty reference is the default branch. The checkout ID is
  kept on the agent. Deleting the agent keeps the checkout unless removal
  is asked for, and forge-checkouts refuses to remove one with
  uncommitted changes.

## Limits

`Bounds` limit the manager, and `Limits` one agent, never above the bounds:

| Bound            | Default | When reached                                       |
| ---------------- | ------- | -------------------------------------------------- |
| `MaxAgents`      | 100     | `Create` fails with `ErrLimit`.                    |
| `MaxRunning`     | 4       | `Send` fails with `ErrLimit`.                      |
| `MaxEvents`      | 10000   | The turn ends with a `limit` result, agent failed. |
| `MaxEventBytes`  | 256 KiB | Event text and input are cut, marked `truncated`.  |
| `MaxLineBytes`   | 4 MiB   | The line is skipped, with an `error` event.        |
| `MaxOutputBytes` | 4 MiB   | Raw output is cut, marked `truncated`.             |
| `KeepOutputs`    | 10      | Older turns lose their raw output.                 |
| `TurnTimeout`    | 1h      | The turn ends with a `timeout` result.             |
| `MaxDepth`       | 2       | A deeper child fails to start.                     |
| `MaxChildren`    | 4       | The parent cannot add another direct child.        |
| `MaxTreeAgents`  | 16      | The tree cannot add another agent.                  |
| `TreeTimeout`    | 24h     | The shared deadline expires.                       |
| `MaxTreeTokens`  | 2000000 | Reported input and output exhaust the tree budget. |

Tree size counts existing records, including stopped agents. The tree's
clock starts at its first turn and continues between turns. The deadline
and reported tokens are stored with the root. Token use is enforced when
the client reports it, which may be at the end of a turn.

## Credentials

Pass the same `credential.Runtime` to setup handlers and `agent.Config.Credentials`.
Register each enabled client with its deployment key variable, trusted MCP
environment names and authentication provider. Provider hooks receive a private
home for verification, native sign-in and execution. They must force the
requested billing method and supply redaction values for sensitive CLI output.

Attach verified operator authority and a stable, non-secret subscriber ID
using `credential.WithCaller`. The runtime verifies candidate keys in a fresh
home. Saving a verified key also selects it for future agents. Removing the
key preserves that selection. Operators can explicitly restore the deployment
default with `SelectKeySource`. Native sign-in progress is scoped to the
operator's subscriber profile.

Set `agent.Spec.Source` to `credential.Environment`, `Saved` or `Account`.
Omitting it selects the configured shared key. The agent stores the source
and account owner, and each turn resolves its current material. Account turns
and answers require that subscriber. Children inherit the source. Account
delegation stays on the selected client. A continuation uses the authority of
its original turn, including after a restart.

Applications that supply their own complete CLI environment can continue to
use `Config.Env` alone. Private bindings require the credential runtime.

## License

[MIT](../../LICENSE)
