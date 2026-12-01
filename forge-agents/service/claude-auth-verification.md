# Claude Code 2.1.326 verification

The probe used the published Linux amd64 Forge Agents image manifest
`sha256:027d77ef7325c0e844a390fd11dd954697faa1305467cbb445c13064b6c6c30f`.
Its build history installs `@anthropic-ai/claude-code@2.1.326`. The
image's unmodified `/usr/local/bin/claude` reported `2.1.326 (Claude Code)`.
The local run used the extracted image filesystem in a Linux user namespace
with UID/GID 65532, a new private home and noninteractive streams.

| Probe | Observed result |
| --- | --- |
| Native `auth login --help` | Offers `--claudeai` for subscriptions and `--console` for API billing. |
| `auth login --claudeai` with closed stdin and no browser | Printed a browser authorization link and a prompt to paste a code. Waited until terminated. The service has no subscriber terminal or private callback for this exchange. |
| `auth status --json` | Fresh home returned exit 1 and method `none`. An invented key returned exit 0 and `api_key`. A synthetic native cache returned exit 0 and `claude.ai`. Status alone cannot verify a key. |
| Anthropic Models API | Returned HTTP 401 for a synthetic invalid key. |
| Key-selected print turn with a synthetic cached login and competing project key | The loopback Messages server received the selected key in `x-api-key` and no bearer. The CLI returned the simulated assistant result. |
| Account-selected print turn with a competing project key | The server received the synthetic subscriber bearer and no API-key header. The CLI returned the simulated assistant result. |

The rebuilt Agents service also ran with this CLI in the offline namespace.
Through REST, a synthetic native profile progressed from pending to completed
and ready. Removing the synthetic login produced `needs_setup`. Starting
another attempt and cancelling it returned `cancelled`.

The Messages probe runs offline. It constructs its own synthetic cache in
a temporary directory and removes it afterwards. The provider only invokes
Claude to inspect native status. Repeat the same probe against a local build
from the repository root.

```sh
docker build -f forge-agents/service/Dockerfile -t forge-agents-probe .
docker run --rm -i --network none --entrypoint node forge-agents-probe \
  < forge-agents/service/testdata/claude-image.cjs
```

For live acceptance, verify an end-user-owned key and run one key-selected
turn. In an installation offering the private terminal, have a test subscriber
complete the browser step directly in Claude. Poll to completion, run an
account turn and confirm the billing source. Sign out and confirm another
account turn fails. These live authenticated requests require operator access.
