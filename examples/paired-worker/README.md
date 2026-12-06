# Pair an existing Agents deployment

For a fresh machine, use the [generated SinterGuild Compose setup](../../sinterguild/app/README.md#add-a-machine).

Use this Compose project on a worker with Docker Compose v2 and outbound HTTPS
access to SinterGuild. Run Agents and its Checkouts service on the worker's
private Docker network. Keep their worktree mount at the same path and retain
their data volumes. The worker service publishes no ports.

Set these variables in the local Compose environment.

| Variable | Value |
| --- | --- |
| `SINTERGUILD_URL` | Public HTTPS origin with the [worker ingress](../../deploy/prod/README.md#paired-worker-ingress) enabled |
| `LOCAL_AGENTS_NETWORK` | Existing Docker network containing local Agents |
| `LOCAL_AGENTS_URL` | Local REST origin, defaults to `http://agents:8080` |
| `LOCAL_AGENTS_TOKEN_FILE` | Absolute path to this machine's Agents bearer file |
| `LOCAL_AGENTS_DELEGATION_FILE` | Absolute path to this machine's distinct Agents delegation bearer file |

Use private bearer files outside the repository, readable by container UID
65532. Configure the same files on local Agents. Create a machine in
SinterGuild with no checkout connections selected, then follow the [private enrollment command](../../forge-chat/service/machines.md#worker-invocation)
from this folder. Repeat on the second machine with its own local credentials,
code and volume.

Restart with `docker compose restart worker`. The same machine should return
to **Connected**. Revoking it in SinterGuild closes its connection. Any
existing local Checkouts credentials are managed by that deployment.
