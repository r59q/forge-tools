import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { machineSetup, publicOrigin } from "../machine-setup.mjs";

const origin = "https://sinterguild.example.test:8443";
const enrollment = {
  machineId: "a".repeat(32),
  enrollmentCode: "synthetic-pairing-credential",
  expiresAt: "2026-12-04T20:00:00Z",
};

test("the public origin and expiry come from the deployment and enrollment", () => {
  const extra = {
    machineToken: "synthetic-reconnect-secret",
    checkoutToken: "synthetic-connector-secret",
    operatorToken: "synthetic-operator-secret",
    brokerAdminToken: "synthetic-admin-secret",
    forgeToken: "synthetic-forge-secret",
  };
  const result = machineSetup({ ...enrollment, ...extra, instructions: "untrusted upstream text" }, origin);
  const { instructions, ...proof } = result;
  assert.deepEqual(proof, enrollment);
  assert.equal(instructions.sinterGuildUrl, origin);
  assert.match(instructions.compose, new RegExp(origin, "u"));
  assert.match(instructions.compose, /FORGE_AGENTS_CLIENTS:\s*claude,codex,gemini,agy/);
  for (const secret of [enrollment.enrollmentCode, ...Object.values(extra), "untrusted upstream text"]) {
    assert.ok(!JSON.stringify(instructions).includes(secret));
  }
  for (const input of ["https://secret@host", "https://host/?secret", "https://host/#secret", "http://host", "https://host/path"]) {
    assert.throws(() => publicOrigin(input), /^Error: Invalid SinterGuild origin$/);
  }
  assert.throws(() => machineSetup(enrollment, origin, "b".repeat(32)), /Invalid machine enrollment/);
});

test("pairing commands bootstrap from private terminal input and preserve volumes", () => {
  const { commands } = machineSetup(enrollment, origin).instructions;
  const script = /^bash <<'SINTERGUILD_ENROLL'\n([\s\S]+)\nSINTERGUILD_ENROLL$/.exec(commands);
  assert.ok(script, "Run the enrollment script in Bash regardless of the current shell");
  const syntax = spawnSync("bash", ["-n", "-c", script[1]], { encoding: "utf8" });
  assert.equal(syntax.status, 0, syntax.stderr);
  assert.match(commands, new RegExp(`docker compose -p sinterguild-${enrollment.machineId} -f compose.yaml`));
  assert.match(commands, /set \+a \+x\n *set -e\n *set -o pipefail/);
  assert.match(commands, /compose pull worker\n *unset code\n *read/);
  assert.match(commands, /read -rsp '[^']+' code <\/dev\/tty/);
  const bootstrap = `compose run --rm --no-deps -T --name sinterguild-${enrollment.machineId}-enroll worker -enroll -replace`;
  assert.ok(commands.includes(`printf '%s\\n' "$code" | ${bootstrap}`));
  assert.match(commands, /unset code\n *compose pull agents checkouts\n *compose up -d --force-recreate/);
  assert.doesNotMatch(commands, /--volumes|down|synthetic-pairing-credential/);
});

const compose = process.env.COMPOSE_EXECUTABLE ? [process.env.COMPOSE_EXECUTABLE] : ["docker", "compose"];
const version = spawnSync(compose[0], [...compose.slice(1), "version", "--short"], { timeout: 10_000 });
test("Docker Compose resolves two isolated machine projects", { skip: version.error?.code === "ENOENT" }, t => {
  assert.equal(version.status, 0, version.stderr?.toString());
  const dir = mkdtempSync(join(tmpdir(), "sinterguild-compose-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const one = composeModel(dir, enrollment.machineId);
  const two = composeModel(dir, "b".repeat(32));
  for (const project of [one, two]) assertServiceWiring(project);
  assert.notEqual(one.name, two.name);
  assert.notEqual(one.networks.default.name, two.networks.default.name);
  assert.deepEqual(Object.keys(one.volumes).sort(), ["agents-data", "checkouts-data", "connector-auth", "machine-auth", "worker-data"]);
  for (const key of Object.keys(one.volumes)) {
    assert.equal(one.volumes[key].name, `${one.name}_${key}`);
    assert.equal(two.volumes[key].name, `${two.name}_${key}`);
  }
});

function composeModel(dir, id) {
  const { compose: input } = machineSetup({ ...enrollment, machineId: id }, origin).instructions;
  writeFileSync(join(dir, "compose.yaml"), input);
  const args = [...compose.slice(1), "-f", "compose.yaml", "config", "--format", "json"];
  const result = spawnSync(compose[0], args, { cwd: dir, encoding: "utf8", timeout: 10_000 });
  assert.equal(result.status, 0, result.stderr || result.error?.message);
  return JSON.parse(result.stdout);
}

function assertServiceWiring({ services, name }) {
  const { agents, checkouts, worker } = services;
  assert.deepEqual(Object.keys(services).sort(), ["agents", "checkouts", "worker"]);
  for (const service of Object.values(services)) {
    assert.equal(service.ports, undefined);
    assert.equal(service.network_mode, undefined);
  }
  const mount = (service, target) => service.volumes.find(volume => volume.target === target);
  assert.equal(agents.environment.FORGE_AGENTS_CHECKOUTS_DATA_DIR, "/data");
  assert.equal(checkouts.environment.FORGE_CHECKOUTS_DATA_DIR, "/data");
  assert.equal(agents.environment.FORGE_AGENTS_CHECKOUTS_ADDR, "checkouts:9090");
  assert.equal(agents.environment.FORGE_AGENTS_CHECKOUTS_TOKEN_FILE, checkouts.environment.FORGE_CHECKOUTS_TOKEN_FILE);
  assert.equal(agents.environment.FORGE_AGENTS_CLIENTS, "claude,codex,gemini,agy");
  assert.equal(agents.environment.FORGE_AGENTS_CODEX_DEVICE_AUTH, "true");
  assert.deepEqual(mount(agents, "/data"), mount(checkouts, "/data"));
  assert.equal(mount(agents, "/agents-data").source, "agents-data");
  assert.equal(mount(worker, "/worker-data").source, "worker-data");
  assert.equal(mount(agents, "/machine-auth").read_only, true);
  assert.equal(mount(checkouts, "/machine-auth").read_only, true);
  assert.equal(mount(checkouts, "/connector-auth").read_only, true);
  assert.equal(mount(worker, "/connector-auth").source, "connector-auth");
  assert.equal(mount(agents, "/connector-auth"), undefined);
  assert.equal(checkouts.environment.FORGE_CHECKOUTS_CONNECTOR_TOKEN_FILE, "/connector-auth/connector-token");
  assert.match(checkouts.command[0], /cat \/connector-auth\/connector-url/);
  assert.deepEqual(worker.entrypoint, ["/usr/local/bin/forge-chat-worker"]);
  assert.equal(worker.environment.FORGE_WORKER_GATEWAY_URL, origin);
  assert.equal(worker.environment.FORGE_WORKER_MACHINE_ID, name.slice("sinterguild-".length));
}
