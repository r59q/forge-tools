import { spawnSync } from "node:child_process"
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { pathToFileURL } from "node:url"

import { readProductionFields, VerificationError } from "../vault/verify.mjs"

const connectionFields = [
  "wg_config", "hostname", "ssh_username", "ssh_private_key", "deployment_dir",
]
const hostnameFields = ["sinter_hostname_primary", "sinter_hostname_reactor"]
const fields = [...connectionFields, ...hostnameFields]
const hostnameLabel = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i

function validateDeploymentDir(config) {
  if (config.deployment_dir.includes("\0")) {
    throw new VerificationError("Vault field prod.deployment_dir must be a valid path.")
  }
}

/** Read and validate the Vault connection fields before wiping anchor. */
export async function readWipeConfig(vault, request = fetch) {
  const config = await readProductionFields(vault, connectionFields, request)
  validateDeploymentDir(config)
  return config
}

/** Read and validate the Vault configuration before connecting to anchor. */
export async function readDeploymentConfig(vault, request = fetch) {
  const config = await readProductionFields(vault, fields, request)
  validateDeploymentDir(config)
  for (const field of hostnameFields) {
    const name = config[field]
    if (name !== name.trim() || name.length > 253 || !name.split(".").every(label => hostnameLabel.test(label))) {
      throw new VerificationError(`Vault field prod.${field} must be a DNS hostname.`)
    }
  }
  return config
}

function shellAssignment(name, value) {
  return `${name}='${value.replaceAll("'", "'\\''")}'\n`
}

/** Prepare the script and configuration sent to the deployment host over SSH stdin. */
export function deploymentScript(config) {
  const compose = readFileSync(new URL("./compose.yaml", import.meta.url), "utf8")
  const script = readFileSync(new URL("./remote.sh", import.meta.url), "utf8")
  return shellAssignment("deployment_dir", config.deployment_dir) +
    shellAssignment("sinter_hostname_primary", config.sinter_hostname_primary) +
    shellAssignment("sinter_hostname_reactor", config.sinter_hostname_reactor) +
    shellAssignment("compose_yaml", compose) + script
}

/** Prepare the wipe script sent to the deployment host over SSH stdin. */
export function wipeScript(config, { wipeEnv = false } = {}) {
  const script = readFileSync(new URL("./wipe.sh", import.meta.url), "utf8")
  return shellAssignment("deployment_dir", config.deployment_dir) +
    shellAssignment("wipe_env", wipeEnv ? "true" : "false") + script
}

const wipeFailures = {
  10: "Could not acquire the production deployment lock.",
  31: "Could not stop or remove production containers on anchor.",
  32: "Could not remove production volumes on anchor.",
  33: "Could not remove production networks on anchor.",
  34: "Could not remove the runtime .env file on anchor.",
  35: "Invalid wipe configuration sent to anchor.",
}

const remoteFailures = {
  10: "Could not acquire the production deployment lock.",
  11: "Could not prepare the Compose directory on anchor.",
  13: "Docker Compose pull failed on anchor.",
  14: "Docker Compose startup failed on anchor.",
  15: "Could not load smoke-check tokens on anchor.",
  16: "SinterGuild home page check failed.",
  17: "SinterGuild management gateway check failed.",
  18: "SinterGuild chat gateway check failed.",
  19: "Reactor subscriptions check failed.",
  20: "jq is missing from the deployment account's PATH on anchor.",
  21: "Could not create or secure the runtime .env file on anchor.",
  22: "Docker Compose could not load the runtime .env file on anchor.",
  23: "Could not parse the Docker Compose runtime secret check on anchor.",
  24: "OpenSSL could not generate runtime secrets on anchor.",
  25: "Could not save new runtime secrets to .env on anchor.",
  26: "SinterGuild agent setup gateway check failed.",
  27: "SinterGuild auth status check failed.",
}

function run(command, args, input) {
  // Command output can contain values read from Vault.
  return spawnSync(command, args, {
    input,
    stdio: [input === undefined ? "ignore" : "pipe", "ignore", "ignore"],
  }).status
}

const wireGuardStages = [
  [/^ip link add /, "interface creation"],
  [/^wg (?:addconf|setconf) /, "WireGuard configuration"],
  [/^ip -[46] address add /, "interface address setup"],
  [/^ip link set /, "interface activation"],
  [/^resolvconf -a /, "DNS setup"],
  [/^(?:ip -[46] (?:route|rule) add |wg set |sysctl |nft |ip6?tables-restore)/, "routing or firewall setup"],
]

const wireGuardStartupFailures = [
  [/^sudo: a password is required$/, "The runner cannot use sudo without a password."],
  [/^sudo: wg-quick: command not found$/, "The runner could not find wg-quick through sudo."],
  [/^wg-quick: `wgftprod' already exists$/, "The deployment interface already exists on the runner."],
  [/^wg-quick: `.*' does not exist$/, "wg-quick could not find the deployment configuration file."],
  [/^(?:\/usr\/bin\/)?wg-quick: .*: Permission denied$/, "wg-quick could not access a required file."],
  [/^wg-quick: `.*' is neither true nor false$/, "Set SaveConfig in prod.wg_config to true or false if present."],
]

function wireGuardFailure(stderr) {
  // wg-quick traces each command, including automatic rollback after a failure.
  // Report only fixed messages because traces and errors can contain secrets.
  const lines = stderr.split("\n")
  let stage
  for (const line of lines) {
    if (!line.startsWith("[#] ")) continue
    const command = line.slice(4)
    if (/^(?:resolvconf -d |ip (?:-[46] rule|link) delete )/.test(command)) break
    stage = wireGuardStages.find(([pattern]) => pattern.test(command))?.[1] ?? "an unrecognized setup command"
  }
  if (stage) return new VerificationError(`WireGuard startup failed. Last setup stage: ${stage}.`)

  const failure = wireGuardStartupFailures.find(([pattern]) => lines.some(line => pattern.test(line)))
  const detail = failure?.[1] ?? "See the production deployment runbook."
  return new VerificationError(`WireGuard startup failed before interface setup. ${detail}`)
}

function startWireGuard(tunnel) {
  const result = spawnSync("sudo", ["-n", "wg-quick", "up", tunnel], {
    encoding: "utf8",
    stdio: ["ignore", "ignore", "pipe"],
  })
  if (result.error || result.signal) {
    throw new VerificationError("Could not run WireGuard setup to completion.")
  }
  if (result.status !== 0) throw wireGuardFailure(result.stderr)
}

function createWireGuardDirectory() {
  // Ubuntu's wg-quick AppArmor profile allows configuration under /etc/wireguard.
  const result = spawnSync("sudo", ["-n", "mktemp", "-d", "/etc/wireguard/forge-tools-prod-XXXXXXXX"], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "ignore"],
  })
  const directory = result.stdout?.trim()
  if (result.status !== 0 || !/^\/etc\/wireguard\/forge-tools-prod-[a-zA-Z0-9]{8}$/.test(directory)) {
    throw new VerificationError("Could not create the runner's WireGuard configuration directory.")
  }
  return directory
}

function withWireGuard(config, action) {
  const directory = createWireGuardDirectory()
  const tunnel = join(directory, "wgftprod.conf")
  try {
    const status = run("sudo", ["-n", "sh", "-c", 'umask 077 && cat > "$1"', "sh", tunnel], config + "\n")
    if (status !== 0) throw new VerificationError("Could not write the runner's WireGuard configuration.")

    startWireGuard(tunnel)
    try {
      action()
    } finally {
      run("sudo", ["-n", "wg-quick", "down", tunnel])
    }
  } finally {
    if (run("sudo", ["-n", "rm", "-rf", "--", directory]) !== 0) {
      throw new VerificationError("Could not remove the runner's WireGuard configuration directory.")
    }
  }
}

function runOverSSH(config, key, knownHosts, script, failures, fallbackMessage) {
  const status = run("ssh", [
    "-F", "/dev/null", "-i", key,
    "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey",
    "-o", "StrictHostKeyChecking=accept-new", "-o", `UserKnownHostsFile=${knownHosts}`,
    "-o", "ConnectTimeout=30", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
    "-l", config.ssh_username, "--", config.hostname, "bash -s",
  ], script)
  if (status !== 0) {
    throw new VerificationError(failures[status] ?? fallbackMessage)
  }
}

function executeRemote(config, directory, script, failures, fallbackMessage) {
  const key = join(directory, "ssh_key")
  writeFileSync(key, config.ssh_private_key + "\n", { mode: 0o600 })
  withWireGuard(config.wg_config, () =>
    runOverSSH(config, key, join(directory, "known_hosts"), script, failures, fallbackMessage))
}

function parseMode(argv) {
  if (argv.length === 0) return { wipe: false }
  if (argv.length === 1 && argv[0] === "--wipe") {
    const raw = process.env.WIPE_ENV ?? ""
    delete process.env.WIPE_ENV
    if (raw === "" || raw === "false") return { wipe: true, wipeEnv: false }
    if (raw === "true") return { wipe: true, wipeEnv: true }
    throw new VerificationError("WIPE_ENV must be true or false.")
  }
  throw new VerificationError("Unsupported deployment arguments.")
}

async function main() {
  const vault = {
    address: process.env.VAULT_ADDR,
    username: process.env.VAULT_USERNAME,
    password: process.env.VAULT_PASSWORD,
  }
  delete process.env.VAULT_ADDR
  delete process.env.VAULT_USERNAME
  delete process.env.VAULT_PASSWORD

  const mode = parseMode(process.argv.slice(2))
  const config = mode.wipe ? await readWipeConfig(vault) : await readDeploymentConfig(vault)
  const directory = mkdtempSync(join(tmpdir(), "forge-tools-prod-"))
  try {
    if (mode.wipe) {
      executeRemote(config, directory, wipeScript(config, { wipeEnv: mode.wipeEnv }),
        wipeFailures, "SSH wipe on anchor failed.")
      console.log(mode.wipeEnv
        ? "Production containers, networks, volumes, and .env wiped on anchor."
        : "Production containers, networks, and volumes wiped on anchor (.env preserved).")
    } else {
      executeRemote(config, directory, deploymentScript(config),
        remoteFailures, "SSH deployment to anchor failed.")
      console.log("Production stack deployed and smoke checks passed.")
    }
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    await main()
  } catch (error) {
    console.error(error instanceof VerificationError ? error.message : "Production deployment failed unexpectedly.")
    process.exitCode = 1
  }
}
