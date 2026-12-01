# Codex 0.169.0 headless verification

The service Dockerfile pins `@openai/codex@0.169.0` and the Node Alpine
image index `sha256:8a32c8cf649a49915a66e81e7a609223c708d0adabf288ee3f4077d765542f85`.
The probe used that index's Linux amd64 filesystem (Node 24.22.2 and
Alpine 3.24.3), the Dockerfile's Alpine packages, and the official
`0.169.0-linux-x64` npm package. It ran the bundled musl executable
directly under PRoot as UID/GID 65532, with a private `CODEX_HOME` and
noninteractive I/O. Docker and the npm launcher were outside this probe.

## Pinned CLI and live endpoints

| Probe | Observation |
| --- | --- |
| `codex --version` and `codex login --help` | Reports `codex-cli 0.169.0` and supports `--with-api-key` on stdin and `--device-auth`. |
| `codex login status` in a fresh home | Reports `Not logged in`, including with both key environment variables set. |
| `codex login --with-api-key` with a synthetic key | Exits successfully and writes `auth.json` with mode 0600. It reports that authentication is checked on a request. Status reports a configured key. |
| `GET https://api.openai.com/v1/models` with a synthetic invalid key | OpenAI returns HTTP 401. |
| `codex login --device-auth` with file storage and the official issuer | Emits the official verification URL and a one-time code in the expected prompt format. The probe discarded the code and stopped before approval. No auth cache was created. |

The pinned CLI describes a 15-minute device window. It polls through 403
and 404 responses, so a rejection that the upstream service represents as
one of those statuses can surface as expiry. Explicit failures surface as
denial. An unsupported or disabled login returns the setup capability error.

## Pinned CLI with simulated provider responses

- With a cached key present and ephemeral auth selected, setting only
  `OPENAI_API_KEY` sent an unauthenticated Responses request. Setting
  `CODEX_API_KEY` sent that key and produced `turn.completed` from the
  loopback Responses fixture.
- A loopback device issuer returned a pending response, then authorized
  a synthetic personal account. The pinned binary wrote a mode-0600
  ChatGPT cache. A new process reported `Logged in using ChatGPT`. A
  third process used that cache's access token and emitted
  `turn.completed` against the loopback Responses fixture.

## Go service tests

The service suite uses the production Codex provider with a fake Codex
executable and simulated Models responses. It exercises deployment and
saved keys, rejected keys and replacement, subscriber scope and restart,
mixed credentials, sign-out, and pending, cancelled, denied, expired and
unsupported device flows. It checks that setup diagnostics and known
credential values stay out of public responses, turn output and logs.

For a live acceptance check, use a test project key with Models read
access and a test ChatGPT subscriber with device code login enabled.
Verify the key and run a key turn. Complete sign-in through the subscriber
UI, run an account turn, then restart Agents with the same data volume
and run another account turn. These live authenticated turns and browser
approval require operator-provided test access.

[Codex 0.169.0 release](https://github.com/openai/codex/releases/tag/rust-v0.169.0) ·
[OpenAI headless sign-in guide](https://learn.chatgpt.com/docs/auth#login-on-headless-devices)
