import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

const deployment = fileURLToPath(new URL("./deploy.mjs", import.meta.url))

function mockVault() {
  const prod = {
    wg_config: "[Interface]\nPrivateKey = synthetic-wg-key\n",
    hostname: "anchor",
    ssh_username: "deploy",
    ssh_private_key: "synthetic-ssh-key",
    deployment_dir: "services/forge-tools",
    sinter_hostname_primary: "sinter.example.org",
    sinter_hostname_reactor: "reactor.example.org",
  }
  globalThis.fetch = async url => url.includes("/login/")
    ? Response.json({ auth: { client_token: "synthetic-token" } })
    : Response.json({ data: { data: { prod } } })
}

function fixture(t) {
  const directory = mkdtempSync(join(tmpdir(), "forge-wireguard-test-"))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const scratch = join(directory, "scratch")
  mkdirSync(scratch)
  writeFileSync(join(directory, "sudo"), `#!/bin/bash
[[ $1 == -n && $2 == wg-quick && -f $4 ]] || exit 2
echo "$3" >> "$CALLS"
if [[ $3 == up ]]; then
  echo synthetic-stdout
  printf '%s\\n' "$WG_TRACE" >&2
  exit "$WG_STATUS"
fi
`, { mode: 0o700 })
  writeFileSync(join(directory, "ssh"), `#!/bin/bash
echo ssh >> "$CALLS"
cat >/dev/null
exit "$SSH_STATUS"
`, { mode: 0o700 })
  const calls = join(directory, "calls")
  return ({ trace = "", wgStatus = 0, sshStatus = 0 } = {}) => {
    writeFileSync(calls, "")
    const result = spawnSync(process.execPath, [
      "--import", "data:text/javascript," + encodeURIComponent(`(${mockVault.toString()})()`), deployment,
    ], {
      encoding: "utf8",
      timeout: 10_000,
      env: {
        PATH: `${directory}:${process.env.PATH}`, TMPDIR: scratch, CALLS: calls,
        VAULT_ADDR: "https://vault.example.org", VAULT_USERNAME: "test", VAULT_PASSWORD: "synthetic-password",
        WG_TRACE: trace, WG_STATUS: String(wgStatus), SSH_STATUS: String(sshStatus),
      },
    })
    assert.ifError(result.error)
    assert.deepEqual(readdirSync(scratch), [])
    return { ...result, calls: readFileSync(calls, "utf8").trim().split("\n") }
  }
}

test("reports allowlisted WireGuard stages without exposing command output", t => {
  const invoke = fixture(t)
  for (const [command, stage] of [
    ["wg setconf wgftprod /dev/fd/63", "WireGuard configuration"],
    ["wg addconf wgftprod /dev/fd/63", "WireGuard configuration"],
    ["resolvconf -a private-dns", "DNS setup"],
    ["ip -4 route add 192.0.2.0/24 dev wgftprod", "routing or firewall setup"],
    ["echo synthetic-hook-value", "an unrecognized setup command"],
  ]) {
    const trace = [
      "[#] ip link add dev wgftprod type wireguard",
      "[#] " + command,
      "Error: synthetic-wg-key",
      "[#] ip link delete dev wgftprod",
    ].join("\n")
    const result = invoke({ trace, wgStatus: 1 })
    assert.equal(result.status, 1)
    assert.equal(result.stdout, "")
    assert.equal(result.stderr, `WireGuard startup failed. Last setup stage: ${stage}.\n`)
    assert.deepEqual(result.calls, ["up"])
  }
})

test("reports known startup failures with fixed messages and stops before SSH", t => {
  const invoke = fixture(t)
  for (const [trace, detail] of [
    ["sudo: a password is required", "The runner cannot use sudo without a password."],
    ["sudo: wg-quick: command not found", "The runner could not find wg-quick through sudo."],
    ["wg-quick: `wgftprod' already exists", "The deployment interface already exists on the runner."],
    ["wg-quick: `/synthetic-path/wgftprod.conf' does not exist", "wg-quick could not find the deployment configuration file."],
    ["/usr/bin/wg-quick: line 47: /synthetic-path/wgftprod.conf: Permission denied", "wg-quick could not access a required file."],
    ["wg-quick: `synthetic-value' is neither true nor false", "Set SaveConfig in prod.wg_config to true or false if present."],
    ["Unknown error containing synthetic-wg-key", "See the production deployment runbook."],
  ]) {
    const result = invoke({ trace, wgStatus: 1 })
    assert.equal(result.status, 1)
    assert.equal(result.stdout, "")
    assert.equal(result.stderr, `WireGuard startup failed before interface setup. ${detail}\n`)
    assert.deepEqual(result.calls, ["up"])
  }
})

test("tears down the WireGuard tunnel after successful or failed SSH", t => {
  const invoke = fixture(t)
  for (const sshStatus of [0, 13]) {
    const result = invoke({ sshStatus })
    assert.deepEqual(result.calls, ["up", "ssh", "down"])
    assert.equal(result.status, sshStatus === 0 ? 0 : 1)
    assert.equal(result.stderr, sshStatus === 0 ? "" : "Docker Compose pull failed on anchor.\n")
  }
})
