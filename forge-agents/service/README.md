# forge-agents service

Serves the [forge-agents library](../library/) over gRPC, generated REST
routes and an NDJSON event stream, from
[one protobuf definition](proto/forge/agents/v1/agents.proto). Agents are
headless sessions of the Antigravity, Claude Code, Codex and Gemini CLIs. They
work in scratch directories, in existing directories below allowed roots, or in
new [forge-checkouts](../../forge-checkouts/service/) worktrees.

The service keeps agents and transcripts in SQLite, so both outlive a
restart. It never commits, pushes or opens pull requests, and it holds no
forge credentials; what happens to a worktree's changes is up to the caller.

## Build and test

Requires Go 1.27 or newer. From this directory:

```sh
go build -o /tmp/forge-agents-service ./cmd/forge-agents-service
go vet ./...
go test -race ./...
```

No test calls a model. Tests run fake client scripts that print hand-built
output, and a fake forge-checkouts.

The module uses relative replacements for `../library`,
`../../forge-checkouts/*`, `../../forge-connector/library` and
`../../forge-core/*`; keep that checkout layout. Generated Go files are
committed in `agentspb/`. After editing the proto, install
[buf](https://buf.build/docs/installation) 1.74.0 and run `buf generate`
here. CI fails when the generated code is out of date.

Build the image from the repository root:

```sh
docker build -f forge-agents/service/Dockerfile -t forge-agents-service .
```

The image is Node 24 on Alpine with Git, ripgrep, and pinned versions of
Claude Code, Codex, Gemini CLI and Google Antigravity CLI (`agy`). It runs as
user 65532, the same user as the forge-checkouts image, so agents can write
in its worktrees. It keeps its data in the
`/agents-data` volume, including private CLI homes, and
listens on 9090 (gRPC) and 8080 (REST).

`agy` is packaged at version `1.5.31` (Google build `6688508300099584`). The
image supports `linux/amd64` and `linux/arm64` using Google's static musl
archives, with the SHA-512 hashes pinned in the Dockerfile.
[amd64 archive](https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.31-6688508300099584/linux-x64-musl/cli_linux_x64_musl.tar.gz) ·
[arm64 archive](https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.31-6688508300099584/linux-arm-musl/cli_linux_arm64_musl.tar.gz)

Run the credential-free Antigravity image check from the repository root:

```sh
docker run --rm -i --network none --entrypoint node forge-agents-service \
  < forge-agents/service/testdata/agy-image.cjs
```

From the repository root, run the production Compose volume regression
against the image you built:

```sh
bash scripts/agents-volume-test.sh forge-agents-service
```

The check uses disposable volumes and test tokens. See the
[production runbook](../../deploy/prod/README.md#recover-the-forge-agents-volume)
to repair a populated volume in place.

## Run

```sh
openssl rand -hex 32 > service-token
chmod 600 service-token
ANTHROPIC_API_KEY=... /tmp/forge-agents-service --token-file service-token --clients claude
```

| Flag                            | Environment variable                       | Default                                              |
| ------------------------------- | ------------------------------------------ | ---------------------------------------------------- |
| `--grpc-listen`                 | `FORGE_AGENTS_GRPC_LISTEN`                 | `127.0.0.1:9106`                                     |
| `--http-listen`                 | `FORGE_AGENTS_HTTP_LISTEN`                 | `127.0.0.1:8096`                                     |
| `--token-file`                  | `FORGE_AGENTS_TOKEN_FILE`                  | none                                                 |
| `--token-env`                   | `FORGE_AGENTS_TOKEN_ENV`                   | `FORGE_AGENTS_TOKEN` when no source is set           |
| `--delegation-token-file`       | `FORGE_AGENTS_DELEGATION_TOKEN_FILE`       | none (shared-key chat only)                          |
| `--request-timeout`             | `FORGE_AGENTS_REQUEST_TIMEOUT`             | `30s`                                                |
| `--data-dir`                    | `FORGE_AGENTS_DATA_DIR`                    | `./agents-data`                                      |
| `--clients`                     | `FORGE_AGENTS_CLIENTS`                     | `claude,codex,gemini` (`agy` is opt-in)              |
| `--agy-path`                    | `FORGE_AGENTS_AGY_PATH`                    | `agy`, looked up in `PATH`                           |
| `--claude-path`                 | `FORGE_AGENTS_CLAUDE_PATH`                 | `claude`, looked up in `PATH`                        |
| `--claude-assisted-login`       | `FORGE_AGENTS_CLAUDE_ASSISTED_LOGIN`       | `false`                                              |
| `--codex-path`                  | `FORGE_AGENTS_CODEX_PATH`                  | `codex`                                              |
| `--codex-device-auth`           | `FORGE_AGENTS_CODEX_DEVICE_AUTH`           | `false`                                              |
| `--gemini-path`                 | `FORGE_AGENTS_GEMINI_PATH`                 | `gemini`                                             |
| `--gemini-settings-file`        | `FORGE_AGENTS_GEMINI_SETTINGS_FILE`        | `/etc/forge-agents/gemini.json`                        |
| `--path-roots`                  | `FORGE_AGENTS_PATH_ROOTS`                  | none: path workspaces are refused                    |
| `--max-agents`                  | `FORGE_AGENTS_MAX_AGENTS`                  | `100`                                                |
| `--max-running`                 | `FORGE_AGENTS_MAX_RUNNING`                 | `4`                                                  |
| `--max-events`                  | `FORGE_AGENTS_MAX_EVENTS`                  | `10000`                                              |
| `--turn-timeout`                | `FORGE_AGENTS_TURN_TIMEOUT`                | `1h`                                                 |
| `--max-depth`                   | `FORGE_AGENTS_MAX_DEPTH`                   | `2`                                                  |
| `--max-children`                | `FORGE_AGENTS_MAX_CHILDREN`                | `4`                                                  |
| `--max-tree-agents`             | `FORGE_AGENTS_MAX_TREE_AGENTS`             | `16`                                                 |
| `--tree-timeout`                | `FORGE_AGENTS_TREE_TIMEOUT`                | `24h`                                                |
| `--max-tree-tokens`             | `FORGE_AGENTS_MAX_TREE_TOKENS`             | `2000000`                                            |
| `--stream-timeout`              | `FORGE_AGENTS_STREAM_TIMEOUT`              | `10m`                                                |
| `--tools-listen`                | `FORGE_AGENTS_TOOLS_LISTEN`                | `127.0.0.1:0`                                        |
| `--checkouts-addr`              | `FORGE_AGENTS_CHECKOUTS_ADDR`              | none: checkout workspaces are refused                |
| `--checkouts-insecure`          | `FORGE_AGENTS_CHECKOUTS_INSECURE`          | `false`: TLS                                         |
| `--checkouts-token-file`        | `FORGE_AGENTS_CHECKOUTS_TOKEN_FILE`        | none                                                 |
| `--checkouts-token-env`         | `FORGE_AGENTS_CHECKOUTS_TOKEN_ENV`         | `FORGE_AGENTS_CHECKOUTS_TOKEN` when no source is set |
| `--checkouts-data-dir`          | `FORGE_AGENTS_CHECKOUTS_DATA_DIR`          | required with `--checkouts-addr`                     |
| `--checkouts-reported-data-dir` | `FORGE_AGENTS_CHECKOUTS_REPORTED_DATA_DIR` | `--checkouts-data-dir`                               |

Every client in `--clients` must be found at startup; disabled clients require
no installed binary. `--clients` accepts any combination of `agy`, `claude`,
`codex` and `gemini`, and defaults to `claude,codex,gemini` so existing
deployments without `agy` keep starting unchanged. Enable Antigravity CLI
explicitly, for example `--clients claude,codex,gemini,agy` or `--clients agy`.
`--path-roots` is a comma-separated list of absolute directories.
`--request-timeout` bounds every call but `StreamEvents`, which
`--stream-timeout` bounds; a turn runs on after the call that started it, until
`--turn-timeout`. `--tools-listen` is the loopback MCP server for input and
child sessions. The tree timeout is shared wall-clock time from the first turn,
including idle time. The tree token budget counts reported input and output
tokens. The connector flags that every service accepts are ignored.

The service token, and the forge-checkouts token when `--checkouts-addr` is
set, are read at startup, and the service does not start without them.

### Client credentials

The service passes the selected client's deployment key (`ANTHROPIC_API_KEY`,
`OPENAI_API_KEY` or `GEMINI_API_KEY`; both `agy` and `gemini` read
`GEMINI_API_KEY` while keeping separate saved keys, source selections and
private homes), its scoped MCP settings, a private `HOME` and basic path,
locale and timezone settings. The deployment key is read at each launch.
Existing agent records use this source. Selecting an account requires an
explicit binding to a verified subscriber.

The private store is `<data-dir>/credentials/`. It holds saved key
configuration (mode 0600), per-agent key homes and per-client, per-subscriber
native profiles (directories mode 0700). Persist it across container
recreation. Keep the volume and its backups restricted to the service owner.
Use encrypted storage and backups where encryption at rest is required.
Keep it outside repository worktrees, allowed workspace mounts and run
directories. Mount the full service volume only in Forge Agents.

The local executor runs CLIs under the service UID. For mutually untrusted
subscribers, use an executor with a separate filesystem and process sandbox
per launch that exposes only the selected home, turn files and workspace.
Owner-only file modes protect against other OS users. On upgrade, installations
with native session history in a separately persisted CLI home may need to
move each session's conversation history to its agent's key home before the
first resumed turn. The path under `credentials/` is
`<client hash>/session-<agent ID hash>/`. Both hashes are lowercase hex
SHA-256 of the corresponding identifier bytes. Leave cached logins in the
original home.

### Data directory

The data directory is created with mode 0700, and the service refuses one
the group or others can access. It holds `agents.db`, mode 0600, the
scratch workspaces in `scratch/`, and per-turn client configuration in
`run/`. When the service starts, turns a previous run left in progress end
with an `error` result and their agents return to `idle`. Parents in
`waiting_children` resume with their children's latest results.

### Checkouts

A checkout workspace is a forge-checkouts `worktree` checkout, created with
`CreateCheckout` and removed with `RemoveCheckout`; the forge-checkouts
token must allow both. The client runs in `<checkouts data dir>/copies/<id>`,
which must be writable here. Worktrees link to their repository by absolute
path, so mount the forge-checkouts data directory read-write at the path
forge-checkouts uses, as the [full-stack example](../../examples/fullstack/)
does at `/data`. When it must be mounted elsewhere, set
`--checkouts-reported-data-dir` to its `--data-dir` there; Git inside the
worktree then cannot find the repository, though the files are there.

## API

Every request requires a bearer in `Authorization` (gRPC metadata for
gRPC). The ordinary service bearer grants shared-key chat and shared client
readiness. REST bodies and query parameters use the proto's JSON names.

### Client setup

Configure the same dedicated delegation bearer file in Forge Chat and
Forge Agents to enable operator setup and account-backed chat. The gateway
verifies browser credentials. Agents accepts the following assertions only
with the delegation bearer, including on direct REST and gRPC requests.

| Assertion | Authority |
| --- | --- |
| `X-Forge-Operator: true` | Verify, save or remove a key, select the shared source, or manage native sign-in |
| `X-Forge-Subscriber: <id>` | Check this subscriber's account readiness and access their account-backed agents |

Use one value per assertion. A subscriber ID has 1–64 ASCII letters,
digits, underscores or hyphens. Native sign-in, including polling, requires
both assertions. Browser subscriber proofs terminate at Forge Chat.
See the [gateway and UI contract](../../forge-chat/service/client-setup.md).

| RPC | REST endpoint | Request or result |
| --- | --- | --- |
| `ListClients` | `GET /v1/clients` | Optional `?source=account`. Returns `{"clients":[...]}` |
| `VerifyKey` | `POST /v1/clients/{client}/key/verify` | `{"key":"…"}` checks a candidate |
| `SaveKey` | `PUT /v1/clients/{client}/key` | `{"key":"…"}` verifies and replaces the shared key |
| `RemoveKey` | `DELETE /v1/clients/{client}/key` | Removes the saved key |
| `SelectKeySource` | `PUT /v1/clients/{client}/source` | `{"source":"saved"}` or `{"source":"environment"}` |
| `StartSignIn` | `POST /v1/clients/{client}/sign-in/start` | Starts a native flow |
| `GetSignIn` | `GET /v1/clients/{client}/sign-in` | Polls the native flow |
| `CancelSignIn` | `POST /v1/clients/{client}/sign-in/cancel` | Cancels the pending flow |
| `SignOut` | `POST /v1/clients/{client}/sign-in/sign-out` | Ends the native login |

The listing contains one entry per enabled CLI. Each reports its `client`,
selected `source`, `state` (`ready`, `needs_setup` or `needs_attention`),
and booleans `deploymentKey` (present), `canSaveKey` and `canSignIn`.
Clients without a setup provider support deployment keys only. Key and
source operations return `{}`. Saving selects the saved key. Removal leaves
that source selected until an operator changes it.

Native operations return a `phase` of `pending`, `completed`, `cancelled`,
`expired` or `denied`. Only pending progress can include the provider's
approved `instruction` for the subscriber. Display it as text.

#### Antigravity setup

Enable `agy` in `--clients` (or `FORGE_AGENTS_CLIENTS`) and point `--agy-path`
(or `FORGE_AGENTS_AGY_PATH`) to the binary when it is not named `agy` in
`PATH`.

Set `GEMINI_API_KEY` for deployment-key billing or verify and save a Gemini
Developer API key from Google AI Studio in operator setup. Saving selects
shared API billing for future `agy` agents using the default source; an
operator can explicitly select `environment` when `GEMINI_API_KEY` is
configured. Verification and turns require outbound HTTPS to
`generativelanguage.googleapis.com`. Verification lists models without
generating content. Direct Gemini API key mode exposes only the Gemini
Developer API model catalog; subscription-only Cloud Code models are
unavailable. [Gemini API documentation](https://ai.google.dev/api/models).

Google/Gemini subscription sign-in is unavailable in headless deployments:
`agy` offers no OAuth device-code flow, its browser callback targets
container-local loopback, and its `--no-browser` flow requires interactive
stdin. `agy` reports `canSaveKey: true`, `canSignIn: false`, and returns HTTP
501 (`UNIMPLEMENTED`) for native sign-in operations and `account`-bound agents.
[Pinned image verification](agy-auth-verification.md).

Each key-backed `agy` agent has a private home under `<data-dir>/credentials/`
where the service writes `{"modelProvider":"gemini"}` into
`.gemini/antigravity-cli/settings.json`, clears competing cached OAuth tokens,
pins `GOOGLE_GEMINI_BASE_URL`, disables auto-updates, and clears competing
Google, ADC, gateway and proxy variables. Scoped MCP tools are passed per turn
through `<data-dir>/run/<turn>/.agents/mcp_config.json`, so no host settings
template or extra MCP environment variables are needed.

#### Claude setup

Set `ANTHROPIC_API_KEY` or verify and save a key in operator setup. Agents
checks the selected key with Anthropic's Models API before saving it and
before each key turn. Allow Models read access and Messages access for turns.
Key turns use Claude's bare mode, which skips cached OAuth and automatic
discovery of project settings, hooks and CLAUDE.md. Use a customer-owned key
billed to its owner. [Anthropic credential-use guidance](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use).

The default Compose service has no private login terminal. Offer API-key
setup there. To enable assisted login, configure gateway delegation and
set `FORGE_AGENTS_CLAUDE_ASSISTED_LOGIN=true` only where the operator can
provide the subscriber a private terminal directly attached to Claude.
Isolate each subscriber's turns from other subscribers' files and processes.
With the shared-UID local executor, use a dedicated installation per trust
boundary. [Pinned image verification](claude-auth-verification.md).

1. The authorized subscriber starts Claude sign-in. The pending instruction
   identifies an attempt such as `login-123456`. The operator verifies the
   subscriber ID independently and selects that subscriber's subdirectory
   on the Agents volume.
2. Launch the same image attached to the subscriber's private terminal, with
   only that attempt directory mounted. The example uses Docker volume
   subpaths. Set `SUBSCRIBER` to the verified subject, `ATTEMPT` to the
   pending profile name, `VOLUME` to the Agents volume and `IMAGE` to the
   running image's immutable ID. Keep terminal recording disabled. Retain
   Docker daemon access on the operator side.

   ```sh
   hash() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }
   case "$ATTEMPT" in login-*) ;; *) exit 1 ;; esac
   case "${ATTEMPT#login-}" in ''|*[!0-9]*) exit 1 ;; esac
   subpath="credentials/$(hash claude)/account-$(hash "$SUBSCRIBER")/$ATTEMPT"
   docker run --rm -it --log-driver none --user 65532:65532 \
     --mount "type=volume,source=$VOLUME,target=/profile,volume-subpath=$subpath" \
     -e CLAUDE_CONFIG_DIR=/profile --entrypoint /bin/sh "$IMAGE" \
     -c 'claude auth login --claudeai || { touch /profile/login-failed; exit 1; }'
   ```

3. The subscriber follows Claude's browser prompt and enters any code
   directly in Claude. SinterGuild only polls the sign-in endpoint. Agents
   checks the CLI's exit code, selected auth method, configuration directory,
   provider and reported login expiry. Readiness reflects the local login.
   Anthropic checks account entitlement on the billed request. A native login activates
   account billing for explicitly account-bound turns.
4. Cancel or wait for the 15-minute setup window to expire to abandon an
   attempt. Polling discards failed or expired profiles. A fresh start uses
   a new directory. Completed logins survive a service restart. If a
   completed login is lost or expires, retry sign-in. Retrying an unusable
   login or signing out removes the old local profile, including its native
   session history. Start a new chat after signing back in.

#### Codex setup

Set `OPENAI_API_KEY` for deployment-key billing or verify and save a key
through operator setup. Codex key verification calls OpenAI's Models API
with the selected key, so restricted keys need Models read access as well
as permission to run Codex turns. Failed verification leaves the previous
saved key active. Codex exec receives the selected key as `CODEX_API_KEY`
and uses an in-memory auth store.
[OpenAI Models API](https://developers.openai.com/api/reference/resources/models/methods/list).

To offer ChatGPT billing, configure gateway delegation and set
`FORGE_AGENTS_CODEX_DEVICE_AUTH=true`. The installed CLI must support
`codex login --device-auth`. Subscribers must enable device code login in
ChatGPT security settings or have their workspace admin enable it.
Keep the Agents data volume to retain subscriber logins across restarts.
Pending sign-ins end on restart. Sign-out removes the local login.
See [OpenAI's headless sign-in guide](https://learn.chatgpt.com/docs/auth#login-on-headless-devices)
and the [pinned CLI verification](codex-auth-verification.md).

#### Gemini setup

In SinterGuild operator setup, choose **Gemini CLI**, enter a Gemini
Developer API key from Google AI Studio, and choose **Verify API key**
or **Save or replace API key**. Saving selects shared API billing for
future agents using the default source. An operator can explicitly
select the deployment key when `GEMINI_API_KEY` is configured.
Verification and turns require outbound HTTPS to
`generativelanguage.googleapis.com`. Verification lists models without
generating content. [Gemini API documentation](https://ai.google.dev/api/models).

Google sign-in is unavailable through this deployment. The browser
callback is on the CLI's loopback interface and the CLI's manual code
flow requires a private interactive terminal. Gemini reports key setup
support and returns HTTP 501 for native sign-in operations.
[Pinned image verification](gemini-auth-verification.md).

The image installs the [system settings template](gemini-settings.json).
For a bare binary installation, install that template at the configured
absolute path. Use a symlink-free path with root ownership and root-only
write access on the file and its parents. The CLI resolves the scoped MCP
URL, bearer and timeout from the turn environment. Each key-backed agent has a private
Gemini home under the Agents data directory, outside its worktree.

### Agents

Set `credentialSource` in `CreateAgent` to `environment`, `saved` or
`account`. Omit it to use the configured shared key. The selected source
is returned on the agent and persists across restarts. Each later turn uses
the current credential for that source. An account requires the same
verified subscriber to list or read the agent, stream events, answer input,
or start and manage turns. Children inherit their parent's binding.

| RPC             | REST endpoint                                      |
| --------------- | -------------------------------------------------- |
| `CreateAgent`   | `POST /v1/agents`                                  |
| `GetAgent`      | `GET /v1/agents/{id}`                              |
| `ListAgents`    | `GET /v1/agents?state=&parent=&root=&depth=&repository.source=` |
| `SendMessage`   | `POST /v1/agents/{id}/messages`                    |
| `AnswerInput`   | `POST /v1/agents/{id}/inputs/{request_id}`         |
| `CancelTurn`    | `POST /v1/agents/{id}/cancel` with `{}`            |
| `StopAgent`     | `POST /v1/agents/{id}/stop` with `{}`              |
| `DeleteAgent`   | `DELETE /v1/agents/{id}?remove_checkout=false`     |
| `ListEvents`    | `GET /v1/agents/{id}/events?after=0&limit=100`     |
| `StreamEvents`  | `GET /v1/agents/{id}/stream?after=0`, NDJSON       |
| `GetTurnOutput` | `GET /v1/agents/{id}/turns/{turn}/output`          |

Create an agent in a new worktree and give it a task:

```sh
auth="Authorization: Bearer $(cat service-token)"
curl -s -H "$auth" localhost:8096/v1/agents -d '{"client":"claude",
  "workspace":{"kind":"checkout","repository":{"source":"github","path":"owner/repo"}},
  "policy":{"mode":"edit","ask":true}}'
curl -s -H "$auth" localhost:8096/v1/agents/$ID/messages -d '{"text":"Fix the failing test"}'
curl -sN -H "$auth" "localhost:8096/v1/agents/$ID/stream?after=0"
```

An empty `reference` is the remote HEAD. When the stream shows an
`input_request` and the agent is `waiting_input`, answer it:

```sh
curl -s -H "$auth" localhost:8096/v1/agents/$ID/inputs/$REQUEST -d '{"allow":true}'
```

The stream sends one `StreamEventsResponse` per line and ends normally
once the agent is stopped or failed and every event was sent, or at
`--stream-timeout`; resume with `after` set to the last `seq` seen. A cut
connection is an error. A `ListEvents` page holds at most 4 MiB, so it may
hold fewer than `limit` events; an empty page means the caller has caught
up. `GetTurnOutput` returns the raw output of one of the latest 10 turns,
base64 in JSON. gRPC clients must raise their receive limit to 5 MiB for
both.

Errors carry only a status code; why a turn failed is in the agent's
`error` and its transcript.

| Code                  | HTTP | When                                                                                              |
| --------------------- | ---- | ------------------------------------------------------------------------------------------------- |
| `INVALID_ARGUMENT`    | 400  | An invalid request, missing candidate key, client, policy, workspace or limit                     |
| `UNAUTHENTICATED`     | 401  | A missing or wrong service token                                                                  |
| `PERMISSION_DENIED`   | 403  | Missing operator authority, invalid assertions, or a missing or mismatched subscriber             |
| `UNIMPLEMENTED`       | 501  | The client or source does not support this setup operation                                        |
| `NOT_FOUND`           | 404  | An unknown agent, turn output, repository, reference or checkout                                  |
| `FAILED_PRECONDITION` | 400  | Key verification failed, the agent state forbids the call, a workspace kind is disabled, or a checkout is dirty |
| `RESOURCE_EXHAUSTED`  | 429  | Too many agents or running turns, a full transcript, a request over 1 MiB, a repository too large |
| `UNAVAILABLE`         | 503  | forge-checkouts or storage failing                                                                |
| `CANCELLED`           | 499  | The caller cancelled                                                                              |
| `DEADLINE_EXCEEDED`   | 504  | The request timeout passed                                                                        |

SIGINT and SIGTERM end running turns with an `error` result before the
service exits. Listeners use plaintext; use TLS endpoints for remote
access.

## License

[MIT](../../LICENSE)
