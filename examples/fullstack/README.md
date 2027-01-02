# Full-stack example

Runs the whole stack with Docker Compose: the
[forge-connector](../../forge-connector/) broker and proxy, the
[repositories service](../../forge-repositories/service/), the
[issues service](../../forge-issues/service/), the
[checkouts service](../../forge-checkouts/service/), the
[actions service](../../forge-actions/service/), the
[explorer service](../../forge-explorer/service/), the
[pipeprint service](../../forge-pipeprint/service/), the
[symbols service](../../forge-symbols/service/), the
[search service](../../forge-search/service/), the
[linker service](../../forge-linker/service/), the
[agents service](../../forge-agents/service/), the [chat service](../../forge-chat/service/), the
[users service](../../forge-users/service/), the
[environments service](../../forge-environments/service/), the
[reactor service](../../forge-reactor/service/) with RabbitMQ and the
[management interface](../../forge-tools-management/). The
[SinterGuild app](../../sinterguild/app/) connects forge onboarding and chat
in the browser.

It needs Docker Compose and `openssl`. Run all commands from this folder.

## Start

```sh
./init-env.sh
docker compose up --build -d
```

Open SinterGuild at `http://127.0.0.1:8098/`. Complete the four-step setup
wizard:

1. **Admin account:** Create the first administrator username and password (no
   management or chat service tokens required).
2. **Forge connections:** Connect a forge using an access token with repository
   access.
3. **Machines:** Enable the built-in server or pair an external Docker machine.
4. **AI providers:** Verify and save an API key or connect a subscription for
   your chosen [agent client](#agents), then choose **Open SinterGuild**.

On later visits, sign in with your username and password (or configured OIDC /
GitHub provider). Administrators can invite additional users under **Users &
access**. Existing bearer-token workflows remain available when
`SINTERGUILD_USERS_URL` is unset.

For development, [scripts/fullstack.sh](../../scripts/fullstack.sh) does the
same from anywhere: `start`, `stop`, or `clear` to also delete all data.
[scripts/integration-test.sh](../../scripts/integration-test.sh) tests the
running stack with a forge token in `FORGE_TEST_TOKEN`; see the script for
options. Some Forgejo releases and repositories lack Actions endpoints. The
test skips those checks when the corresponding native endpoint also returns
404.

`init-env.sh` creates `.env` with a random value for every secret. On an
existing `.env` it adds only the missing secrets, so run it again after
updating this example. It never changes existing values.

| Secret                               | Used for                                                         |
| ------------------------------------ | ---------------------------------------------------------------- |
| `FORGE_BROKER_KEY`                   | Encrypts stored forge tokens. Back it up; losing it loses them.  |
| `FORGE_BROKER_ADMIN_TOKEN`           | Lets management administer the broker.                           |
| `FORGE_MANAGEMENT_TOKEN`             | Your password for the management interface.                      |
| `FORGE_PROXY_TOKEN`                  | Lets the proxy fetch forge tokens from the broker.               |
| `FORGE_REPOSITORIES_CONNECTOR_TOKEN` | Lets the repositories service use connections through the proxy. |
| `FORGE_REPOSITORIES_TOKEN`           | Lets management call the repositories service.                   |
| `FORGE_ISSUES_CONNECTOR_TOKEN`       | Lets the issues service use connections through the proxy.       |
| `FORGE_ISSUES_TOKEN`                 | Lets management call the issues service.                         |
| `FORGE_CHECKOUTS_CONNECTOR_TOKEN`    | Lets checkouts fetch repositories through the proxy.             |
| `FORGE_CHECKOUTS_TOKEN`              | Authenticates checkout callers, including search and agents.     |
| `FORGE_ACTIONS_CONNECTOR_TOKEN`      | Lets actions read pipelines through the proxy.                   |
| `FORGE_EXPLORER_TOKEN`              | Authenticates local explorer REST/gRPC callers.                   |
| `FORGE_ACTIONS_TOKEN`                | Authenticates actions REST/gRPC callers and management.          |
| `FORGE_PIPEPRINT_TOKEN`              | Authenticates pipeprint REST/gRPC callers.                       |
| `FORGE_SYMBOLS_TOKEN`                | Authenticates symbols REST/gRPC callers.                         |
| `FORGE_SEARCH_TOKEN`                 | Authenticates search REST/gRPC callers.                          |
| `FORGE_LINKER_TOKEN`                 | Authenticates linker REST/gRPC callers.                          |
| `FORGE_AGENTS_TOKEN`                 | Authenticates agents REST/gRPC callers.                          |
| `FORGE_AGENTS_DELEGATION_TOKEN`      | Lets Forge Chat assert verified operator and subscriber access to Agents. |
| `FORGE_CHAT_TOKEN`                   | Grants shared chat access. Account chats also require the subscriber credential. |
| `FORGE_USERS_TOKEN`                  | Authenticates `forge-users` REST/gRPC callers, including SinterGuild session resolution. |
| `FORGE_MANAGEMENT_GATEWAY_TOKEN`     | Lets SinterGuild assert verified user identity to management.    |
| `FORGE_CHAT_GATEWAY_TOKEN`           | Lets SinterGuild assert verified user identity to chat.          |
| `FORGE_ENVIRONMENTS_CONNECTOR_TOKEN` | Lets environments access native forge environments through the proxy. |
| `FORGE_ENVIRONMENTS_TOKEN`           | Authenticates environments REST/gRPC callers.                    |
| `FORGE_REACTOR_TOKEN`                | Authenticates reactor REST/gRPC callers and management.          |
| `FORGE_REACTOR_CONNECTOR_TOKEN`      | Lets the reactor poll branches and register webhooks.            |
| `FORGE_REACTOR_RABBITMQ_PASSWORD`    | RabbitMQ password of user `reactor`, for the reactor and you.    |
| `FORGE_REACTOR_WEBHOOK_SECRET`       | Signs webhooks for the example source in `reactor.json`.         |

At startup, management registers the proxy, repositories, issues, checkouts, actions, reactor and environments
tokens in the broker. To rotate any secret except `FORGE_BROKER_KEY` and
`FORGE_REACTOR_RABBITMQ_PASSWORD`, change it in `.env` and run
`docker compose up -d` again. The RabbitMQ password is set only when its volume
is created; see [Forge events](#forge-events).
For file-backed setup and gateway credentials, recreate Chat after rotating the
management token, recreate Chat and Agents together after rotating the
delegation token, and recreate SinterGuild with the matching service after
rotating `FORGE_USERS_TOKEN`, `FORGE_MANAGEMENT_GATEWAY_TOKEN`, or
`FORGE_CHAT_GATEWAY_TOKEN`.

## Connect a forge

1. Open `http://127.0.0.1:8083/` and sign in as `operator`, with
   `FORGE_MANAGEMENT_TOKEN` from `.env` as the password.
2. Go to **Connections** and add a forge account: choose the forge, enter an
   access token with read access to your repositories, issues and pipeline data, and
   optionally a host for self-hosted forges, such as `gitlab.example.com`.
   The token is checked with the forge, stored encrypted and never shown
   again.
3. Go to **Repositories**. It lists the repositories of every connection.
4. Go to **Issues**. It lists the open issues assigned to the connected
   accounts. Filter by state, or show the issues they created. On
   **Repositories**, **Issues** under a repository lists that repository's
   issues.

5. On **Repositories**, choose **Pipelines** to browse executions, jobs and logs.

Add more accounts or forges the same way. Use **Test** to recheck a token,
**Replace token** to rotate it and **Remove** to delete a connection. Changes
apply right away, without restarts.

For a GitHub token, open *Settings → Developer settings → Personal access
tokens*. GitLab and Forgejo have personal access tokens in user settings.

To skip the manual steps, set `GITHUB_TOKEN` or `FORGEJO_TOKEN` before
`scripts/fullstack.sh start`. It adds connections named `github` and
`forgejo` if they are missing. Set `FORGEJO_HOSTNAME` for a Forgejo other than
`codeberg.org`. This needs `curl` and `jq`.

## Notes

- Management, checkouts, actions, explorer, pipeprint, symbols, search, linker, agents, users, environments, the reactor and RabbitMQ are reachable from the host, on `127.0.0.1`. The other
  services talk over the Compose network in plaintext; use TLS endpoints
  for remote access.
- All operators see what the connected accounts can see. Management grants
  no forge permissions.
- The same features are available over REST and gRPC, with
  `Authorization: Bearer <management token>`; see the
  [service API reference](../../forge-tools-management/service/README.md#api).

## Connect a paired worker

SinterGuild accepts worker enrollment and WebSocket upgrades under
`/api/worker` on its existing HTTP port. A native worker on the same host
can use `http://127.0.0.1:8098`. For remote workers, terminate HTTPS and
forward upgrades as in the [production ingress](../../deploy/prod/README.md#paired-worker-ingress).
Run the [worker Compose example](../paired-worker/) on each machine with its
own local Agents deployment and bearer files. Enroll each once, then use
its machine ID for client setup and chat.

## Working copies

To test provisioning for paired machines, set
`FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL` to a reachable HTTPS proxy
origin and use the [management checkout grant API](../../forge-tools-management/service/README.md#machine-checkout-access).
When the origin is configured, `scripts/integration-test.sh` exercises
provisioning, discovery and withdrawal through it.

The checkout API listens on `127.0.0.1:8088` (REST) and `127.0.0.1:9098`
(gRPC). Send `Authorization: Bearer <FORGE_CHECKOUTS_TOKEN>` and create with
`{"repository":{"source":"connection-id","path":"owner/repo"},"reference":"main"}`.
See its [API and storage configuration](../../forge-checkouts/service/README.md).

The `checkouts-data` volume preserves metadata, Git caches and checked-out code.
Returned paths such as `/data/copies/<id>` refer to the checkouts container.
An execution system must mount/access the same working files at the same paths.
There is no execution endpoint or isolation inside this service.

Existing `forge-workspaces` data can be reused by setting
`FORGE_CHECKOUTS_DATA_VOLUME` to the old volume name and renaming the token keys
in `.env`; see the [upgrade instructions](../../forge-checkouts/service/README.md#upgrade-from-forge-workspaces).

## Clean up

`down -v` deletes the broker tokens, `linker-data`, `users-data`, `environments-data` and all checkout files,
including retained checkouts and uncommitted work. Remove checkouts and any live
rented environments through their APIs first so cleanup protections apply and
vendor rentals are released:

```sh
docker compose down -v
rm .env
```

Close the browser session to clear its sign-in.

## Pipelines

The actions API listens on `127.0.0.1:8089` (REST) and `127.0.0.1:9099`
(gRPC), authenticated with `FORGE_ACTIONS_TOKEN`. Management uses the internal
endpoint and adds Pipelines links to repository rows.

GitHub downloads redirect to object storage. The proxy's
`FORGE_PROXY_DOWNLOAD_HOSTS` defaults here to `*.blob.core.windows.net` and
`*.actions.githubusercontent.com`. Downloads to those HTTPS hosts carry no
forge or caller credentials. Set a comma-separated host list for other storage
providers; an explicitly empty value disables external downloads. Rerun
`init-env.sh` to add the two new actions tokens to an existing installation.

## Code exploration

Open `http://127.0.0.1:8090` and enter `FORGE_EXPLORER_TOKEN`. gRPC listens on
`127.0.0.1:9100`. The default root is the committed `explorer-content` sample.
Set `FORGE_EXPLORER_ROOT=/absolute/worktree` in `.env` and recreate the explorer
container to browse a real root, mounted read-only at `/content` as source `local`.
Ignored and untracked files are included; choose a root whose entire contents
callers may read. The explorer has no forge credentials and does not create or
remove checkouts. See its [configuration and limits](../../forge-explorer/README.md).

## Pipeline compiling

The pipeprint API listens on `127.0.0.1:8092` (REST) and `127.0.0.1:9102`
(gRPC), authenticated with `FORGE_PIPEPRINT_TOKEN`. It converts pipeline files
between GitHub, Forgejo, GitLab and [Pipeprint](../../forge-pipeprint/), and
returns job graphs. It reads only the request and holds no forge credentials.

```sh
jq -n --rawfile c .gitlab-ci.yml '{content: $c, to: "github"}' |
  curl -fsS -H "Authorization: Bearer $FORGE_PIPEPRINT_TOKEN" \
    http://127.0.0.1:8092/v1/pipeprint/convert -d @-
```

## Code symbols

The symbols API listens on `127.0.0.1:8094` (REST) and `127.0.0.1:9104`
(gRPC), authenticated with `FORGE_SYMBOLS_TOKEN`. It finds definitions and
references in the source files of each request, and what a function calls or
is called by. Results match by name only, so they are labelled `heuristic`.
It reads only the request and holds no forge credentials. See its
[API reference](../../forge-symbols/service/README.md#api).

```sh
jq -n --rawfile c main.go '{files: [{path: "main.go", content: ($c | @base64)}]}' |
  curl -fsS -H "Authorization: Bearer $FORGE_SYMBOLS_TOKEN" \
    http://127.0.0.1:8094/v1/symbols/analyze -d @-
```

## Code search

The search API listens on `127.0.0.1:8095` (REST) and `127.0.0.1:9105`
(gRPC), authenticated with `FORGE_SEARCH_TOKEN`. It indexes a checkout, or a
repository branch, into an index and searches it, or searches without an
index; both give the same matches. It resolves checkouts through the
checkouts service with `FORGE_CHECKOUTS_TOKEN` and reads their files from
the `checkouts-data` volume, mounted read-only at `/data`. To index or
search a branch it creates a checkout, which fetches the repository, and
removes it when the call ends; nothing is fetched in the background. The
`search-data` volume keeps the indexes and the journal of checkouts still
to remove. It holds no forge credentials and never changes the files of a
checkout. It also indexes and searches the issues of a repository, listed
through the issues service with `FORGE_ISSUES_TOKEN` when called, never in
the background. Code indexing also extracts the definitions of Go, Java,
JavaScript, TypeScript and Python files, searchable by name with or without
an index. Each of the `FORGE_SEARCH_SYMBOL_PARSES` parses at once may use up
to 256 MiB. See its
[API reference](../../forge-search/service/README.md#api).

```sh
TARGET='{"source": "connection-id", "repository": "owner/repo"}'
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/repositories:index -d "{\"target\": $TARGET}"
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/repositories:search -d "{\"target\": $TARGET, \"query\": {\"text\": \"TODO\"}}"
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/indexes/main/checkout -d "{\"checkoutId\": \"$CHECKOUT\"}"
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/indexes/main:search -d '{"query": {"text": "TODO"}}'
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/indexes/main/symbols:search -d '{"query": {"text": "Handler", "kind": "function"}}'
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/issues:index -d "{\"repository\": $TARGET}"
curl -fsS -H "Authorization: Bearer $FORGE_SEARCH_TOKEN" \
  http://127.0.0.1:8095/v1/issues:searchIndexed -d "{\"repository\": $TARGET, \"query\": {\"text\": \"crash\", \"state\": \"open\"}}"
```

## Auto-linking and link web

The linker API listens on `127.0.0.1:8101` (REST) and `127.0.0.1:9111` (gRPC),
authenticated with `FORGE_LINKER_TOKEN`. It creates a `default` catalog at
startup, stores its catalog and `forge-context` SQLite databases in the private
`linker-data` volume (mounted at `/linker-data`), and connects to `repositories`,
`issues`, `checkouts` (mounted read-only at `/data` for files, Tree-sitter
symbols, Markdown concepts, evidence, and local short commit SHA resolution),
`actions` (single-page recent runs + on-demand lookup), and `reactor` for
event-driven refreshes.

To also link pull/merge requests via `forge-changes` or remote full commit SHAs
via `forge-code`, set `FORGE_LINKER_CHANGES_ADDR` / `FORGE_LINKER_CHANGES_TOKEN`
and `FORGE_LINKER_CODE_ADDR` / `FORGE_LINKER_CODE_TOKEN` in `.env` and recreate
`linker`. Both are optional and skipped cleanly when unset. See its
[API reference](../../forge-linker/service/README.md#api).

```sh
AUTH="Authorization: Bearer $FORGE_LINKER_TOKEN"
curl -fsS -H "$AUTH" -X POST http://127.0.0.1:8101/v1/catalogs/default:sync -d '{}'
curl -fsS -H "$AUTH" -X POST http://127.0.0.1:8101/v1/link \
  -d '{"options":{"text":"See owner/repo and README.md:1","scope":{"catalogs":["default"]},"destinationMode":"web_url","allowOnDemandLookup":true}}'
curl -fsS -H "$AUTH" -X POST http://127.0.0.1:8101/v1/web:backlinks \
  -d '{"node":{"uri":"forge://repository/conn%2Fowner%2Frepo"}}'
```

## Agents

The agents API listens on `127.0.0.1:8096` (REST) and `127.0.0.1:9106`
(gRPC), authenticated with `FORGE_AGENTS_TOKEN`. It runs headless
Antigravity (`agy`), Claude Code, Codex and Gemini CLI sessions, turn by
turn, in a scratch directory or a new checkouts worktree, and keeps one
transcript per agent in the `agents-data` volume. It creates worktrees
through the checkouts service with `FORGE_CHECKOUTS_TOKEN` and works in them
on the `checkouts-data` volume, mounted read-write at `/data`. It never
commits or pushes and holds no forge credentials; deleting an agent keeps its
worktree unless `remove_checkout=true`. See its
[API reference](../../forge-agents/service/README.md#api).

This Compose example enables all four clients via `FORGE_AGENTS_CLIENTS`
(defaulting to `claude,codex,gemini,agy`; the bare service defaults to
`claude,codex,gemini`). Override `FORGE_AGENTS_CLIENTS` in `.env` and
recreate Agents to offer a subset. Every enabled client starts without
provider credentials.

Agents can start child sessions in scratch directories, shared workspaces
or new worktrees. See the [delegation tools](../../forge-agents/README.md#delegating-work).

In SinterGuild, **Verify API key** checks a key without saving it.
**Save or replace API key** also selects saved API billing as the shared
default. For deployment-managed billing, set `ANTHROPIC_API_KEY`,
`OPENAI_API_KEY` or `GEMINI_API_KEY` in `.env` and recreate Agents. Both
`agy` and `gemini` read `GEMINI_API_KEY` for deployment billing while keeping
separate saved keys, source selections and private homes. Select
**Use deployment API key** to restore it as the shared default after using a
saved key. Existing chats keep their selected billing method and use the
current credential for it.

| Pinned client | Setup and billing |
| --- | --- |
| Antigravity CLI 1.5.31 | Use a Gemini Developer API key from Google AI Studio (saved in setup or `GEMINI_API_KEY`). Allow Agents outbound HTTPS to `generativelanguage.googleapis.com`. Direct API-key mode exposes only the Gemini Developer API model catalog; subscription-only Cloud Code models are unavailable. Google/Gemini subscription sign-in has no OAuth device-code flow, its browser callback targets container-local loopback and `--no-browser` needs interactive stdin, so it is unavailable in this stack (`canSignIn: false`, HTTP 501 for native sign-in and account-bound chats). [Antigravity setup](../../forge-agents/service/README.md#antigravity-setup) · [Pinned verification](../../forge-agents/service/agy-auth-verification.md) |
| Codex 0.169.0 | Save an OpenAI API key with Models read and turn access, or connect a Forge subscriber and start ChatGPT device sign-in. Enable device code login in ChatGPT security settings or ask the workspace admin. Pending sign-ins end on restart. Set `FORGE_AGENTS_CODEX_DEVICE_AUTH=false` to disable account setup. [Headless verification](../../forge-agents/service/codex-auth-verification.md) |
| Claude Code 2.1.326 | Use an Anthropic API key with Models read and Messages access. Assisted subscription sign-in defaults off and requires the operator to provide a private Claude terminal for browser authorization. [Assisted operator procedure](../../forge-agents/service/README.md#claude-setup) · [Pinned verification](../../forge-agents/service/claude-auth-verification.md) |
| Gemini CLI 0.68.0 | Use a Gemini Developer API key from Google AI Studio. Allow Agents outbound HTTPS to `generativelanguage.googleapis.com`. Google sign-in needs a browser-local callback or an interactive CLI, so it is unavailable in this stack. [Pinned verification](../../forge-agents/service/gemini-auth-verification.md) |

For Codex account billing, generate an individual credential with
`openssl rand -hex 32` and deliver it privately to the subscriber.
Set `FORGE_CHAT_SUBSCRIBERS_JSON` in `.env` to a single-quoted JSON object
mapping stable subscriber IDs to SHA-256 hex digests of the credentials.
Hash the exact text with `printf '%s' "$subscriber_token" | sha256sum`.
The default registry is empty. Force-recreate Forge Chat to load changes.
Keep the ID when rotating a subscriber credential. In SinterGuild, select
**Connect Forge subscriber** in setup for provider sign-in. On a return
visit, sign in to chat and reconnect the subscriber to continue an account chat.
[Subscriber and delegation configuration](../../forge-chat/service/client-setup.md#service-authorization).

Container recreation keeps saved keys, the shared source selection, chat
bindings and native profiles on the private `agents-data` volume.
The CLIs use homes under `/agents-data/credentials` as UID/GID
`65532:65532`. Keep the volume and its backups private. Use separate
installations for mutually untrusted subscribers with the shared-UID local
executor. `scripts/fullstack.sh clear` deletes the volume.
[Private storage and upgrade guidance](../../forge-agents/service/README.md#client-credentials).

```sh
AUTH="Authorization: Bearer $FORGE_AGENTS_TOKEN"
curl -fsS -H "$AUTH" http://127.0.0.1:8096/v1/agents -d '{"client": "claude",
  "workspace": {"kind": "checkout", "repository": {"source": "connection-id", "path": "owner/repo"}},
  "policy": {"mode": "edit"}}'
curl -fsS -H "$AUTH" http://127.0.0.1:8096/v1/agents/$AGENT/messages -d '{"text": "Explain the build"}'
curl -fsSN -H "$AUTH" "http://127.0.0.1:8096/v1/agents/$AGENT/stream?after=0"
```

## Chat

Open http://127.0.0.1:8097/ and enter `FORGE_CHAT_TOKEN`. Use a scratch
workspace or enter a connection ID and repository path to start in a new
worktree of the default branch. The chat service forwards operations to
agents and keeps its archive flags, links, and positions in `chat-data`.
Its metadata gRPC API listens on `127.0.0.1:9107`.

## Users and browser sign-in

The users API listens on `127.0.0.1:8100` (REST) and `127.0.0.1:9110` (gRPC),
authenticated with `FORGE_USERS_TOKEN`, and stores its SQLite database in the
private `users-data` volume (mounted at `/data`). SinterGuild connects to it
over `http://users:8080` and forwards browser auth routes and verified user
identities (`X-Forge-User-Id`, `X-Forge-User-Role`) to management and chat
using the dedicated gateway tokens.

All OIDC and GitHub OAuth settings default to empty so the stack starts cleanly
without external credentials. Existing bearer-token workflows (`FORGE_MANAGEMENT_TOKEN`
and `FORGE_CHAT_TOKEN`) continue to work unchanged alongside browser sessions.

### Configure OIDC or GitHub OAuth

Set `FORGE_USERS_PUBLIC_URL` (defaults to `http://127.0.0.1:8098`) and add one
or both providers in `.env`, then run `docker compose up -d users`:

- **Standard OIDC** (Keycloak, Authentik, Pocket ID, Forgejo, GitLab, Google):
  - Register redirect URI `http://127.0.0.1:8098/auth/callback/oidc` (or
    `<FORGE_USERS_PUBLIC_URL>/auth/callback/<FORGE_USERS_OIDC_ID>`).
  - Set `FORGE_USERS_OIDC_ISSUER`, `FORGE_USERS_OIDC_CLIENT_ID`, and optionally
    `FORGE_USERS_OIDC_CLIENT_SECRET`, `FORGE_USERS_OIDC_ID`,
    `FORGE_USERS_OIDC_DISPLAY_NAME`, `FORGE_USERS_OIDC_SCOPES`, and
    `FORGE_USERS_OIDC_CLIENT_AUTH_METHOD`.
- **GitHub OAuth App**:
  - Register authorization callback URL
    `http://127.0.0.1:8098/auth/callback/github`.
  - Set `FORGE_USERS_GITHUB_CLIENT_ID` and `FORGE_USERS_GITHUB_CLIENT_SECRET`
    (and optionally `FORGE_USERS_GITHUB_ID` and
    `FORGE_USERS_GITHUB_DISPLAY_NAME`).

### First-admin bootstrap

When zero users exist in `users-data`:

1. First-run admin creation is open by default so you can create the initial
   `admin` username and password directly in Step 1 of the SinterGuild setup
   wizard at `http://127.0.0.1:8098/`.
2. To gate first-run bootstrap with a secret, set `FORGE_USERS_BOOTSTRAP_CODE`
   in `.env` before starting `users`; the service hashes it and never logs it.
3. Once the initial `admin` account is created (locally or via an external
   provider), bootstrap closes permanently and registration stays
   invite/allowlist-only.

See the [forge-users service README](../../forge-users/service/README.md) for
the full API and configuration reference.

## Forge events

The reactor API listens on `127.0.0.1:8093` (REST) and `127.0.0.1:9103`
(gRPC), authenticated with `FORGE_REACTOR_TOKEN`. It turns forge webhooks and
branch polls into events, and delivers each to the RabbitMQ queue
`forge-reactor.<subscription>` of every matching subscription. Consumers
acknowledge there; the reactor holds no business logic. See the
[tool README](../../forge-reactor/README.md#events) for the event types.

[reactor.json](reactor.json) configures one GitHub webhook source, `example`,
signed with `FORGE_REACTOR_WEBHOOK_SECRET`, and no polls. To use your own,
set `FORGE_REACTOR_CONFIG_FILE` in `.env` to its path and recreate the reactor
container. Set each webhook `connection` and poll `connection` to a
connection ID from management; polls read Forgejo branches through the proxy.
Forges reach webhooks at `POST /webhooks/<source>`, so expose only that path.

Add more webhook sources on the **Webhooks** page in management. The reactor
generates each secret and shows it once. To have it create the webhook on the
forge, set `FORGE_REACTOR_PUBLIC_URL` in `.env` to the reactor's address as
forges reach it, such as `https://example.org/reactor`, and use a connection
whose token may manage repository webhooks. `reactor-data` keeps these
sources and their secrets. The **Events** page shows what the reactor
received.

```sh
jq -n '{id: "deploy", filter: {types: ["forge.branch.updated"]}}' |
  curl -fsS -H "Authorization: Bearer $FORGE_REACTOR_TOKEN" \
    http://127.0.0.1:8093/v1/subscriptions -d @-
```

Consume the queue with any AMQP 0-9-1 client at
`amqp://reactor:<FORGE_REACTOR_RABBITMQ_PASSWORD>@127.0.0.1:5672/`. The
RabbitMQ management interface is at `http://127.0.0.1:15672`, signed in as
`reactor`. The `rabbitmq-data` volume keeps queues and messages, and
`reactor-data` keeps subscriptions, delivery history, poll baselines and
managed webhook sources.

RabbitMQ sets the password only when `rabbitmq-data` is created. To rotate it,
change `.env`, then run:

```sh
docker compose exec rabbitmq rabbitmqctl change_password reactor "<new password>"
docker compose up -d
```

## Environments

The environments API listens on `127.0.0.1:8099` (REST) and `127.0.0.1:9109`
(gRPC), authenticated with `FORGE_ENVIRONMENTS_TOKEN`. It stores rental metadata
and expiration deadlines in the `environments-data` volume (mounted at `/data`)
and reaches native forge environments through the proxy with
`FORGE_ENVIRONMENTS_CONNECTOR_TOKEN`. See its
[configuration and API reference](../../forge-environments/service/README.md).

By default, the service starts in **safe mode** with no rental vendor or paid
credentials configured: native forge endpoints work through the connector
(GitHub is supported; GitLab and Forgejo return `501 UNIMPLEMENTED`), and rented
resource calls return `404` until a vendor is enabled.

### Simulated CI coverage vs. optional live validation

- **Simulated coverage (no vendor key):**
  `sh scripts/tests/environments-integration-test.sh` builds and runs the real
  `forge-environments-service` binary against a disposable local fake Daytona
  and fake connector upstream
  ([scripts/testdata/environments/fake_upstream.go](../../scripts/testdata/environments/fake_upstream.go)).
  It exercises authorization, native forge source/environment discovery and
  handling, an on-demand rental with a deadline, staging files and running a
  build/test workload, starting a background HTTP service, fetching its
  temporary demo link, revoking demo access, stopping and restarting the
  rental, deleting the rental and cleaning up on failure — with no paid VM,
  live model or public endpoint.
- **Optional live Daytona validation (operator-supplied key):**
  Normal full-stack operation never requires a Daytona key. To validate a real
  workload separately, set `FORGE_ENVIRONMENTS_VENDOR=daytona` and
  `FORGE_ENVIRONMENTS_DAYTONA_API_KEY=<your key>` (plus any optional
  `FORGE_ENVIRONMENTS_DAYTONA_*` settings) in `.env`, then recreate the service:

```sh
docker compose up -d environments
```

You can run the scripted agent journey against the configured service (its
`EXIT` trap deletes the demo and rental even if a step fails):

```sh
FORGE_ENVIRONMENTS_TEST_VENDOR=daytona \
  FORGE_ENVIRONMENTS_TEST_TOKEN=$(sed -n 's/^FORGE_ENVIRONMENTS_TOKEN=//p' .env) \
  ../../scripts/environments-integration-test.sh
```

Or exercise the API directly with `curl` and release the rental explicitly when
finished:

```sh
AUTH="Authorization: Bearer $(sed -n 's/^FORGE_ENVIRONMENTS_TOKEN=//p' .env)"
DEADLINE=$(date -u -d '+15 minutes' +%Y-%m-%dT%H:%M:%SZ)

# Provision an on-demand rental with a deadline.
ID=$(jq -n --arg d "$DEADLINE" \
  '{vendor:"daytona",segment:"SEGMENT_ON_DEMAND",spec:{name:"manual-check"},expiresAt:$d}' |
  curl -fsS -H "$AUTH" -H 'Content-Type: application/json' \
    http://127.0.0.1:8099/v1/resources -d @- | jq -er '.resource.id')

# Run a small build/test workload.
curl -fsS -H "$AUTH" -H 'Content-Type: application/json' \
  "http://127.0.0.1:8099/v1/resources/$ID:runWorkload" \
  -d '{"command":["sh","-c","echo build-ok"],"timeout":"30s"}'

# Release the rental (and any demos on it) when finished.
curl -fsS -H "$AUTH" -X DELETE "http://127.0.0.1:8099/v1/resources/$ID"
```

Always check `GET /v1/resources` and delete live rentals through
`DELETE /v1/resources/<id>` before running `docker compose down -v` or
`scripts/fullstack.sh clear`; removing the volume deletes local tracking state
without deleting remote vendor sandboxes.
