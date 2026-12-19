import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"
import { Script } from "node:vm"

import { readWipeConfig, wipeScript } from "./deploy.mjs"

const deployment = fileURLToPath(new URL("./deploy.mjs", import.meta.url))
const workflow = readFileSync(new URL("../../.github/workflows/wipe-prod.yml", import.meta.url), "utf8")

const prodConnection = {
  wg_config: "[Interface]\nPrivateKey = synthetic-key\n",
  hostname: "anchor",
  ssh_username: "deploy",
  ssh_private_key: "synthetic-key",
  deployment_dir: "services/forge tools' production",
}

function readConfig(data) {
  const responses = [
    Response.json({ auth: { client_token: "synthetic-token" } }),
    Response.json({ data: { data } }),
  ]
  return readWipeConfig({
    address: "https://vault.example.org", username: "test", password: "synthetic-password",
  }, async () => responses.shift())
}

test("readWipeConfig validates connection fields without requiring public hostnames", async () => {
  for (const field of Object.keys(prodConnection)) {
    await assert.rejects(readConfig({ prod: { ...prodConnection, [field]: undefined } }), {
      message: `Vault field prod.${field} is missing or empty.`,
    })
  }
  await assert.rejects(readConfig({ prod: { ...prodConnection, deployment_dir: "services/bad\0dir" } }), {
    message: "Vault field prod.deployment_dir must be a valid path.",
  })
  assert.deepEqual(await readConfig({ prod: prodConnection }), prodConnection)
})

function wipeFixture(t) {
  const home = mkdtempSync(join(tmpdir(), "forge-prod-wipe-test-"))
  t.after(() => rmSync(home, { recursive: true, force: true }))
  const bin = join(home, "bin")
  mkdirSync(bin)
  writeFileSync(join(bin, "docker"), `#!/usr/bin/env bash
set -eu
printf '%s\n' "$*" >> "$HOME/docker.log"
filter='label=com.docker.compose.project=forge-tools-prod'
case "$1" in
  ps)
    [[ "$*" == "ps -aq --filter $filter" ]] || exit 2
    [[ \${FAIL_STAGE:-} != containers-ls ]] || exit 1
    if [[ \${EMPTY:-} != true ]]; then
      printf 'c-users\nc-broker\n'
    fi
    ;;
  stop)
    [[ \${FAIL_STAGE:-} != containers-stop ]] || exit 1
    ;;
  rm)
    [[ \${FAIL_STAGE:-} != containers-rm ]] || exit 1
    ;;
  volume)
    case "$2" in
      ls)
        [[ "$*" == "volume ls -q --filter $filter" ]] || exit 2
        [[ \${FAIL_STAGE:-} != volumes-ls ]] || exit 1
        if [[ \${EMPTY:-} != true ]]; then
          printf 'forge-tools-prod_broker-data\nforge-tools-prod_users-data\n'
        fi
        ;;
      rm)
        [[ \${FAIL_STAGE:-} != volumes-rm ]] || exit 1
        ;;
      *) exit 2 ;;
    esac
    ;;
  network)
    case "$2" in
      ls)
        [[ "$*" == "network ls -q --filter $filter" ]] || exit 2
        [[ \${FAIL_STAGE:-} != networks-ls ]] || exit 1
        if [[ \${EMPTY:-} != true ]]; then
          printf 'net-default\n'
        fi
        ;;
      rm)
        [[ \${FAIL_STAGE:-} != networks-rm ]] || exit 1
        ;;
      *) exit 2 ;;
    esac
    ;;
  *) exit 2 ;;
esac
`, { mode: 0o700 })

  const directory = join(home, prodConnection.deployment_dir)
  return {
    home,
    directory,
    run({ wipeEnv = false, failStage = "", empty = false, rawScript } = {}) {
      const logPath = join(home, "docker.log")
      writeFileSync(logPath, "")
      const result = spawnSync("/bin/bash", ["-s"], {
        cwd: home,
        env: {
          ...process.env,
          HOME: home,
          PATH: `${bin}:${process.env.PATH}`,
          FAIL_STAGE: failStage,
          EMPTY: empty ? "true" : "",
        },
        input: rawScript ?? wipeScript(prodConnection, { wipeEnv }),
        encoding: "utf8",
        timeout: 10_000,
      })
      const log = readFileSync(logPath, "utf8").trim()
      return { ...result, dockerCalls: log ? log.split("\n") : [] }
    },
  }
}

test("wipes forge-tools-prod containers, volumes, and project networks while preserving .env by default", t => {
  const fixture = wipeFixture(t)
  mkdirSync(join(fixture.directory, "explorer-content"), { recursive: true })
  const envPath = join(fixture.directory, ".env")
  writeFileSync(envPath, "FORGE_USERS_OIDC_CLIENT_ID=keep-me\n")

  const result = fixture.run({ wipeEnv: false })
  assert.equal(result.status, 0)
  assert.deepEqual(result.dockerCalls, [
    "ps -aq --filter label=com.docker.compose.project=forge-tools-prod",
    "stop -- c-users c-broker",
    "rm -v -f -- c-users c-broker",
    "volume ls -q --filter label=com.docker.compose.project=forge-tools-prod",
    "volume rm -- forge-tools-prod_broker-data forge-tools-prod_users-data",
    "network ls -q --filter label=com.docker.compose.project=forge-tools-prod",
    "network rm -- net-default",
  ])
  assert.equal(readFileSync(envPath, "utf8"), "FORGE_USERS_OIDC_CLIENT_ID=keep-me\n")
  assert.equal(existsSync(join(fixture.directory, "explorer-content")), true)
})

test("deletes .env when wipeEnv is true and stays idempotent when already empty", t => {
  const fixture = wipeFixture(t)
  mkdirSync(join(fixture.directory, "explorer-content"), { recursive: true })
  const envPath = join(fixture.directory, ".env")
  writeFileSync(envPath, "FORGE_BROKER_KEY=secret\n")

  const first = fixture.run({ wipeEnv: true })
  assert.equal(first.status, 0)
  assert.equal(existsSync(envPath), false)
  assert.equal(existsSync(join(fixture.directory, "explorer-content")), true)

  rmSync(fixture.directory, { recursive: true, force: true })
  const second = fixture.run({ wipeEnv: true, empty: true })
  assert.equal(second.status, 0)
  assert.deepEqual(second.dockerCalls, [
    "ps -aq --filter label=com.docker.compose.project=forge-tools-prod",
    "volume ls -q --filter label=com.docker.compose.project=forge-tools-prod",
    "network ls -q --filter label=com.docker.compose.project=forge-tools-prod",
  ])
})

test("reports distinct remote exit codes for wipe failures", t => {
  const fixture = wipeFixture(t)
  for (const [failStage, status] of [
    ["containers-ls", 31],
    ["containers-stop", 31],
    ["containers-rm", 31],
    ["volumes-ls", 32],
    ["volumes-rm", 32],
    ["networks-ls", 33],
    ["networks-rm", 33],
  ]) {
    assert.equal(fixture.run({ failStage }).status, status, failStage)
  }

  mkdirSync(join(fixture.directory, ".env"), { recursive: true })
  assert.equal(fixture.run({ wipeEnv: true, empty: true }).status, 34)

  const badScript = "deployment_dir='services/test'\nwipe_env='maybe'\n" +
    readFileSync(new URL("./wipe.sh", import.meta.url), "utf8")
  assert.equal(fixture.run({ rawScript: badScript }).status, 35)
})

function mockVault() {
  const prod = {
    wg_config: "[Interface]\nPrivateKey = synthetic-wg-key\n",
    hostname: "anchor",
    ssh_username: "deploy",
    ssh_private_key: "synthetic-ssh-key",
    deployment_dir: "services/forge-tools",
  }
  globalThis.fetch = async url => url.includes("/login/")
    ? Response.json({ auth: { client_token: "synthetic-token" } })
    : Response.json({ data: { data: { prod } } })
}

function cliFixture(t) {
  const directory = mkdtempSync(join(tmpdir(), "forge-wipe-cli-test-"))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const scratch = join(directory, "scratch")
  const runtime = join(directory, "run")
  const stdinCopy = join(directory, "ssh-stdin")
  const calls = join(directory, "calls")
  mkdirSync(scratch)

  writeFileSync(join(directory, "sudo"), `#!/bin/bash
set -eu
[[ $1 == -n && ! -v VAULT_PASSWORD && ! -v WIPE_ENV ]]
dir=/etc/wireguard/forge-tools-prod-wipe1234
case $2 in
  mktemp)
    echo create >> "$CALLS"
    mkdir -m 700 "$RUNTIME"
    echo "$dir"
    ;;
  sh)
    echo write >> "$CALLS"
    sh "$3" "$4" "$5" "$RUNTIME/wgftprod.conf"
    ;;
  wg-quick)
    echo "$3" >> "$CALLS"
    ;;
  rm)
    echo remove >> "$CALLS"
    rm -rf -- "$RUNTIME"
    ;;
  *) exit 2 ;;
esac
`, { mode: 0o700 })

  writeFileSync(join(directory, "ssh"), `#!/bin/bash
echo ssh >> "$CALLS"
cat > "$STDIN_COPY"
echo secret-stdout
echo secret-stderr >&2
exit "$SSH_STATUS"
`, { mode: 0o700 })

  return ({ args = ["--wipe"], wipeEnv, sshStatus = 0 } = {}) => {
    writeFileSync(calls, "")
    writeFileSync(stdinCopy, "")
    const env = {
      PATH: `${directory}:${process.env.PATH}`,
      TMPDIR: scratch,
      CALLS: calls,
      RUNTIME: runtime,
      STDIN_COPY: stdinCopy,
      VAULT_ADDR: "https://vault.example.org",
      VAULT_USERNAME: "test",
      VAULT_PASSWORD: "synthetic-password",
      SSH_STATUS: String(sshStatus),
    }
    if (wipeEnv !== undefined) env.WIPE_ENV = wipeEnv
    const result = spawnSync(process.execPath, [
      "--import", "data:text/javascript," + encodeURIComponent(`(${mockVault.toString()})()`),
      deployment, ...args,
    ], { encoding: "utf8", timeout: 10_000, env })
    assert.ifError(result.error)
    assert.deepEqual(readdirSync(scratch), [])
    assert.throws(() => readdirSync(runtime), { code: "ENOENT" })
    const callLog = readFileSync(calls, "utf8").trim()
    return {
      ...result,
      calls: callLog ? callLog.split("\n") : [],
      sshStdin: readFileSync(stdinCopy, "utf8"),
    }
  }
}

test("CLI --wipe runs wipe.sh over WireGuard and SSH with sanitized reporting", t => {
  const invoke = cliFixture(t)

  const preserved = invoke({ wipeEnv: "false" })
  assert.equal(preserved.status, 0)
  assert.equal(preserved.stdout, "Production containers, networks, and volumes wiped on anchor (.env preserved).\n")
  assert.equal(preserved.stderr, "")
  assert.deepEqual(preserved.calls, ["create", "write", "up", "ssh", "down", "remove"])
  assert.match(preserved.sshStdin, /^wipe_env='false'$/m)

  const full = invoke({ wipeEnv: "true" })
  assert.equal(full.status, 0)
  assert.equal(full.stdout, "Production containers, networks, volumes, and .env wiped on anchor.\n")
  assert.match(full.sshStdin, /^wipe_env='true'$/m)

  const badEnv = invoke({ wipeEnv: "yes" })
  assert.equal(badEnv.status, 1)
  assert.equal(badEnv.stderr, "WIPE_ENV must be true or false.\n")
  assert.deepEqual(badEnv.calls, [])

  const badArg = invoke({ args: ["--unknown"] })
  assert.equal(badArg.status, 1)
  assert.equal(badArg.stderr, "Unsupported deployment arguments.\n")
  assert.deepEqual(badArg.calls, [])

  for (const [sshStatus, message] of [
    [10, "Could not acquire the production deployment lock."],
    [31, "Could not stop or remove production containers on anchor."],
    [32, "Could not remove production volumes on anchor."],
    [33, "Could not remove production networks on anchor."],
    [34, "Could not remove the runtime .env file on anchor."],
    [35, "Invalid wipe configuration sent to anchor."],
    [99, "SSH wipe on anchor failed."],
  ]) {
    const failed = invoke({ sshStatus })
    assert.equal(failed.status, 1)
    assert.equal(failed.stdout, "")
    assert.equal(failed.stderr, message + "\n")
    assert.deepEqual(failed.calls, ["create", "write", "up", "ssh", "down", "remove"])
  }
})

test("wipe-prod workflow is manual-only, shares deploy-prod concurrency, and checks ref and confirmation", () => {
  assert.match(workflow, /^on:\n  workflow_dispatch:\n/m)
  assert.doesNotMatch(workflow, /^  (?:push|pull_request|workflow_run):/m)
  assert.match(workflow, /^    concurrency:\n      group: deploy-prod\n      cancel-in-progress: false$/m)
  assert.match(workflow, /^      - name: Wipe production installation on anchor\n[\s\S]*run: node deploy\/prod\/deploy\.mjs --wipe$/m)

  const [, condition] = workflow.match(/^    if: (.+)$/m)
  const expr = new Script(condition)
  assert.equal(expr.runInNewContext({ github: { repository: "r59q/forge-tools", ref: "refs/heads/master" } }), true)
  assert.equal(expr.runInNewContext({ github: { repository: "r59q/forge-tools", ref: "refs/heads/feature" } }), false)
  assert.equal(expr.runInNewContext({ github: { repository: "fork/forge-tools", ref: "refs/heads/master" } }), false)

  const [, refCommand] = workflow.match(/^      - name: Require exact production ref\n        run: (.+)$/m)
  assert.equal(spawnSync("bash", ["-c", refCommand], { env: { GITHUB_REF: "refs/heads/master" } }).status, 0)
  assert.equal(spawnSync("bash", ["-c", refCommand], { env: { GITHUB_REF: "refs/heads/Master" } }).status, 1)

  const [, confirmScript] = workflow.match(/^      - name: Require wipe confirmation\n        env:\n          CONFIRM: \$\{\{ inputs\.confirm \}\}\n        run: \|\n((?: {10}.*\n)+)/m)
  const confirmCommand = confirmScript.replace(/^ {10}/gm, "")
  assert.equal(spawnSync("bash", ["-c", confirmCommand], { env: { CONFIRM: "wipe-prod" } }).status, 0)
  for (const value of ["", "WIPE-PROD", "wipe", "wipe-prod "]) {
    assert.equal(spawnSync("bash", ["-c", confirmCommand], { env: { CONFIRM: value } }).status, 1, JSON.stringify(value))
  }
})
