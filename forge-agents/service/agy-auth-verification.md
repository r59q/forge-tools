# Antigravity CLI 1.5.31 headless verification

The service Dockerfile pins Google Antigravity CLI `1.5.31` (release
`1.5.31-6688508300099584`), downloading Google's static Linux musl archives
with SHA-512 verification:

- `linux/amd64`: `11a0ce133eaa77ecfe392b569a25eea1fda26f2a468d975f466dddb16b943c5699d522681913106d2b36f375af59cc3c2878196385224a9208e1dd60e1b5a0f6`
- `linux/arm64`: `7be88be634e9bfa30189c5660c71ef2f0e5b24392c4468ae96b83dbb331880b79b68c7afee190c74f891a7486d52b22da5cea8d9dd71246f30f6ec0269cdb00e`

The probe downloaded the pinned `linux-x64-musl` archive, verified its SHA-512
digest, and ran the static binary directly as an unprivileged noninteractive
Linux user with a fresh mode-0700 private `HOME`, closed stdin, no D-Bus
secret service, and no graphical display (plus a separate `DISPLAY=:0` launcher
stub to inspect browser redirects). The worker had no Docker runtime or
user-namespace UID mapping (`unshare` returned `EPERM`), so execution as
UID/GID `65532:65532` under `--network none` is enforced by the repeatable
image probe below.

## Pinned CLI and live endpoints

| Probe | Observed result |
| --- | --- |
| `agy --version` and `agy login --help` | Prints `1.5.31`. `login` supports only `--no-browser` and `--status`. `agy login --device-auth` exits 2 (`flags provided but not defined: -device-auth`). |
| `agy login --status` in a fresh home | Exits 1 (`not signed in; run 'antigravity login' to sign in`), including when `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `ANTIGRAVITY_API_KEY` or `AGY_API_KEY` are set without `modelProvider`. |
| Headless turn in a fresh home | Prints an `accounts.google.com` PKCE URL (`redirect_uri=https://antigravity.google/oauth-callback`) and blocks waiting 60s for interactive authentication or pasted code, even when `GEMINI_API_KEY` is set without `modelProvider`. |
| `agy login --no-browser` (and `agy login` without display, and `agy acp --login`) | Prints an `accounts.google.com` PKCE URL (`redirect_uri=https://antigravity.google/oauth-callback`) and prompts on stdin for the authorization code or callback URL. Closed stdin exits 1 (`login cancelled: no authorization code was entered`). Pasting a synthetic code reaches `oauth2.googleapis.com/token` and fails with `oauth2: "invalid_grant"`. |
| `agy login` with `DISPLAY=:0` and a stub `xdg-open` | Opens an `accounts.google.com` PKCE URL with a random-port loopback redirect `http://localhost:<port>/auth/callback` bound inside the CLI's network namespace. Sending a simulated `?error=access_denied&state=...` inside that namespace reached the listener and `agy login` exited 1 (`sign-in was denied in the browser (access_denied)`). |
| Synthetic OAuth cache, status check and lost authorization | Without D-Bus keyring (or with `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`), `agy` reads `$HOME/.gemini/antigravity-cli/antigravity-oauth-token` (or `antigravity-oauth-token-unified` when `antigravity-oauth-token-unified-session` is present). With a synthetic consumer token expiring in 2099, `agy login --status` posted to `https://oauth2.googleapis.com/token` and exited 1 (`not signed in (saved credentials are expired or revoked)`), or exited 1 (`could not verify saved credentials`) when an unreachable proxy blocked outbound HTTPS. Running a turn against a loopback `CLOUD_CODE_URL` returning HTTP 401 sent `POST /v1internal:loadCodeAssist` with `Authorization: Bearer <token>`, attempted refresh at `oauth2.googleapis.com/token`, received `invalid_grant`, and exited 1 with a JSON `ERROR` result. `agy logout` deleted the synthetic cache and exited 0 (`Signed out.`). |
| Direct Gemini API key settings (`{"modelProvider":"gemini"}`) | `agy --settings` is single-valued (a later `--settings` flag replaces an earlier one), whereas `$HOME/.gemini/antigravity-cli/settings.json` merges beneath the adapter's per-turn `--settings <runDir>/settings.json`. With `modelProvider: "gemini"` and `GEMINI_API_KEY`, `agy login --status` exits 0 (`Signed in via Gemini API key (GEMINI_API_KEY).`) without validating the key remotely. Without `GEMINI_API_KEY`, both `login --status` and headless turns exit 1 with an explicit missing-key error even when synthetic OAuth caches are present (no fallback). `agy logout` exits 1 in API-key mode. |
| Live Gemini Models API and live invalid-key turn | `GET https://generativelanguage.googleapis.com/v1beta/models?pageSize=1` with `x-goog-api-key` set to an invented key returned HTTP 400 (`API_KEY_INVALID`). A live headless turn with `modelProvider: "gemini"` and that invented key exited 3 with a JSON `result` of `status: "ERROR"` (`API_KEY_INVALID`) and did not fall back to OAuth. |
| Offline loopback key turn, resume, MCP and competing credentials | With `modelProvider: "gemini"` in `$HOME/.gemini/antigravity-cli/settings.json`, `GOOGLE_GEMINI_BASE_URL` pointing at a loopback fixture, competing `GOOGLE_API_KEY`, competing workspace `.env`/`.gemini/.env`/settings files, competing `$HOME/.gemini/config/` files and synthetic OAuth caches, turn 1 sent `POST /v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse` with `x-goog-api-key` set to the selected key and no `Authorization` header, authenticated scoped MCP with its turn bearer, and returned `status: "SUCCESS"`. Turn 2 with `--conversation <id>` completed with `num_turns: 2` using the same header. |
| Enterprise and GCP overrides (`AGY_ADC_AUTH`, `AGY_LLM_GATEWAY_URL`) | Non-empty `AGY_ADC_AUTH=1` or `AGY_LLM_GATEWAY_URL` + `AGY_LLM_GATEWAY_API_KEY` overrode `modelProvider: "gemini"`. Empty values (`""`) did not trigger ADC or Gateway. `credential.Runtime.Environment` strips host variables and `agy.Provider.Launch` clears these variables and proxy settings explicitly. |

## Subscription feasibility and key-mode limitations

- **Google/Gemini subscription sign-in is unavailable.** Production nginx
  routes to SinterGuild, which proxies setup requests to Forge Chat and Forge
  Agents. `agy 1.5.31` offers no OAuth device-code grant. Its browser flow
  redirects to container-local `http://localhost:<port>/auth/callback`, which
  addresses the remote subscriber's own loopback interface rather than Forge
  Agents. Its manual `--no-browser` flow uses
  `https://antigravity.google/oauth-callback` and requires pasting the returned
  authorization code into the running CLI process's interactive stdin (which
  holds the PKCE verifier). Forge Agents has neither a callback tunnel nor a
  private interactive terminal for `agy`, and SinterGuild/Forge Chat must not
  collect OAuth codes or native credential files. In addition, `agy login
  --status` outputs human text rather than JSON and validates tokens online
  against `oauth2.googleapis.com/token`, so cached subscription reuse cannot be
  verified offline. `Check`, `Launch` and `SignIn` reject `Account` explicitly
  (`ErrUnsupported` / HTTP 501).
- **Direct Gemini Developer API key mode is verified.** `agy.Provider` supports
  `Environment` and `Saved` keys via `GEMINI_API_KEY`. Because `agy login
  --status` does not validate API keys, `Check` and `Launch` verify the
  selected key directly against `GET
  https://generativelanguage.googleapis.com/v1beta/models?pageSize=1` with
  `x-goog-api-key` and redirects disabled. Before every turn, `Launch` writes
  `{"modelProvider":"gemini"}` (mode `0600`, rejecting symlinks and loose
  permissions) into `$HOME/.gemini/antigravity-cli/settings.json`, deletes any
  competing OAuth cache files in that directory while preserving conversation
  history, pins `GOOGLE_GEMINI_BASE_URL`, disables auto-updates (preventing
  in-place binary self-updates on bare-binary installations), forces file
  token storage, and clears proxy, ADC, gateway and competing Google variables.
- **Model scope in API-key mode.** Direct Gemini API key mode exposes only the
  Gemini Developer API model catalog (`agy models` in this mode lists Gemini
  models such as `gemini-3.1-pro-*`, `gemini-3.6/3.7/3.8-flash-*` and
  `gemini-4-*`, plus `customModels`). Subscription-only models routed through
  Cloud Code (such as Claude or Orchestrator models) are rejected with
  `invalid model selection`.
- **Out-of-scope modes.** GCP Application Default Credentials (`AGY_ADC_AUTH`),
  Enterprise LLM Gateway (`AGY_LLM_GATEWAY_*`) and host-level
  `/etc/antigravity/admin_settings.json` policies are outside Forge Agents key
  and subscriber setup.

## Unverified steps and repeatable checks

The worker used synthetic credentials throughout. Live Google account consent,
OAuth token exchange at `oauth2.googleapis.com/token`, reuse of a real cached
subscription login across restarts, Cloud Code turn execution, and live content
generation with a funded Gemini API key were unverified. A local OAuth cache
file alone is insufficient for authentication because `agy 1.5.31` validates
cached OAuth tokens with Google and refreshes or rejects them before use.

Repeat the isolated offline image probe (as UID/GID `65532:65532` with
`--network none`) from the repository root:

```sh
docker build -f forge-agents/service/Dockerfile -t forge-agents-probe .
docker run --rm -i --network none --entrypoint node forge-agents-probe \
  < forge-agents/service/testdata/agy-image.cjs
```

Offline Go tests (`forge-agents/library/adapter/agy/provider_test.go`,
`forge-agents/library/agent/agy_credential_test.go` and
`forge-agents/library/credential/runtime_test.go`) exercise key verification,
revoked/invalid keys, unsupported account/sign-in operations, private home
hardening, competing credentials, redaction and coexistence with existing
clients without network access.

For a live acceptance check once `agy` is registered in the service, verify and
save a Gemini Developer API key from Google AI Studio and run an `agy` turn
using a Gemini model (for example `gemini-3.1-pro-low`) to confirm saved API
billing. If `GEMINI_API_KEY` is provisioned as a deployment key, select the
deployment source separately and confirm a new turn uses deployment API
billing. Confirm that `agy` reports `canSaveKey: true`, `canSignIn: false` and
returns HTTP 501 for native sign-in operations.
