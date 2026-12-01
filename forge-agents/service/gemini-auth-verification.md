# Gemini CLI 0.68.0 verification

The probe extracted the published Linux amd64 Forge Agents image
`sha256:a04add5e27b3409390944d76dca662d10638c7b1362118b9f0a68b721a3c0c2a`.
Its build installs `@google/gemini-cli@0.68.0`, and the unmodified
`gemini --version` printed `0.68.0` as UID/GID `65532:65532`.

| Probe | Observed result |
| --- | --- |
| Native OAuth in a fresh headless home | The CLI exited 41 because manual authorization requires an interactive terminal. |
| Browser launch as UID 65532 | With a display variable and a launcher stub to capture the URL, the CLI's ACP OAuth method produced an `accounts.google.com` URL and a random-port `http://127.0.0.1:<port>/oauth2callback` redirect. |
| External Chromium | Google displayed the sign-in page over HTTPS. Navigation to the CLI's loopback redirect returned `ERR_CONNECTION_REFUSED`. A simulated denial sent inside the CLI's network namespace reached the listener and the CLI reported the denial. |
| Subsequent invocation | The CLI recognized a synthetic `.gemini/oauth_creds.json`, logged that the cached credential was invalid, and exited 41 headlessly. |
| Live Gemini Models API | Google returned HTTP 400 with `API_KEY_INVALID` for an invented key. The rebuilt service reported an invalid deployment key as `needs_attention` and rejected an invalid saved key. |
| Stream turn and MCP | The CLI skipped a service-user-owned system settings file. With the root-owned template, the offline model fixture received the selected header and the MCP fixture received the scoped bearer. The turn completed despite competing workspace settings, environment values and a synthetic native cache. |

The root-owned template and rebuilt service were tested in an isolated
image filesystem with root mapped into a Linux user namespace. The
user-owned settings rejection and browser callback used the image's
service UID. The worker had no Docker runtime.

Production nginx routes to SinterGuild, which proxies setup requests to
Forge Chat and Agents. The OAuth redirect addresses the browser's own
loopback. `OAUTH_CALLBACK_HOST` changes the listener bind address, while
the redirect stays on `127.0.0.1`. The CLI's manual flow uses
`codeassist.google.com/authcode` and expects the code in its interactive
terminal. Forge Agents has neither a private terminal for Gemini nor a
callback tunnel. Google sign-in is unavailable, including start, poll,
cancel and sign-out. [Google's authentication guide](https://geminicli.com/docs/get-started/authentication/).

The worker used synthetic credentials throughout. Google account consent,
token exchange, reuse of a valid cached login, and live generation with
a valid key were unverified. A cache entry by itself is insufficient
for authentication. The pinned CLI checks the cached access token with
Google and may refresh it before use.

Repeat the isolated model and MCP probe from the repository root.

```sh
docker build -f forge-agents/service/Dockerfile -t forge-agents-probe .
docker run --rm -i --network none --entrypoint node forge-agents-probe \
  < forge-agents/service/testdata/gemini-image.cjs
```

In a deployment with operator setup enabled, verify and save a test key
from Google AI Studio. Run a small Gemini chat and confirm saved API
billing. If a deployment key is provisioned, select it separately and
confirm a new chat uses deployment API billing.
