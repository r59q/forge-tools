import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"

import { deploymentScript, readDeploymentConfig } from "./deploy.mjs"

const prod = {
  wg_config: "[Interface]\nPrivateKey = synthetic-key\n",
  hostname: "anchor",
  ssh_username: "deploy",
  ssh_private_key: "synthetic-key",
  deployment_dir: "services/forge tools' production",
  sinter_hostname_primary: "sinter.example.org",
  sinter_hostname_reactor: "reactor.example.org",
}

function readConfig(data) {
  const responses = [
    Response.json({ auth: { client_token: "synthetic-token" } }),
    Response.json({ data: { data } }),
  ]
  return readDeploymentConfig({
    address: "https://vault.example.org", username: "test", password: "synthetic-password",
  }, async () => responses.shift())
}

test("requires every production Vault field before deployment", async () => {
  for (const field of Object.keys(prod)) {
    for (const data of [{ prod: { ...prod, [field]: undefined } }, { prod, [`prod.${field}`]: " \n" }]) {
      await assert.rejects(readConfig(data), {
        message: `Vault field prod.${field} is missing or empty.`,
      })
    }
  }
  assert.deepEqual(await readConfig({ prod }), prod)
})

test("rejects malformed public hostnames", async () => {
  for (const field of ["sinter_hostname_primary", "sinter_hostname_reactor"]) {
    for (const value of ["https://sinter.example.org", "sinter.example.org/reactor", "sinter.example.org:7395", "sinter.example.org\n"]) {
      await assert.rejects(readConfig({ prod: { ...prod, [field]: value } }), {
        message: `Vault field prod.${field} must be a DNS hostname.`,
      })
    }
  }
})

test("rejects a deployment directory containing a null byte", async () => {
  await assert.rejects(readConfig({ prod: { ...prod, deployment_dir: "services/forge\0tools" } }), {
    message: "Vault field prod.deployment_dir must be a valid path.",
  })
})

function deploymentFixture(t) {
  const home = mkdtempSync(join(tmpdir(), "forge-prod-test-"))
  t.after(() => rmSync(home, { recursive: true, force: true }))
  const bin = join(home, "bin")
  mkdirSync(bin)
  writeFileSync(join(bin, "docker"), `#!/usr/bin/env bash
compose_config() {
  if [[ -n \${FORGE_PROD_TEST_COMPOSE:-} ]]; then
    "$FORGE_PROD_TEST_COMPOSE" "$@"
  else
    PATH=$TEST_ORIGINAL_PATH docker compose "$@"
  fi
}

shift # compose
case " $* " in
  *" pull "*)
    [[ \${FAIL_STAGE:-} != pull ]] ;;
  *" up "*)
    [[ \${FAIL_STAGE:-} != up && " $* " == *" up -d --wait "* ]] ;;
  *" -f - "*)
    case \${FAIL_STAGE:-} in
      env-compose) exit 1 ;;
      env-json) echo invalid-json; exit 0 ;;
    esac
    compose_config "$@" ;;
  *)
    set -o pipefail
    compose_config "$@" | tee "$HOME/model.json" ;;
esac
`, { mode: 0o700 })
  writeFileSync(join(bin, "curl"), `#!/usr/bin/env bash
route=\${@: -1}
timeout=5
[[ $route != */api/setup/v1/clients ]] || timeout=15
[[ " $* " == *" --noproxy * "* && " $* " == *" --max-time $timeout "* ]] || exit 1
printf '%s\n' "$route" >> "$HOME/requests"
case "$route" in
  http://127.0.0.1:7385/)
    [[ " $* " == *"Host: sinter.example.org "* ]] || exit 1
    if [[ \${FAIL_STAGE:-} == home || ! -f $HOME/home-seen ]]; then
      touch "$HOME/home-seen"
      printf 'Unexpected page\n200'
    else
      printf '<title>SinterGuild</title>\n200'
    fi ;;
  http://127.0.0.1:7385/api/auth/status)
    [[ " $* " == *"Host: sinter.example.org "* && " $* " != *" --header @- "* ]] || exit 1
    if [[ \${FAIL_STAGE:-} == auth ]]; then
      printf '{"error":"unavailable"}\n503'
    else
      printf '{"authenticated":false,"bootstrapRequired":true,"providers":[]}\n200'
    fi ;;
  http://127.0.0.1:7385/api/management/v1/connections)
    token=$(jq -r '.services.management.environment.FORGE_MANAGEMENT_TOKEN' "$HOME/model.json")
    [[ \${FAIL_STAGE:-} != management && $(cat) == "Authorization: Bearer $token" ]] && echo 200 ;;
  http://127.0.0.1:7385/api/chat/v1/chat-metadata)
    token=$(jq -r '.services.chat.environment.FORGE_CHAT_TOKEN' "$HOME/model.json")
    [[ \${FAIL_STAGE:-} != chat && $(cat) == "Authorization: Bearer $token" ]] && echo 200 ;;
  http://127.0.0.1:7385/api/setup/v1/clients)
    token=$(jq -r '.services.management.environment.FORGE_MANAGEMENT_TOKEN' "$HOME/model.json")
    [[ \${FAIL_STAGE:-} != setup && $(cat) == "Authorization: Bearer $token" ]] && echo 200 ;;
  http://127.0.0.1:7395/v1/subscriptions)
    [[ " $* " == *"Host: reactor.example.org "* && " $* " != *" --header @- "* ]] || exit 1
    [[ \${FAIL_STAGE:-} != reactor ]] && echo 401 ;;
esac
`, { mode: 0o700 })
  return {
    home,
    directory: join(home, prod.deployment_dir),
    run(failStage) {
      const failCommands = {
        "env-random": "openssl() { return 1; }\n",
        "env-save": 'mv() { [[ ${@: -1} != */.env ]] && command mv "$@"; }\n',
      }
      return spawnSync("/bin/bash", ["-s"], {
        cwd: home,
        env: {
          ...process.env, HOME: home, PATH: failStage === "env-jq" ? bin : `${bin}:${process.env.PATH}`,
          TEST_ORIGINAL_PATH: process.env.PATH, FAIL_STAGE: failStage ?? "",
        },
        input: (failCommands[failStage] ?? "") +
          "sleep() { SECONDS=$((SECONDS + 90)); }\n" + deploymentScript(prod),
        encoding: "utf8",
        timeout: 20_000,
      })
    },
  }
}

test("bootstraps production with shared proxy access and checks the loopback routes", t => {
  const fixture = deploymentFixture(t)
  assert.equal(fixture.run().status, 0)
  assert.equal(statSync(join(fixture.directory, ".env")).mode & 0o777, 0o600)

  const model = JSON.parse(readFileSync(join(fixture.home, "model.json"), "utf8"))
  assert.equal(model.networks.proxy.name, "proxy")
  assert.equal(model.networks.proxy.external, true)
  assert.deepEqual(model.services.proxy.networks.proxy.aliases, ["forge-connector-machine-proxy"])
  assert.equal(model.services.chat.environment.FORGE_CHAT_CHECKOUT_MANAGEMENT_URL, "http://management:8080")
  assert.equal(model.services.agents.environment.FORGE_AGENTS_CLIENTS, "claude,codex,gemini,agy")
  assert.equal(model.services.users.image, "ghcr.io/r59q/forge-users-service:latest")
  assert.equal(model.services.users.environment.FORGE_USERS_PUBLIC_URL, `https://${prod.sinter_hostname_primary}`)
  assert.deepEqual(model.services.users.volumes.map(({ source, target }) => ({ source, target })), [
    { source: "users-data", target: "/data" },
  ])
  assert.equal(model.volumes["users-data"].name, "forge-tools-prod_users-data")
  assert.equal(model.services.sinterguild.environment.SINTERGUILD_USERS_URL, "http://users:8080")
  assert.equal(model.services.sinterguild.volumes, undefined)
  const loopbackPorts = new Map([["sinterguild", "7385"], ["reactor", "7395"]])
  for (const [name, service] of Object.entries(model.services)) {
    const published = loopbackPorts.get(name)
    const sharedProxy = published || name === "proxy"
    assert.deepEqual(Object.keys(service.networks).sort(), sharedProxy ? ["default", "proxy"] : ["default"], name)
    const ports = (service.ports ?? []).map(({ host_ip, published, target, protocol }) => ({
      host_ip, published, target, protocol,
    }))
    assert.deepEqual(ports, published ? [{ host_ip: "127.0.0.1", published, target: 8080, protocol: "tcp" }] : [], name)
  }

  assert.deepEqual(Object.fromEntries(Object.entries(model.secrets).map(([name, secret]) => [name, secret.environment])), {
    "setup-operator": "FORGE_MANAGEMENT_TOKEN",
    "users-service": "FORGE_USERS_TOKEN",
    "management-gateway": "FORGE_MANAGEMENT_GATEWAY_TOKEN",
    "chat-gateway": "FORGE_CHAT_GATEWAY_TOKEN",
    "agents-delegation": "FORGE_AGENTS_DELEGATION_TOKEN",
    "agent-subscribers": "FORGE_CHAT_SUBSCRIBERS_JSON",
  })
  assert.deepEqual(model.services.agents.secrets.map(({ source }) => source), ["agents-delegation"])
  assert.deepEqual(model.services.management.secrets.map(({ source }) => source), ["management-gateway"])
  assert.deepEqual(model.services.chat.secrets.map(({ source }) => source).sort(),
    ["agent-subscribers", "agents-delegation", "chat-gateway", "setup-operator"])
  assert.deepEqual(model.services.sinterguild.secrets.map(({ source }) => source).sort(),
    ["chat-gateway", "management-gateway", "users-service"])
  const env = readFileSync(join(fixture.directory, ".env"), "utf8")
  assert.match(env, /^FORGE_CHAT_SUBSCRIBERS_JSON=\{\}$/m)
  const delegation = env.match(/^FORGE_AGENTS_DELEGATION_TOKEN=([0-9a-f]{64})$/m)?.[1]
  assert.ok(delegation && delegation !== model.services.agents.environment.FORGE_AGENTS_TOKEN)
  const usersToken = env.match(/^FORGE_USERS_TOKEN=([0-9a-f]{64})$/m)?.[1]
  const mgmtGateway = env.match(/^FORGE_MANAGEMENT_GATEWAY_TOKEN=([0-9a-f]{64})$/m)?.[1]
  const chatGateway = env.match(/^FORGE_CHAT_GATEWAY_TOKEN=([0-9a-f]{64})$/m)?.[1]
  assert.ok(usersToken && mgmtGateway && chatGateway)
  assert.equal(new Set([
    usersToken, mgmtGateway, chatGateway,
    model.services.management.environment.FORGE_MANAGEMENT_TOKEN,
    model.services.chat.environment.FORGE_CHAT_TOKEN,
  ]).size, 5)

  const requests = readFileSync(join(fixture.home, "requests"), "utf8").trim().split("\n")
  assert.deepEqual(requests, [
    "http://127.0.0.1:7385/", "http://127.0.0.1:7385/",
    "http://127.0.0.1:7385/api/auth/status",
    "http://127.0.0.1:7385/api/management/v1/connections",
    "http://127.0.0.1:7385/api/chat/v1/chat-metadata",
    "http://127.0.0.1:7385/api/setup/v1/clients",
    "http://127.0.0.1:7395/v1/subscriptions",
  ])
})

test("preserves existing runtime values and uses Vault hostnames on redeploy", t => {
  const fixture = deploymentFixture(t)
  mkdirSync(fixture.directory, { recursive: true })
  const envPath = join(fixture.directory, ".env")
  const seeded = [
    "COMPOSE_PROJECT_NAME=other-project",
    "FORGE_REACTOR_PUBLIC_URL=https://old.example.org/reactor",
    "SINTER_HOSTNAME_REACTOR=old.example.org",
    "OTHER='multiline\nFORGE_CHAT_TOKEN=not-an-assignment'",
    "export FORGE_BROKER_KEY = 'stored-key'",
    "FORGE_CHAT_SUBSCRIBERS_JSON='{\"subscriber\":\"synthetic-digest\"}'",
    "FORGE_AGENTS_CLIENTS=claude,codex",
    "FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL=https://checkout.example.org",
  ].join("\n")
  writeFileSync(envPath, seeded)
  assert.equal(fixture.run().status, 0)
  const initialized = readFileSync(envPath, "utf8")
  assert.ok(initialized.startsWith(seeded + "\n"))
  assert.equal(fixture.run().status, 0)
  assert.equal(readFileSync(envPath, "utf8"), initialized)

  const model = JSON.parse(readFileSync(join(fixture.home, "model.json"), "utf8"))
  assert.equal(model.name, "forge-tools-prod")
  assert.equal(model.volumes["broker-data"].name, "forge-tools-prod_broker-data")
  assert.equal(model.services.broker.environment.FORGE_BROKER_KEY, "stored-key")
  assert.match(model.services.chat.environment.FORGE_CHAT_TOKEN, /^[0-9a-f]{64}$/)
  assert.equal(model.services.sinterguild.hostname, prod.sinter_hostname_primary)
  assert.equal(model.services.sinterguild.environment.SINTERGUILD_PUBLIC_URL, `https://${prod.sinter_hostname_primary}`)
  assert.equal(model.services.agents.environment.FORGE_AGENTS_CLIENTS, "claude,codex")
  assert.equal(model.services.management.environment.FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL, "https://checkout.example.org")
  assert.equal(model.services.reactor.environment.FORGE_REACTOR_PUBLIC_URL, "https://reactor.example.org")
})

test("fails on an unusable directory, Compose errors and missing probe results", t => {
  const fixture = deploymentFixture(t)
  writeFileSync(join(fixture.home, "services"), "")
  assert.equal(fixture.run().status, 11)
  rmSync(join(fixture.home, "services"))
  for (const [stage, status] of [
    ["pull", 13], ["up", 14], ["home", 16], ["auth", 27], ["management", 17], ["chat", 18], ["reactor", 19], ["setup", 26],
  ]) {
    assert.equal(fixture.run(stage).status, status, stage)
  }
})

test("identifies runtime secret setup failures and preserves the existing .env", t => {
  const fixture = deploymentFixture(t)
  assert.equal(fixture.run("env-jq").status, 20)

  const envPath = join(fixture.directory, ".env")
  mkdirSync(envPath, { recursive: true })
  assert.equal(fixture.run().status, 21)
  rmSync(envPath, { recursive: true })

  const seeded = "FORGE_BROKER_KEY='stored-key'\n"
  writeFileSync(envPath, seeded)
  for (const [stage, status] of [
    ["env-compose", 22], ["env-json", 23], ["env-random", 24], ["env-save", 25],
  ]) {
    assert.equal(fixture.run(stage).status, status, stage)
    assert.equal(readFileSync(envPath, "utf8"), seeded)
    assert.deepEqual(readdirSync(fixture.directory).sort(), [".env", "compose.yaml", "explorer-content"])
  }
  assert.throws(() => readFileSync(join(fixture.home, "requests")), { code: "ENOENT" })
})
