import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { central, expireEnrollment, WorkerProject } from "./paired-compose.mjs";
import { assertRedacted, deviceCode, exchange, origin, rememberSecret, waitFor, withTranscript } from "./paired-http.mjs";

const [configuredChat] = process.argv.slice(2);
const {
  FORGE_CHAT_TOKEN: chat,
  FORGE_MANAGEMENT_TOKEN: operator,
  FORGE_PROXY_TOKEN: proxy,
  AGENTS_VOLUME_TEST_SUBSCRIBER: proof,
} = process.env;
const machines = "/api/setup/v1/machines";
const directory = "/api/chat/v1/chat-machines";
const projects = [];
const archivedLogs = [];

function enroll(name, connection) {
  return exchange("POST", machines, {
    token: operator, enrollment: true, body: { name, connectionIds: [connection] },
  });
}

function rejectCode(enrollment) {
  return exchange("POST", "/api/worker/v1/machine-enrollments/exchange", {
    token: "", status: 401,
    body: { machineId: enrollment.machineId, enrollmentCode: enrollment.enrollmentCode },
  });
}

async function state(machine, path = directory, token = chat) {
  const result = await exchange("GET", path, { token });
  return result.machines.find(entry => entry.machineId === machine)?.state;
}

function waitForMachine(machine, want) {
  return waitFor("worker to become " + want, async () => await state(machine) === want);
}

function credentials(project) {
  return JSON.parse(project.inspectWorkerData(`
    const { readFileSync } = require("node:fs");
    const read = path => readFileSync(path, "utf8").trim();
    console.log(JSON.stringify({
      identity: JSON.parse(read("/worker-data/identity.json")),
      grant: read("/connector-auth/connector-token"),
      local: ["agents-token", "agents-delegation", "checkouts-token"].map(name => read("/machine-auth/" + name)),
    }));
  `));
}

async function pair(enrollment, connection, slot) {
  assert.equal(enrollment.instructions.sinterGuildUrl, origin);
  assertRedacted(JSON.stringify(enrollment.instructions), "copied setup");
  const project = new WorkerProject(enrollment, slot);
  projects.push(project);
  await project.pair(enrollment.enrollmentCode, assertRedacted);
  await waitForMachine(project.id, "connected");
  await waitFor("worker Agents to serve requests", () => accountState({ project }, "needs_setup"));
  const { identity, grant, local } = credentials(project);
  assert(identity.machineId === project.id && identity.origin === origin, "Persisted machine identity");
  [identity.machineToken, grant, ...local].forEach(rememberSecret);
  const available = await exchange("GET", "/connections", { token: grant });
  assert.deepEqual(available.connections.map(value => value.id), [connection], "Worker Connector grant scope");
  return { project, connection, grant, identity, local };
}

function setupPath(machine) {
  return "/api/setup/v1/chat-machines/" + machine.project.id;
}

async function accountState(machine, want) {
  const listing = await exchange("GET", setupPath(machine) + "/clients?source=account", { proof, status: [200, 502, 503] });
  if (!listing?.clients) return false;
  const codex = listing.clients.find(client => client.client === "codex");
  assert(codex?.source === "account" && codex.canSignIn, "Worker exposes Codex account setup");
  const agy = listing.clients.find(client => client.client === "agy");
  assert(agy?.canSaveKey && !agy.canSignIn, "Worker exposes Antigravity key setup");
  return codex.state === want;
}

async function approve(machine) {
  const path = setupPath(machine) + "/clients/codex/sign-in";
  const progress = await exchange("POST", path + "/start", { token: operator, proof, pending: true });
  assert(progress.phase === "pending" && progress.instruction.includes(deviceCode), "Device login did not start");
  machine.project.approve();
  await waitFor("device login approval", async () => {
    const progress = await exchange("GET", path, { token: operator, proof, pending: true });
    return progress.phase === "completed";
  });
  assert(await accountState(machine, "ready"), "Worker profile is ready");
}

function createChat(machine, connection, status = 200) {
  return exchange("POST", directory + "/" + machine.project.id + "/agents", { proof, status, body: {
    client: "codex", credentialSource: "account",
    workspace: { kind: "checkout", repository: { source: connection, path: "owner/repo" }, reference: "main" },
  } });
}

async function turn(machine, revision, ordinal) {
  const prompt = "fixture " + machine.project.id + " turn " + ordinal;
  const answer = "answer " + prompt;
  const after = machine.transcript?.at(-1).seq ?? 0;
  let details;
  const transcript = await withTranscript(machine.path, after, proof, async (until, events) => {
    await exchange("POST", machine.path + "/messages", { proof, body: { text: prompt } });
    const input = await until(event => event.kind === "input_request" || event.kind === "result");
    assert(input.kind === "input_request" && input.text === "Confirm " + prompt && input.turn === ordinal,
      "Input request did not stream while the turn was waiting");
    await exchange("POST", machine.path + "/inputs/" + input.requestId, { proof, body: { text: answer } });
    const result = await until(event => event.kind === "result");
    assert(result.turn === ordinal && result.status === "success", "Codex turn did not succeed");
    assert(events.some(event => event.role === "user" && event.text === prompt), "Streamed user message");
    assert(events.some(event => event.kind === "input_answer" && event.requestId === input.requestId && event.text === answer),
      "Streamed input answer");
    const reply = events.find(event => event.role === "assistant")?.text;
    assert(reply?.endsWith(" [redacted]"), "Streamed Codex response did not redact its credential");
    details = JSON.parse(reply.slice(0, -" [redacted]".length));
    assert.deepEqual(details, {
      prompt, answer, machine: machine.project.id, session: details.session, resume: ordinal > 1,
      revision, cwd: machine.agent.workspace.path, profile: details.profile,
    });
    return events;
  });
  await waitFor("Codex turn to settle", async () => {
    const agent = await exchange("GET", machine.path, { proof });
    return agent.state === "idle" && agent.session === details.session;
  });
  return { transcript, details };
}

async function openChat(machine, revision) {
  const agent = await createChat(machine, machine.connection);
  assert(agent.credentialSource === "account" && agent.workspace.kind === "checkout" && agent.workspace.checkout,
    "Created a checkout-backed subscriber chat");
  machine.agent = agent;
  machine.path = directory + "/" + machine.project.id + "/agents/" + agent.id;
  await exchange("GET", machine.path, { status: 403 });
  Object.assign(machine, await turn(machine, revision, 1));
  assert.match(machine.details.session, /^[a-f0-9-]{36}$/);
  assert.match(machine.details.profile, /^[a-f0-9-]{36}$/);
}

async function assertAccessible(machine) {
  const current = await exchange("GET", machine.path, { proof });
  assert.deepEqual(current.workspace, machine.agent.workspace);
  assert.equal(current.session, machine.details.session);
  await exchange("GET", directory + "/default/agents/" + configuredChat, { proof });
}

async function recreate(first, second, revision) {
  const previous = first.project.compose("ps", "-q").split("\n");
  archivedLogs.push(first.project.logs());
  first.project.down();
  await waitForMachine(first.project.id, "offline");
  const offline = await exchange("GET", first.path, { proof, status: 503 });
  assert.equal(offline.code, "machine_offline");
  await assertAccessible(second);

  first.project.compose("up", "-d");
  first.project.assertNoPublishedPorts();
  assert(first.project.compose("ps", "-q").split("\n").every(id => !previous.includes(id)), "Worker containers were recreated");
  await waitForMachine(first.project.id, "connected");
  await waitFor("recreated worker to reopen its approved profile", () => accountState(first, "ready"));
  const { identity, grant } = credentials(first.project);
  assert(identity.machineId === first.project.id && identity.machineToken === first.identity.machineToken &&
    grant === first.grant, "Recreated worker retained its machine identity and checkout grant");
  await assertAccessible(first);
  await withTranscript(first.path, 0, proof, async (until, events) => {
    await until(event => event.seq === first.transcript.at(-1).seq);
    assert.deepEqual(events, first.transcript, "Reopened transcript");
  });
  const resumed = await turn(first, revision, 2);
  assert.equal(resumed.details.session, first.details.session);
  assert.equal(resumed.details.profile, first.details.profile);
  await assertAccessible(second);
}

function fetchRefs(worker, status, connection = worker.connection) {
  return exchange("GET", "/g/" + connection + "/owner/repo.git/info/refs?service=git-upload-pack", {
    token: worker.grant, status,
  });
}

async function revoke(first, second) {
  await exchange("DELETE", machines + "/" + first.project.id, { proof, status: 401 });
  await assertAccessible(first);
  await fetchRefs(first, 200);
  await exchange("DELETE", machines + "/" + first.project.id, { token: operator });
  assert.equal(await state(first.project.id, machines, operator), "revoked");
  const offline = await exchange("GET", first.path, { proof, status: 503 });
  assert.equal(offline.code, "machine_offline");
  await exchange("GET", "/api/worker/v1/machines/" + first.project.id + "/connect", {
    token: first.identity.machineToken, status: 401,
    headers: {
      Connection: "Upgrade", Upgrade: "websocket",
      "Sec-WebSocket-Protocol": "forge-agents-h2-v1", "Sec-WebSocket-Version": "13",
      "Sec-WebSocket-Key": randomBytes(16).toString("base64"),
    },
  });
  await fetchRefs(first, 401);
  await fetchRefs(second, 200);
  await assertAccessible(second);
}

async function run() {
  assert(configuredChat, "The configured-upstream chat must already exist");
  const { first: firstConnection, second: secondConnection, revision } =
    JSON.parse(central("exec", "-T", "git", "node", "/fixture/git.cjs", "seed"));
  assert(firstConnection && secondConnection && firstConnection !== secondConnection, "Seeded distinct Connector connections");
  await waitFor("Connector proxy registration", async () => {
    const response = await exchange("GET", "/connections", { token: proxy, status: [200, 401, 503] });
    return response?.connections?.length === 2;
  });
  await exchange("POST", machines, { proof, status: 401, body: { name: "Unauthorized worker" } });
  const expired = await enroll("Expired worker", firstConnection);
  expireEnrollment(expired.machineId);
  assert.equal(await state(expired.machineId, machines, operator), "expired");
  await rejectCode(expired);

  const firstEnrollment = await enroll("First worker", firstConnection);
  const first = await pair(firstEnrollment, firstConnection, "first");
  await rejectCode(firstEnrollment);
  const second = await pair(await enroll("Second worker", secondConnection), secondConnection, "second");
  assert(new Set([first.grant, second.grant, ...first.local, ...second.local]).size === 8, "Each machine has separate credentials");
  console.log("ok: copied setup paired two isolated worker projects and rejected invalid enrollments");

  assert(await accountState(first, "needs_setup"), "First worker needs its own approval");
  await approve(first);
  assert(await accountState(second, "needs_setup"), "First approval leaves the second worker unapproved");
  await approve(second);
  await fetchRefs(first, 403, secondConnection);
  await createChat(first, secondConnection, 404);
  await openChat(first, revision);
  await openChat(second, revision);
  assert(first.details.cwd !== second.details.cwd && first.details.session !== second.details.session &&
    first.details.profile !== second.details.profile, "Distinct worktrees, sessions and approved profiles");

  await recreate(first, second, revision);
  console.log("ok: scoped checkout, independent approval, live input and transcript recovery");
  await revoke(first, second);
  console.log("ok: revocation closed the route and withdrew scoped Git access");
}

function verifyLogs() {
  for (const project of projects) assertRedacted(project.logs(), "worker service logs");
  for (const log of archivedLogs) assertRedacted(log, "pre-recreation worker service logs");
  const logs = central("logs", "--no-color", "agents", "chat", "sinterguild", "nginx", "models", "broker", "proxy", "management", "git");
  assertRedacted(logs, "gateway and service logs");
  assert.match(logs, /"POST \/api\/worker\/v1\/machine-enrollments\/exchange HTTP\/1\.1" 200/);
  assert.match(logs, /"GET \/api\/worker\/v1\/machines\/[0-9a-f]{32}\/connect HTTP\/1\.1" 101/);
  assert.match(logs, /POST \/owner\/repo\.git\/git-upload-pack/);
}

try {
  await run();
  verifyLogs();
  console.log("ok: gateway request URLs and service logs contain no fixture secrets");
} catch (error) {
  // Avoid printing request bodies, Docker output or assertion values.
  const message = error.message.split("\n", 1)[0];
  assertRedacted(message, "test failure");
  const location = error.stack?.split("\n").find(line => line.trimStart().startsWith("at "));
  console.error("Paired deployment check failed " + (location?.trim() ?? "at unknown location"));
  console.error(message);
  process.exitCode = 1;
} finally {
  for (const project of projects) {
    try {
      project.cleanup();
    } catch {
      console.error("Could not clean up worker project " + project.name);
      process.exitCode = 1;
    }
  }
}
