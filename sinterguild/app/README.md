# SinterGuild

Connect a forge, pick repositories, and start a chat in a worktree from a
single mobile-friendly page.

## Run with Docker Compose

Follow the [full-stack setup](../../examples/fullstack/README.md#start) and
open `http://127.0.0.1:8098/`. Sign in with the management operator token,
add a forge connection, and confirm the repositories. In **Set up agent
clients**, verify the readiness and billing method for each client. Set up
an API key or connect a Forge subscriber to use supported provider account
sign-in. Once a client is ready, enter the chat service token. Choose **New
chat**, choose the machine, select a ready client and billing method, and
pick a repository.

If you leave setup after adding a connection, sign in again to pick from
the saved connections. You can add another connection from the picker or
reload the repository list if it is unavailable or empty.

The app saves the repository identities in local storage for this origin.
Later visits start at chat sign-in. Reopen **Set up agent clients** from
sign-in or chat using the management operator token. The chat token grants
shared access. The repository selection only supplies choices for new chats.

## Choose a machine and reopen a chat

When more than one machine is available, choose one in **New chat**. The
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

## Forge subscriber access

In **Set up agent clients**, the management operator selects **Create
subscriber invite**, enters a stable subscriber ID, and copies the code for
private delivery. The code expires after ten minutes and can be used once.

On a fresh browser, choose **Sign in to chat** and enter the chat service
token. From chat or client setup, open **Connect Forge subscriber** and
select **Redeem invite**. Enter the code, save the issued subscriber token
privately, and continue to connect this session. Repository selection is
required only when starting a new repository chat.

After reloading, sign in again and enter the saved token under **Connect
Forge subscriber**. Existing subscribers can enter their legacy token there
too. Keep the same stable ID when rotating a legacy credential so account
profiles and chats stay linked. **Disconnect Forge subscriber** returns to
shared chats.

For Codex device sign-in, open **Set up agent clients** with the management
operator token and connect the subscriber. Device sign-in requires separate
operator authorization as well as subscriber proof, including when the
subscriber redeemed an invite from chat.

## Add a machine

1. Sign in as a management operator and open **Set up agent clients** →
   **Add a machine**. Enter a recognizable name and select **Generate
   instructions**.
2. On the machine, install the listed prerequisites, save the copied
   Compose file as directed, and run the copied commands. Use the displayed
   SinterGuild URL and enter the enrollment code at the worker’s private
   prompt. The code expires after ten minutes and can be used once. Keep it
   out of URLs, shell history, and logs.
3. Keep the page open until **Waiting for machine** changes to
   **Connected**. If the code expires, use **Retry pairing**. If the machine
   is disconnected, check its worker service and network. Retrying replaces
   its existing enrollment or offline credential. **Revoke pairing**
   retires the machine identity and disconnects any active session.
4. Choose **Open client setup** for the connected machine. Its client
   readiness is checked separately. Reuse your connected Forge subscriber
   and complete Codex device approval on each machine that needs it. Return
   with **Back to machines** to select another machine.

The view accepts generated instructions on a create or retry response in an
optional `instructions` object with `compose` and `commands` strings, a
`prerequisites` string array, and a public `sinterGuildUrl`. The top-level
`enrollmentCode` stays separate from these fields. Forge Chat issues the code and expiry.
For a deployment without generated Compose instructions, use the
[worker Compose example](../../examples/paired-worker/) to pair an existing
local Agents service.

## Build and test

From this folder with Node.js 24 or newer:

```sh
npm ci --ignore-scripts
npm run lint
npm test
npx playwright install chromium
npm run test:browser
```

Set `CHROMIUM_EXECUTABLE` to use an installed Chromium. The headless browser
tests use deterministic management and chat services and synthetic
enrollment responses.

Run `npm start` after building. By default the app listens at
`http://127.0.0.1:8098/` and forwards to the management and chat ports
published by the full-stack example. Stop the Compose SinterGuild container
first to free that port, or choose another local port.

| Environment variable | Default |
| --- | --- |
| `SINTERGUILD_HOST` | `127.0.0.1` |
| `SINTERGUILD_PORT` | `8098` |
| `SINTERGUILD_MANAGEMENT_URL` | `http://127.0.0.1:8083` |
| `SINTERGUILD_CHAT_URL` | `http://127.0.0.1:8097` |

Build the container from the repository root with
`docker build -f sinterguild/app/Dockerfile -t sinterguild-app .`.

## Browser API

The same-origin gateway forwards client credential setup under
`/api/setup/v1/clients` to Forge Chat. Its [wire contract](../../forge-chat/service/client-setup.md)
describes each route, the operator bearer and the additional subscriber
proof for native sign-in and account-backed chat.

Machine creation, listing, retry and revocation use the operator bearer under
`/api/setup/v1/machines`. Workers use `POST /api/worker/v1/machine-enrollments/exchange`
and upgrade `GET /api/worker/v1/machines/{machineId}/connect` to a WebSocket.
SinterGuild passes both to Forge Chat. See the [machine API](../../forge-chat/service/machines.md).

Read the chat directory at `GET /api/chat/v1/chat-machines` or
`GET /api/setup/v1/chat-machines`. Under the chat prefix, use
`/v1/chat-machines/{machineId}/agents` and
`/v1/chat-machines/{machineId}/chat-metadata`. Under the setup prefix, use
`/v1/chat-machines/{machineId}/clients`. Each supports the methods and
subpaths of its unqualified route. See [chat addressing](../../forge-chat/service/README.md#addressing-a-chat)
for the offline response and legacy behavior.

Invite creation posts `subscriberId` to `/api/setup/v1/subscriber-invites`
with the operator bearer. Redemption posts `inviteCode` to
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

See [management](../../forge-tools-management/service/README.md#api) and
[chat](../../forge-chat/service/README.md#api) for the upstream API contracts.
