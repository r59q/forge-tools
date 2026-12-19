# Production deployment

GitHub Actions deploys to `anchor` after an image publisher on `r59q/forge-tools`
completes successfully on `master`. The completed attempt must include the
push confirmation from the shared Docker workflow. Manual publishers on
`master` can qualify. The deploy job serializes rollouts, and a lock on
`anchor` also protects the rollout if the runner loses its SSH connection.

To deploy manually, open **Actions → deploy-prod** in `r59q/forge-tools`.
Select **Run workflow**, choose the `master` branch, and select **Run workflow**
again. GitHub requires write access to the repository.

The rollout uses `deploy/prod/compose.yaml` from the selected `master` revision
and pulls its current image tags from the registries, including the Forge Tools
`:latest` tags from GHCR. Manual runs skip image publication.

The workflow logs in to Vault with the repository secrets `VAULT_ADDR`,
`VAULT_USERNAME`, and `VAULT_PASSWORD`. Vault must be reachable before the
tunnel starts. The workflow reads these fields from `kv/data/forge-tools`.

| Vault field | Purpose |
| --- | --- |
| `prod.wg_config` | WireGuard configuration |
| `prod.hostname` | SSH destination over the tunnel |
| `prod.ssh_username` and `prod.ssh_private_key` | Deployment SSH account and key |
| `prod.deployment_dir` | Compose directory, absolute or relative to the SSH account's home |
| `prod.sinter_hostname_primary` | SinterGuild public DNS hostname |
| `prod.sinter_hostname_reactor` | Reactor public DNS hostname |

The SSH account needs write access to its home and the deployment directory,
plus Docker Compose v2, Bash, `flock`, `jq`, `curl`, and OpenSSL on `anchor`.
The deployment uses the `forge-tools-prod` Compose project and keeps
`.env` and the named volumes on the host. Back up the broker volume and
`FORGE_BROKER_KEY` together, and keep private backups of `users-data`
(`forge-tools-prod_users-data`).
For interactive Compose commands, use `--project-name forge-tools-prod` and
export `SINTER_HOSTNAME_PRIMARY` and `SINTER_HOSTNAME_REACTOR` from Vault.

If runtime secret setup fails, use the workflow message to check the SSH
account's access to `.env` and its directory, its PATH for `jq` and OpenSSL,
or whether Compose supports `config --format json` and can parse `.env`.
Keep raw Compose output private because it can contain runtime secrets.

The shared Docker network `proxy` must already exist on `anchor` before
deployment. Attach the external nginx to `proxy` and configure it to terminate
TLS for the two Vault hostnames. Proxy `/` to `http://sinterguild:8080` and
`http://reactor:8080` for their respective hostnames. For SinterGuild, pass
`Host` with `proxy_set_header Host $http_host;` and preserve `Origin`,
`Sec-Fetch-Site`, `Cookie`, and `Set-Cookie` headers so Forge Chat and
`forge-users` can check browser requests and maintain `HttpOnly` sessions. Use
`proxy_pass` without a URI suffix to preserve `/api/setup/v1/clients`,
`/api/auth/...`, `/auth/callback/...`, and other request paths, and set
`proxy_redirect off;` so OAuth `Location` redirects are preserved untouched.
Set `proxy_buffering off;` for chat streams. Reactor
advertises webhook URLs as `https://<reactor-hostname>/webhooks/<source-id>`.

The rollout uses `127.0.0.1:7385` to check the SinterGuild home page,
`/api/auth/status`, and the management, chat and setup routes. It uses
`127.0.0.1:7395` for Reactor's unauthenticated subscriptions response.

The deployment streams `prod.wg_config` through `sudo` into a root-owned
temporary directory under `/etc/wireguard`, where Ubuntu's AppArmor profile
allows `wg-quick` to read it. The configuration file has mode `0600`.
The deployment removes the directory after WireGuard teardown or failed startup.

If WireGuard startup fails, the workflow reports the last recognized setup
stage or a known error before interface setup. Use that message to check
the runner or the corresponding part of `prod.wg_config`. For an unrecognized
error before interface setup, check that the runner can use passwordless
`sudo`, that `wg-quick` is installed, and that `prod.wg_config` is a readable
WireGuard configuration with `SaveConfig` set to `true` or `false` if present.
The workflow suppresses raw command output because it can contain Vault values.

Run the local tests from the repository root with Docker Compose v2 and the
same command-line tools installed.

```sh
node --test deploy/prod/*.test.mjs deploy/vault/*.test.mjs
```

## Wipe and start over

To wipe the production installation on `anchor` and leave it stopped for a
clean reinstall, open **Actions → wipe-prod** in `r59q/forge-tools`, choose the
`master` branch, type `wipe-prod` in the confirmation field, and select
**Run workflow**.

The workflow shares the `deploy-prod` concurrency group and host lock so it
cannot overlap with a rollout. It stops and removes all containers, named
volumes, and project networks labeled `com.docker.compose.project=forge-tools-prod`,
leaving the external `proxy` network and `explorer-content/` untouched.

By default, `.env` is kept so manual settings (such as OIDC/GitHub OAuth
credentials, API keys, and `FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL`)
survive the wipe. Check **wipe_env** to also delete `.env` on `anchor`; the
next run of **Actions → deploy-prod** will regenerate all required runtime
secrets from scratch.

## Paired worker ingress

Apply this once to the external nginx for the primary SinterGuild hostname.
Place the map in the nginx `http` context and the location in that hostname's
TLS server. SinterGuild already reaches Chat over the private Compose network.

```nginx
map $http_upgrade $worker_connection {
    default upgrade;
    ''      close;
}

location /api/worker/ {
    proxy_pass http://sinterguild:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $worker_connection;
    proxy_buffering off;
    proxy_read_timeout 90s;
}
```

Keep request bodies and Authorization headers out of proxy logs. Workers
need outbound HTTPS to this origin. The [worker gateway](../../forge-chat/service/machines.md#connection-protocol)
accepts the enrollment POST and authenticated WebSocket upgrade for every
paired machine. Preserve the Chat volume across deployments.

For private checkouts, configure a second HTTPS hostname that workers can
reach. Set `FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL` in the central
`.env` to that origin and redeploy once. On that hostname's nginx TLS
server, expose the Connector discovery and Git routes only.

```nginx
location ~ ^/(?:connections$|g/) {
    proxy_pass http://forge-connector-machine-proxy:8081;
    proxy_set_header Host $http_host;
    proxy_redirect http://$http_host/ https://$http_host/;
}

location / {
    return 404;
}
```

Keep the management API and broker on the internal network. The same
ingress serves every paired machine. Each grant limits fetches to the
connections the operator selects during pairing.

## Users and browser sign-in

`users` (`ghcr.io/r59q/forge-users-service:latest`) runs on the internal
`default` network only with no published host ports. SinterGuild connects to it
at `http://users:8080` using the generated `FORGE_USERS_TOKEN` and forwards
verified user identities to management and chat with dedicated
`FORGE_MANAGEMENT_GATEWAY_TOKEN` and `FORGE_CHAT_GATEWAY_TOKEN` secrets. All
three secrets are generated automatically in `.env` on rollout.

All OIDC and GitHub OAuth variables default to empty so rollouts start cleanly
without external credentials. Existing bearer-token access
(`FORGE_MANAGEMENT_TOKEN`, `FORGE_CHAT_TOKEN`) stays intact alongside browser
sessions.

### OIDC and GitHub OAuth setup

Register the production callback URL on `https://<sinter_hostname_primary>` in
each identity provider (`forge-users` builds `<FORGE_USERS_PUBLIC_URL>/auth/callback/<provider-id>`,
and SinterGuild proxies both `/auth/callback/<provider-id>` and `/api/auth/callback/<provider-id>`):

- **Standard OIDC** (Keycloak, Authentik, Pocket ID, Forgejo, GitLab, Google):
  - Redirect URI: `https://<sinter_hostname_primary>/auth/callback/oidc`
    (or `/auth/callback/<FORGE_USERS_OIDC_ID>` when customized).
  - Set `FORGE_USERS_OIDC_ISSUER`, `FORGE_USERS_OIDC_CLIENT_ID`, and optionally
    `FORGE_USERS_OIDC_CLIENT_SECRET`, `FORGE_USERS_OIDC_ID`,
    `FORGE_USERS_OIDC_DISPLAY_NAME`, `FORGE_USERS_OIDC_SCOPES`, and
    `FORGE_USERS_OIDC_CLIENT_AUTH_METHOD` in `.env`.
- **GitHub OAuth App**:
  - Authorization callback URL:
    `https://<sinter_hostname_primary>/auth/callback/github`.
  - Set `FORGE_USERS_GITHUB_CLIENT_ID` and `FORGE_USERS_GITHUB_CLIENT_SECRET`
    (and optionally `FORGE_USERS_GITHUB_ID` and
    `FORGE_USERS_GITHUB_DISPLAY_NAME`) in `.env`.

Recreate `users` (`compose up -d --no-deps users`) after updating `.env`.
Ensure the external nginx for `sinter_hostname_primary` forwards `/` to
`http://sinterguild:8080` without a URI suffix, sets `proxy_redirect off;`,
and does not strip `Cookie`, `Set-Cookie`, `Origin`, or `Sec-Fetch-Site`.

### First-admin bootstrap and backups

When `users-data` has zero users:

1. **Pre-configured code (recommended):** set `FORGE_USERS_BOOTSTRAP_CODE` in
   `.env` before starting `users`; the service hashes it and never logs it.
   Remove the line from `.env` after claiming admin.
2. **Startup-logged one-time code:** leave `FORGE_USERS_BOOTSTRAP_CODE` unset
   and inspect `compose logs users` once to copy the generated one-time code.
3. Open `https://<sinter_hostname_primary>/`, enter the bootstrap code, and
   sign in with a configured provider to create the initial `admin` account.
   Bootstrap then closes permanently and new users require an admin invite or
   allowlist entry.

Keep and back up the `forge-tools-prod_users-data` volume privately (owned by
UID/GID `65532:65532`, mode `0700`); it holds the SQLite database of user
accounts, linked identities, sessions, invites, and allowlist entries.
SinterGuild remains stateless and has no database volume.

## Set up agent clients

Open the SinterGuild HTTPS URL and sign in with `FORGE_MANAGEMENT_TOKEN`.
Connect a forge and confirm repositories to reach **Set up agent clients**.
Choose a client and select **Save or replace API key** to verify the key and
select it for shared API billing. **Verify API key** checks it without
saving. Use **Continue to chat sign-in**, enter `FORGE_CHAT_TOKEN`, then
choose the client, billing method and repository in **New chat**. On a
return visit, open **Set up agent clients** from chat sign-in or chat,
enter the same operator token, and select **Back to chats** when ready.
A chat token grants shared chat access. Credential changes require the
operator token.

For centrally managed API billing, set `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`
or `GEMINI_API_KEY` in the deployment's `.env` and recreate Agents. Both
`agy` and `gemini` read `GEMINI_API_KEY` for deployment billing while keeping
separate saved keys, source selections and private homes. Production enables
all four clients via `FORGE_AGENTS_CLIENTS` (defaulting to
`claude,codex,gemini,agy`); override it in `.env` and recreate Agents to
offer a subset.
Use **Use deployment API key** to make it the shared default after a
saved key was selected. Each chat retains the billing method selected at
creation and uses the current credential for that method.

| Pinned client | Setup and billing |
| --- | --- |
| Antigravity CLI 1.5.31 | Use a Gemini Developer API key from Google AI Studio (saved in setup or `GEMINI_API_KEY`). Allow Agents outbound HTTPS to `generativelanguage.googleapis.com`. Direct API-key mode exposes only the Gemini Developer API model catalog; subscription-only Cloud Code models are unavailable. Google/Gemini subscription sign-in has no OAuth device-code flow, its browser callback targets container-local loopback and `--no-browser` needs interactive stdin, so it is unavailable here (`canSignIn: false`, HTTP 501 for native sign-in and account-bound chats). [Antigravity setup](../../forge-agents/service/README.md#antigravity-setup) · [Pinned verification](../../forge-agents/service/agy-auth-verification.md) |
| Codex 0.169.0 | OpenAI API keys need Models read and turn access. For ChatGPT account billing, connect a Forge subscriber, choose **Start provider sign-in**, and follow the device prompt. Enable device code login in ChatGPT security settings or ask the workspace admin. Pending flows end on restart. Set `FORGE_AGENTS_CODEX_DEVICE_AUTH=false` to disable account setup. [Headless verification](../../forge-agents/service/codex-auth-verification.md) |
| Claude Code 2.1.326 | Anthropic API keys need Models read and Messages access. The pin's subscription flow needs a private Claude terminal to complete browser authorization. Both Compose deployments default to key setup. An installation offering a private subscriber terminal can enable the assisted flow. [Assisted operator procedure](../../forge-agents/service/README.md#claude-setup) · [Pinned verification](../../forge-agents/service/claude-auth-verification.md) |
| Gemini CLI 0.68.0 | Use a Gemini Developer API key from Google AI Studio. Allow Agents outbound HTTPS to `generativelanguage.googleapis.com`. Google sign-in is unavailable here. The callback targets the browser's loopback and the manual flow requires an interactive CLI. [Pinned verification](../../forge-agents/service/gemini-auth-verification.md) |

To provision a subscriber, open **Set up agent clients** with the management
operator token. Choose **Create subscriber invite**, enter a stable subscriber
ID, and deliver the ten-minute, single-use code privately to the subscriber.
With a fresh browser, the subscriber chooses **Sign in to chat** and enters
the chat service token. From chat or client setup, they select **Connect Forge
subscriber**, then **Redeem invite**, and save the issued token privately
before continuing.
After a reload, sign in again and enter the saved token under **Connect
Forge subscriber**. **Disconnect Forge subscriber** returns to shared chats.
Codex device sign-in requires the management operator token in client setup
and subscriber proof, including for a subscriber enrolled from chat.

Existing subscribers can keep using their legacy credentials and stable IDs.
For manual legacy provisioning, generate a separate credential with
`openssl rand -hex 32`. Give it privately to the subscriber and hash its
exact text with `printf '%s' "$subscriber_token" | sha256sum`. In the
deployment `.env`, set `FORGE_CHAT_SUBSCRIBERS_JSON` to a single-quoted JSON
object mapping stable legacy subscriber IDs to hex digests. The rollout
initializes an empty legacy registry for new deployments. Recreate Forge
Chat after changing the legacy registry, and retain the same ID when rotating
a legacy credential to preserve access to existing accounts and chats.
[Subscriber and delegation configuration](../../forge-chat/service/client-setup.md#service-authorization).

Compose supplies the management operator bearer to Forge Chat as a file
and shares a generated `FORGE_AGENTS_DELEGATION_TOKEN` between Chat and Agents.
When rotating the management token, recreate Forge Chat along with management.
When rotating the delegation bearer, recreate Chat and Agents together.
Keep the Chat volume across rollouts. Its private `/chat-data/subscribers.db`
holds enrolled subscriber IDs, credential digests, and outstanding invites.
Keep the Agents volume as well. It holds shared key configuration,
selected methods, transcripts and subscriber profiles. CLI processes use
private homes under `/agents-data/credentials`. The image's `/home/agent`
is the service home. Use a dedicated installation per trust boundary
with the shared-UID local executor.

## Recover the Forge Agents volume

The Agents service runs as UID/GID `65532:65532` and requires a private
`/agents-data` directory. A fresh Docker volume inherits the directory
metadata from the image. A populated volume keeps its own metadata across
container recreation. This volume also holds private client keys and native
subscriber profiles. Restrict its backups to the service owner and restore
those files with their original permissions. See the
[Forge Agents private storage requirements](../../forge-agents/service/README.md#client-credentials).

Before replacing a failed container, record its image ID, repository
digests, and source revision on `anchor`. For the reported container:

```sh
image_id=$(docker container inspect --format '{{.Image}}' d5bdf93e93b8)
docker image inspect --format \
  '{{.Id}} {{json .RepoDigests}} {{index .Config.Labels "org.opencontainers.image.revision"}}' \
  "$image_id"
```

Compare the revision label to the image build history. A missing container
or missing image metadata can leave the original digest unknown.

From the production Compose directory, with the hostname variables set as
described above, stop Agents:

```sh
compose() { docker compose --project-name forge-tools-prod --env-file .env -f compose.yaml "$@"; }
compose stop agents
```

Back up the `forge-tools-prod_agents-data` volume, then repair it in place
and recreate the service:

```sh
compose run --rm --no-deps -T --user 0:0 --entrypoint /bin/sh agents -ec \
  'chmod 0700 /agents-data && chown 65532:65532 /agents-data'
compose up -d --no-deps --force-recreate agents
compose exec -T agents stat -c '%a %u:%g' /agents-data
```

The repair can be repeated. It updates only the volume root and leaves
SQLite, transcripts, and workspace files in place. The final check should
show `700 65532:65532`. Use an authenticated `GET /v1/agents` to confirm
that existing agent IDs still appear after recreation.
