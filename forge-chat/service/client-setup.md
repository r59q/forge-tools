# Client setup and account turns

SinterGuild sends these requests to Forge Chat. The public setup prefix is
`/api/setup`. Chat operations keep their `/api/chat` prefix. Remove the
prefix to get the Forge Chat REST path. Chat forwards provider setup to
Forge Agents on the same REST paths. Chat verifies subscriber proofs locally
and handles direct enrollment and invites in its own registry.

To select a machine, read `GET /api/setup/v1/chat-machines` and use
`/api/setup/v1/chat-machines/{machineId}/clients` in place of
`/api/setup/v1/clients` on every setup call. Use that machine for device
approval, polling, readiness and chat creation. Each machine maintains its
own provider sessions for the verified subscriber.

| Method and path | Request | Success response |
| --- | --- | --- |
| `GET /v1/clients` | Optional `?source=account` to check the caller's account | `{"clients":[...]}` |
| `POST /v1/clients/{client}/key/verify` | `{"key":"…"}` | `{}` |
| `PUT /v1/clients/{client}/key` | `{"key":"…"}` to verify and save or replace | `{}` |
| `DELETE /v1/clients/{client}/key` | Empty | `{}` |
| `PUT /v1/clients/{client}/source` | `{"source":"saved"}` or `{"source":"environment"}` | `{}` |
| `POST /v1/clients/{client}/sign-in/start` | Empty | Progress |
| `GET /v1/clients/{client}/sign-in` | Empty | Progress |
| `POST /v1/clients/{client}/sign-in/cancel` | Empty | Progress |
| `POST /v1/clients/{client}/sign-in/sign-out` | Empty | Progress |

Clients are `agy`, `claude`, `codex` and `gemini`. Each listing entry has `client`,
`source` (environment, saved or account), `state` (ready, needs_setup or
needs_attention), and boolean `deploymentKey`, `canSaveKey` and `canSignIn`.
Progress has a `phase` (pending, completed, cancelled, expired or denied).
Only pending progress may include the provider's approved `instruction` for
the initiating subscriber. The Agents provider owns extraction of that field
from CLI output. Display it as text. Status listings omit instructions.

### Antigravity setup text

Antigravity (`agy`) capabilities are deployment-reported through
`deploymentKey`, `canSaveKey` and `canSignIn` in the status listing. Do not
assume fixed key or sign-in support across deployments.

Offer API key controls only when `canSaveKey` is true, and allow switching
between shared sources when supported by the deployment. Offer subscriber
sign-in only when `canSignIn` is true. When a capability is false or a setup
endpoint returns 501, explain that this deployment does not support that setup
method for `agy`.

When `canSignIn` is true, display pending `instruction` text only to the
initiating subscriber and clear it on every terminal phase. Start
account-backed chats with `credentialSource: "account"`.

### Claude setup text

Offer **Set up Anthropic API key** when `canSaveKey` is true. When
`canSignIn` is false or setup returns 501, explain that this deployment
cannot offer private Claude login. Choosing an API key is an explicit
billing decision.

When `canSignIn` is true, offer **Sign in through Claude Code**. Display
the pending instruction only to the initiating subscriber. They complete
Anthropic's browser step in the operator-provided Claude terminal.
SinterGuild polls for completion. Never request a password, OAuth code,
session token or native credential file. Clear the instruction on every
terminal phase. After cancellation, denial or expiry, offer a fresh
attempt. If an existing account loses readiness, offer a new login. Start account chats with `credentialSource: "account"`.
[Operator steps and readiness checks](../../forge-agents/service/README.md#claude-setup).

### Codex setup text

When `canSignIn` is true, offer **Sign in with ChatGPT**. Tell subscribers
to enable device code login in ChatGPT security settings or ask their
workspace admin. Show the pending instructions to the initiating
subscriber and clear them when the flow ends. If a code expires,
offer to start again. If sign-in is denied, suggest checking the account
or workspace setting before retrying.

When `canSignIn` is false or the sign-in endpoint returns 501, show
“ChatGPT device sign-in is unavailable. Use an OpenAI API key for Codex.”
Offer **Set up API key** when `canSaveKey` is true. Saving a key selects
shared API billing for future chats that use the default source. An
account-backed chat explicitly selects `account`.

### Gemini setup text

Gemini advertises `canSaveKey: true` and `canSignIn: false`. Explain that
the deployment has no private Google sign-in channel and show the Gemini
API key controls. The operator can verify a Google AI Studio key, save
it for shared billing, or explicitly select a configured deployment key.
[Gemini setup and network requirements](../../forge-agents/service/README.md#gemini-setup).

## Browser authorization

Send the management operator bearer for setup. The status listing also
accepts the chat bearer. Send the chat bearer for agent and metadata routes.
Account status, native sign-in (including polling), and account-backed chat
require an additional `X-Forge-Subscriber-Token` with the individual's
credential. Keep both browser credentials in memory. An omitted subscriber
credential leaves ordinary deployment-key chat available.

Alternatively, when gateway authentication is enabled, a trusted gateway can
authenticate requests with its dedicated bearer plus verified `X-Forge-User-Id`
(`[A-Za-z0-9_-]{1,64}`) and `X-Forge-User-Role` (`admin` or `member`) headers.
`admin` replaces the operator bearer across setup, native sign-in, machines,
subscriber enrollment and chat; `member` replaces the chat bearer across
metadata, directory, client readiness (including `?source=account`) and agents,
while operator-only routes return `403 Forbidden`. Both gateway roles
automatically bind `X-Forge-User-Id` as `X-Forge-Subscriber` with no
`X-Forge-Subscriber-Token` needed, and any client-supplied
`X-Forge-Subscriber-Token` is ignored. Legacy bearers and `Grpc-Metadata-*`
headers never trust gateway identity headers.

Create an account-backed chat with `POST /api/chat/v1/agents` and
`"credentialSource":"account"` alongside the usual creation fields.
Send the subscriber credential again on later agent requests. A caller
cannot supply the owner of the profile in a URL or request body.

## Subscriber enrollment

| Browser POST path | Browser bearer | JSON request | JSON response |
| --- | --- | --- | --- |
| `/api/setup/v1/subscribers` | Management operator | Empty, `{}` or `{"subscriberId":"…"}` | `{"subscriberId":"…","subscriberToken":"…"}` |
| `/api/setup/v1/subscriber-invites` | Management operator | `{"subscriberId":"…"}` | `{"inviteCode":"…"}` |
| `/api/setup/v1/subscriber-invites/redeem` | Management operator | `{"inviteCode":"…"}` | `{"subscriberToken":"…"}` |
| `/api/chat/v1/subscriber-invites/redeem` | Chat | `{"inviteCode":"…"}` | `{"subscriberToken":"…"}` |

Direct provisioning (`POST /v1/subscribers` on Forge Chat) enrolls an
immediately active subscriber in one step for an authenticated management
operator. Omit `subscriberId` (send an empty body or `{}`) to generate a unique
valid ID automatically, or provide an explicit nonempty `subscriberId`. The
returned `subscriberToken` works immediately as `X-Forge-Subscriber-Token` for
`?source=account`, native sign-in and account-backed agent requests.

Invite creation and redemption remain available for multi-subscriber delivery.
Each invite POST takes exactly one nonempty string field (`subscriberId` or
`inviteCode`). Direct provisioning and invite creation accept only the
management operator bearer; missing, invalid, chat, delegation or duplicate
`Authorization` headers are rejected. Forge Chat accepts either the chat or
operator bearer on redemption. Redemption needs no subscriber proof and always
takes the stable ID from the invite. Chat-only callers cannot provision
subscribers or access another subscriber's account status, sign-in flow or
account-backed agents without that subscriber's `X-Forge-Subscriber-Token`.

All enrollment routes require same-origin browser requests and reject
non-canonical paths, query strings and malformed or unexpected JSON fields.
IDs are case-sensitive and use 1–64 ASCII letters, numbers, underscores or
hyphens. An invite reserves its ID for ten minutes and can be redeemed once.
Supplying a legacy or enrolled ID, or one with an unexpired invite, returns
`409 Conflict`. After an invite expires, the operator can reissue an invite or
directly enroll the same ID.

- `200 OK`: enrollment succeeded, with `Cache-Control: no-store` and
  `Content-Type: application/json`.
- `400 Bad Request`: malformed or unexpected body, invalid `subscriberId`,
  query string, or unknown, expired or used invite code.
- `401 Unauthorized`: missing, invalid, chat (on operator-only routes),
  delegation or duplicate bearer authority.
- `403 Forbidden`: cross-origin POST.
- `404 Not Found`: non-canonical path.
- `409 Conflict`: `subscriberId` matches a legacy, enrolled or unexpired
  pending record.
- `503 Service Unavailable`: subscriber registry is unavailable or storage
  failed.

Save the returned `subscriberToken` securely when it is issued; Forge Chat
stores only its SHA-256 digest in `subscribers.db` and never returns it again.
Copy invites and share them privately with the intended subscriber; a used
invite cannot recover the token. Send and return enrollment secrets only in
request and response JSON bodies. Keep them out of URLs, redirects, headers,
error bodies and logs. Forge Chat never forwards subscriber tokens or invite
codes to Forge Agents.

## Service authorization

Configure Forge Chat with these read-only files (or the corresponding flags).

| Environment | Flag | Contents |
| --- | --- | --- |
| `FORGE_CHAT_OPERATOR_TOKEN_FILE` | `--operator-token-file` | Same operator bearer as management |
| `FORGE_CHAT_DELEGATION_TOKEN_FILE` | `--delegation-token-file` | Dedicated internal bearer shared only with Agents |
| `FORGE_CHAT_SUBSCRIBERS_FILE` | `--subscribers-file` | JSON object mapping stable subscriber IDs to hex SHA-256 token digests |
| `FORGE_CHAT_GATEWAY_TOKEN_FILE` | `--gateway-token-file` | Optional dedicated bearer shared only with the trusted user gateway |
| `FORGE_CHAT_GATEWAY_TOKEN_ENV` | `--gateway-token-env` | Optional variable name holding the dedicated gateway bearer |

Use distinct operator, chat, ordinary Agents, delegation and gateway bearers.
Choose at most one gateway token source; startup rejects collisions between the
gateway bearer and the chat, Agents, operator or delegation bearers.
For the optional legacy file, provision an independent random 32-byte
credential per subscriber, for example with `openssl rand -hex 32`.
Hash the exact text without a trailing
newline. IDs use 1–64 letters, numbers, underscores or hyphens. Keep the
same ID when rotating its credential. Restart Forge Chat after changing
the subscriber file.

With delegation enabled, Forge Chat stores invite and subscriber token digests
in an owner-only `subscribers.db` under `FORGE_CHAT_DATA_DIR`. Forge Chat
refuses to start if a legacy ID or digest overlaps an enrolled account or an
unexpired invite.

Setup and account access are optional in a key-only deployment. SinterGuild
uses its existing chat URL.

Forge Chat strips browser and gateway identity headers. On the configured
upstream, ordinary chat uses the existing Agents bearer. For operator, verified
subscriber, or gateway-authenticated requests it sends the delegation bearer in
`Authorization`, plus `X-Forge-Operator: true` only for operator setup and
`X-Forge-Subscriber` only for a verified subscriber or gateway `X-Forge-User-Id`.
If `--delegation-token-file` is unset, delegated calls to `default` fail closed
with HTTP 503 rather than downgrading to the ordinary Agents bearer.
The subscriber credential itself stops at Forge Chat. Agents must accept
these assertions **only** with its dedicated delegation bearer, including
on direct REST and gRPC calls. Resolve the profile from the verified subject
and check the persisted binding on every billed continuation. Ignore caller
identity in bodies, query parameters and gRPC gateway metadata overrides.

For enrolled workers, Forge Chat passes the verified operator and subscriber
assertions over the selected machine session. Browser proofs and deployment
bearers stay at Forge Chat. The worker transport must authenticate that
session and the worker must enforce the same owner checks as Agents.

The Agents API implementation belongs to issue #180, browser controls to
#179 and Compose secret mounts and integrated verification to #184.
