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
`FORGE_BROKER_KEY` together. Agent provider keys may be added to `.env` when needed.
For interactive Compose commands, use `--project-name forge-tools-prod` and
export `SINTER_HOSTNAME_PRIMARY` and `SINTER_HOSTNAME_REACTOR` from Vault.

If runtime secret setup fails, use the workflow message to check the SSH
account's access to `.env` and its directory, its PATH for `jq` and OpenSSL,
or whether Compose supports `config --format json` and can parse `.env`.
Keep raw Compose output private because it can contain runtime secrets.

The shared Docker network `proxy` must already exist on `anchor` before
deployment. Attach the external nginx to `proxy` and configure it to terminate
TLS for the two Vault hostnames. Proxy `/` to `http://sinterguild:8080` and
`http://reactor:8080` for their respective hostnames. Use `proxy_pass` without a
URI suffix to preserve request paths. Reactor advertises webhook URLs as
`https://<reactor-hostname>/webhooks/<source-id>`.

The rollout uses `127.0.0.1:7385` for the SinterGuild home page and its two
authenticated gateway routes. It uses `127.0.0.1:7395` for Reactor's
unauthenticated subscriptions response.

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

## Gemini in Forge Agents

With [operator setup enabled](../../forge-chat/service/client-setup.md#service-authorization),
operators can verify and save a Gemini Developer API key in SinterGuild.
The existing `GEMINI_API_KEY` deployment source is also available for
centrally managed keys. Allow Agents direct outbound HTTPS to
`generativelanguage.googleapis.com` for key verification and turns.
The browser reaches setup through the existing SinterGuild HTTPS route.

Google sign-in needs a browser-local callback tunnel or a private terminal
for the CLI's manual flow. This topology provides neither. Use shared
Gemini API billing and keep the Agents data volume private.
[Gemini setup and verification](../../forge-agents/service/README.md#gemini-setup).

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
