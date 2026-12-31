# SinterGuild

Connect a forge and start a chat in a worktree from a single mobile-friendly page.

## Browser sign-in, bootstrap, and roles

When the gateway is configured with `SINTERGUILD_USERS_URL`, SinterGuild checks
`/api/auth/status` on startup and authenticates users with `HttpOnly` browser
session cookies through `forge-users` instead of prompting for manual
management, chat, or Forge subscriber tokens:

1. **Step 1 — Create administrator account:** Before any user exists,
   SinterGuild opens the four-step setup wizard (**1. Admin account** ->
   **2. Forge connections** -> **3. Machines** -> **4. AI providers**). Create
   the initial `admin` account with a local username and password (or an
   optional OIDC/GitHub provider). First-run bootstrap is open until that admin
   is created unless `FORGE_USERS_BOOTSTRAP_CODE` is configured, after which
   bootstrap closes permanently.
2. **Sign-in:** After bootstrap, signed-out users sign in with their username
   and password (or a configured OIDC/GitHub provider), or choose **Have an
   invite code?** to redeem a single-use invite. Unknown external accounts
   without an invite or allowlist match are rejected with a safe
   closed-registration notice.
3. **Administrator (`admin`) workspace:** Admins navigate seamlessly across
   **Chats**, **Setup** (the four-step wizard with **1. Admin account** marked
   done), and **Users & access** (listing users with sign-in methods, changing
   roles with last-admin protection, enabling/disabling accounts, revoking
   active sessions, creating/copying/revoking single-use invites, and managing
   allowlist entries).
4. **Member (`member`) workspace:** Members land directly in **Chats** with
   automatic `user_id`-backed account readiness, on-demand repository search in
   **New chat**, and account chats. Admin-only management, client setup, machine
   pairing, and user administration controls are hidden and blocked at the
   gateway.
5. **Account & sign out:** Both roles can open **Account** in the session bar
   to inspect their user ID and linked sign-in providers, link an additional
   configured OIDC or GitHub provider, unlink secondary providers, or choose
   **Sign out** (`POST /api/auth/logout`). Session cookies persist across page
   reloads without storing repository selections in `localStorage`.

When `SINTERGUILD_USERS_URL` is not set, `/api/auth/status` returns `404` and
SinterGuild falls back to the manual bearer-token flow below.

## Run with Docker Compose (token-only mode)

Follow the [full-stack setup](../../examples/fullstack/README.md#start) and
open `http://127.0.0.1:8098/`. Sign in with the management operator token to
enter the three-step setup wizard:

1. **Forge connections:** Add one or more forge accounts (GitHub, GitLab, or
   Forgejo) and click **Next: Machines**.
2. **Machines:** Add a machine to run agents on—either choose **Add built-in
   server** (one-click built-in server via `PUT /api/setup/v1/machines/default`,
   which already has checkout access to all connected forges) or pair an
   external Docker machine. Click **Next: AI providers** (or **Open client
   setup** on a machine).
3. **AI providers:** Pick a ready machine (auto-selected when one machine is
   ready), select an AI provider, choose **Use API key** or **Use
   subscription**, and complete setup. When no Forge subscriber is connected
   yet, choosing **Use subscription** creates and binds one automatically in
   memory for the rest of setup and chats. Click **Open SinterGuild** to move on
   to chat sign-in.

Enter the chat service token once to open **Chat workspace**. In-memory tokens
stay active across **Setup** and **Chats** in the same browser tab, so
reopening **Setup** and returning to chats requires no extra token entry.
Start a session from the centered **Start a new chat** composer (or **New chat**
in the sidebar): choose **Select repository**, pick a machine and ready client,
optionally type an opening prompt, and start the chat. Light and dark modes
follow your system preference automatically.

## Choose a machine and reopen a chat

When more than one machine is available, choose one in **New chat**.
If names repeat, match the ID in the menu to the ID in **Machine connections**. The
form checks that machine's shared clients and the connected subscriber's
account clients. Switching machines keeps the chosen repository. Creation
rechecks the selected client and billing method on the chosen machine.
Use **Refresh machine readiness** after changing client setup or reconnecting
a machine.

Open a chat and bookmark or copy its address. The fragment
`#chat/<machineId>/<agentId>` contains only the two public identifiers.
Configured Agents chats use `default` for the machine ID and still appear
in the chat list. After opening a bookmark or reloading, enter the chat
service token and reconnect your Forge subscriber for account-backed chats.
The address restores the original session, worktree and transcript even in
a browser without a saved repository selection.

If a paired machine is offline, its open chat shows an offline message and
retries the same address. When the machine reconnects, the transcript
continues after the last received event. Choosing another machine for a new
chat leaves the open chat on its owning machine.

Open **Chat actions** in the conversation to archive, restore, or stop that chat.

## Forge subscriber access

For single-operator subscription setup, choose a supported client in **Set up
agent clients** and select **Subscription (provider account)**. If no
subscriber is connected yet, SinterGuild creates and binds one automatically
in memory via `/api/setup/v1/subscribers`, starts provider sign-in without a
manual invite step, and shows an optional copyable **Forge subscriber token**
control in Step 3 so you can save it privately to reconnect after reloading or
in chats. The copy field clears when you leave setup, and the in-memory token
carries directly into chats and paired machines. If a subscriber is already
connected, SinterGuild reuses it without creating a duplicate.

Multi-subscriber and manual controls live in the **Subscriber access** menu in
**Set up agent clients**:

- **Create subscriber invite**: enter a stable subscriber ID and copy the
  single-use code for private delivery. It expires after ten minutes.
- **Connect Forge subscriber**: enter a saved or legacy subscriber token, or
  select **Redeem invite** to exchange an invite code.
- **Disconnect Forge subscriber**: clear the connected subscriber for this
  session.

On a fresh browser, choose **Sign in to chat** and enter the chat service
token. From the chat bar, open **Connect Forge subscriber** and select
**Redeem invite** (or enter a saved or legacy token directly). Save the issued
subscriber token privately and continue to connect this session. Repository
selection is required only when starting a new repository chat. Keep the same
stable ID when rotating a legacy credential so account profiles and chats stay
linked. **Disconnect Forge subscriber** in the chat bar returns to shared
chats.

For Codex device sign-in, open **Set up agent clients** with the management
operator token. Device sign-in requires operator authorization as well as
subscriber proof, including when the subscriber redeemed an invite from chat.

## Add a machine

1. Sign in as a management operator and open **Setup** → **2. Machines**.
   - **Built-in server:** Choose **Add built-in server** (with an optional
     display name) to enable the deployment's built-in agent host (`default`).
     It starts disabled on fresh deployments and can be removed later with
     **Remove machine**.
   - **External machine:** Under **Pair an external machine**, enter a name,
     select any forge connections this machine can fetch from, and choose
     **Generate instructions**. Each connection shows its ID, including
     connections without a name.
2. On the machine, save the copied file as `compose.yaml` in its own
   directory. With Docker Engine, Compose v2 and Bash, run the copied
   commands there. Paste the separate enrollment code at the private
   prompt. The code expires after ten minutes and can be used once.
   The machine needs outbound HTTPS to GHCR, SinterGuild, the Connector
   proxy for private checkouts, and any providers you use. The central
   deployment needs the [one-time ingress setup](../../deploy/prod/README.md#paired-worker-ingress).
3. Keep the page open after entering the code. Once enrollment succeeds, the
   one-time code is cleared and the status moves from **Waiting for machine**
   to **Connecting** while the machine pulls images and starts up, then to
   **Connected**. If the code expires or setup fails on the machine, use
   **Retry pairing**. If a previously connected machine disconnects, check its
   worker service and network. Retrying replaces its existing enrollment or
   offline credential. Run the new commands from the same directory to preserve
   local data. **Revoke pairing** withdraws Connector access, retires the
   identity and disconnects its session.
4. Choose **Open client setup** for the connected machine. Its client
   readiness is checked separately. Select a client and billing method to
   complete setup; any connected or automatically provisioned Forge subscriber
   is reused across paired machines without creating a duplicate. Return with
   **Back to machines** to select another machine.

Each project runs Agents, Checkouts and the outbound worker with no
published ports. Named volumes retain the reconnect credential, local
service credentials, sessions, worktrees and private Codex profiles.
Keep those volumes when recreating the containers.

## Build and test

From this folder with Node.js 24, install the dependencies and start the
Next.js development server with hot reload:

```sh
npm ci --ignore-scripts
npm run dev
```

For production, stop the development server and run:

```sh
npm run build
npm start
```

The App Router exports a static shell. After hydration, the browser opens
repository setup or chat sign-in from its saved selection and chat fragment.
Both launch commands use the same API gateway. In production it also
serves the exported HTML and bundles without a Next.js runtime.

Run the checks against a fresh production build:

```sh
npm run lint
npm run build
npm test
npx playwright install chromium
npm run test:browser
```

Set `CHROMIUM_EXECUTABLE` to use an installed Chromium. The headless browser
tests use deterministic management and chat services and synthetic
enrollment responses.

By default the app listens at
`http://127.0.0.1:8098/` and forwards to the management and chat ports
published by the full-stack example. Stop the Compose SinterGuild container
first to free that port, or choose another local port.

| Environment variable | Default |
| --- | --- |
| `SINTERGUILD_HOST` | `127.0.0.1` |
| `SINTERGUILD_PORT` | `8098` |
| `SINTERGUILD_MANAGEMENT_URL` | `http://127.0.0.1:8083` |
| `SINTERGUILD_CHAT_URL` | `http://127.0.0.1:8097` |
| `SINTERGUILD_PUBLIC_URL` | HTTPS origin from the request Host, or HTTP on loopback. Set explicitly behind ingress that changes Host. |
| `SINTERGUILD_USERS_URL` | In `--dev` mode, defaults to `http://127.0.0.1:8100` when `examples/fullstack/.env` is present; otherwise none (legacy token mode). |
| `SINTERGUILD_USERS_TOKEN` / `SINTERGUILD_USERS_TOKEN_FILE` | none (service bearer for `forge-users` `ResolveSession`) |
| `SINTERGUILD_USERS_COOKIE_NAME` | `forge_users_session` |
| `SINTERGUILD_MANAGEMENT_GATEWAY_TOKEN` / `SINTERGUILD_MANAGEMENT_GATEWAY_TOKEN_FILE` | none (dedicated gateway bearer for `forge-tools-management`) |
| `SINTERGUILD_CHAT_GATEWAY_TOKEN` / `SINTERGUILD_CHAT_GATEWAY_TOKEN_FILE` | none (dedicated gateway bearer for `forge-chat`) |

Build the container from the repository root with
`docker build -f sinterguild/app/Dockerfile -t sinterguild-app .`.

## Preview shared controls

From `sinterguild/ui` with Node.js 24:

```sh
npm ci --ignore-scripts
npm run preview
```

Open the loopback URL printed by Vite (usually `http://127.0.0.1:5173/`).
The sign-in, repository picker, machine and chat examples use synthetic data.
They load and respond with the management, chat and worker services stopped.

From the same directory, run the headless preview smoke test:

```sh
npx playwright install chromium
node --test test/preview.test.mjs
```

Set `SINTERGUILD_CHROMIUM` to use an installed Chromium.

## Browser API

The same-origin gateway forwards client credential setup under
`/api/setup/v1/clients` to Forge Chat. Its [wire contract](../../forge-chat/service/client-setup.md)
describes each route, the operator bearer and the additional subscriber
proof for native sign-in and account-backed chat.

Machine creation, listing, built-in server activation, retry and revocation use
the operator bearer under `/api/setup/v1/machines`. Send `PUT /api/setup/v1/machines/default`
(optional `name`) to enable the built-in server and `DELETE /api/setup/v1/machines/default`
to remove it. Send `name` and optional `connectionIds` to `POST /api/setup/v1/machines`
to pair an external machine. Both create and `POST /api/setup/v1/machines/{machineId}/retry`
return Chat's `machineId`, `enrollmentCode` and `expiresAt` with an
`instructions` object. It contains `compose` and `commands` strings, a
`prerequisites` string array, and the public `sinterGuildUrl`. Copy the
enrollment code separately. The responses use `Cache-Control: no-store`.

Workers use `POST /api/worker/v1/machine-enrollments/exchange`
and upgrade `GET /api/worker/v1/machines/{machineId}/connect` to a WebSocket.
SinterGuild passes both to Forge Chat. See the [machine API](../../forge-chat/service/machines.md).

Read the chat directory at `GET /api/chat/v1/chat-machines` or
`GET /api/setup/v1/chat-machines`. Under the chat prefix, use
`/v1/chat-machines/{machineId}/agents` and
`/v1/chat-machines/{machineId}/chat-metadata`. Under the setup prefix, use
`/v1/chat-machines/{machineId}/clients`. Each supports the methods and
subpaths of its unqualified route. See [chat addressing](../../forge-chat/service/README.md#addressing-a-chat)
for the offline response and legacy behavior.

Direct subscriber provisioning posts `{}` (or an explicit `subscriberId`) to
`/api/setup/v1/subscribers` with the operator bearer and returns
`subscriberId` and `subscriberToken` in a non-cacheable JSON response. Invite
creation posts `subscriberId` to `/api/setup/v1/subscriber-invites` with the
operator bearer. Redemption posts `inviteCode` to
`/api/setup/v1/subscriber-invites/redeem` or
`/api/chat/v1/subscriber-invites/redeem` with the originating screen's bearer.
The non-cacheable responses carry `inviteCode` or `subscriberToken` in JSON.

The gateway forwards management connection and repository requests under
`/api/management/v1/` and chat metadata and agent requests under `/api/chat/v1/`.
The browser submits the corresponding operator or
chat bearer token, kept in memory for that step. Both services enforce their
own authorization on every request, including chat streams. The gateway
has no broker or agent credentials. Serve the app over HTTPS beyond
loopback, preserving the public Host and browser origin headers.

When `SINTERGUILD_USERS_URL` is set, the gateway also proxies allowlisted
browser authentication routes under `/api/auth/` (and OAuth callbacks at
`/auth/callback/{provider}`) to `forge-users/service`, preserving `Cookie` and
`Set-Cookie` headers and allowing safe 3xx redirects only on OAuth login and
callback routes. On `/api/management/`, `/api/chat/`, and `/api/setup/`,
requests without an `Authorization` header that carry the session cookie are
verified via `forge-users` `ResolveSession` and forwarded with the service's
dedicated gateway bearer plus `X-Forge-User-Id` and `X-Forge-User-Role`
(`admin` or `member`), without forwarding cookies. Member sessions receive
`403` on management and operator-only setup routes. Explicit
`Authorization: Bearer` requests and `/api/worker/` routes stay independent of
browser sessions.

See [management](../../forge-tools-management/service/README.md#api),
[chat](../../forge-chat/service/README.md#api), and
[users](../../forge-users/service/README.md#browser-auth-http-api-auth) for the
upstream API contracts.
