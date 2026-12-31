import assert from "node:assert/strict";
import { chatToken, fixtureServer, operatorToken, readJSON, send, subscribersPath, subscriberToken } from "./fixture.mjs";

export const alphaId = "a".repeat(32);
export const betaId = "b".repeat(32);
export const sharedId = "same";
const directory = "/v1/chat-machines";
const setupMachines = "/v1/machines";
const session = `/agents/${sharedId}`;

export function machineChatFixture({ pairing = false } = {}) {
  const legacy = machine("Legacy", "gemini", { existing: !pairing });
  const machines = new Map();
  if (!pairing) {
    machines.set("default", legacy);
    machines.set(alphaId, machine("Alpha", "codex", { existing: false }));
    machines.set(betaId, machine("Beta", "claude"));
  }
  const pairings = pairing ? pairingFixture(machines) : undefined;
  const subscriberTokens = new Set([subscriberToken]);
  const provisions = [];
  let getRepositories = () => [];
  const service = fixtureServer(chatToken, request, req => {
    if (req.url === subscribersPath) return enrollSubscriber;
    if (pairings && (req.url === setupMachines || req.url.startsWith(setupMachines + "/"))) return pairings.handle;
    if (req.headers.authorization === `Bearer ${operatorToken}` && (req.url === directory || req.url.includes("/clients"))) {
      return (req, res) => request(req, res);
    }
  });
  return {
    ...service, alpha: machines.get(alphaId), beta: machines.get(betaId), legacy, machines, pairings, provisions,
    setRepositories(loader) { getRepositories = loader; },
  };

  async function enrollSubscriber(req, res) {
    if (req.method !== "POST" || req.headers.authorization !== `Bearer ${operatorToken}`) return send(res, 401, {});
    if (req.headers["x-forge-subscriber-token"]) return send(res, 400, {});
    await readJSON(req);
    const subscriberId = `paired-subscriber-${provisions.length + 1}`;
    const token = `fixture-subscriber-${subscriberId}`;
    provisions.push({ subscriberId, subscriberToken: token });
    subscriberTokens.add(token);
    return send(res, 200, { subscriberId, subscriberToken: token });
  }

  async function request(req, res) {
    const url = new URL(req.url, "http://localhost");
    if (url.pathname === "/v1/repositories" && req.method === "GET") {
      return send(res, 200, { configured: true, repositories: getRepositories() });
    }
    if (url.pathname === directory) return send(res, 200, {
      machines: listedMachines(machines).filter(({ state }) => !["waiting", "expired"].includes(state)),
    });
    const [, machineId, path] = /^\/v1\/chat-machines\/([^/]+)(\/.*)$/.exec(url.pathname) ?? ["", "default", url.pathname.slice(3)];
    if (path === "/chat-metadata" && machineId === "default" && !machines.has("default")) {
      return send(res, 200, { chats: [] });
    }
    const target = machines.get(machineId);
    if (!target) return send(res, 404, {});
    await handle(target, req, res, path, url.searchParams, subscriberTokens);
  }
}

function listedMachines(machines) {
  return [...machines].map(([machineId, { name, state, connectionIds }]) => ({
    machineId, name, state: machineId === "default" ? "configured" : state,
    ...(machineId !== "default" && connectionIds !== undefined ? { connectionIds } : {}),
  }));
}

function machine(name, client, { state = "connected", accountReady = true, existing = true } = {}) {
  const worktree = `${name} worktree`;
  const target = {
    name, state, client, worktree, accountReady, metadata: { id: sharedId },
    streams: new Set(), events: [], creates: [], messages: [], answers: [],
    agent: existing ? agentOn({ client }, worktree) : undefined,
    setOnline(online) {
      target.state = online ? "connected" : "offline";
      if (!online) target.streams.forEach(stream => stream.end());
    },
    append(kind, fields) {
      const event = { seq: String(target.events.length + 1), kind, turn: 1, ...fields };
      const line = JSON.stringify({ event }) + "\n";
      target.events.push(line);
      target.streams.forEach(stream => stream.write(line));
    },
  };
  if (existing) seedTranscript(target);
  return target;
}

function seedTranscript(target) {
  target.append("message", { role: "assistant", text: `Transcript from ${target.worktree}` });
}

function agentOn(spec, worktree) {
  return { ...spec, id: sharedId, state: "idle", updatedAt: "2026-01-01T00:00:00Z",
    workspace: { kind: "checkout", checkout: worktree } };
}

async function handle(target, req, res, path, query, subscriberTokens) {
  const proof = subscriberTokens.has(req.headers["x-forge-subscriber-token"]);
  if (path === "/chat-metadata") return send(res, 200, { chats: [target.metadata] });
  if (path === "/chat-metadata/" + sharedId && req.method === "PATCH") {
    Object.assign(target.metadata, await readJSON(req));
    return send(res, 200, target.metadata);
  }
  if (path === "/clients" && query.has("source") && !proof) return send(res, 403, {});
  if (target.state !== "connected") return send(res, 503, { code: "machine_offline" });
  if (path === "/clients") return readiness(target, res, query.has("source"));
  if (path.startsWith("/clients/codex/sign-in")) return signIn(target, req, res, path, proof);
  return handleAgent(target, req, res, path, query, proof);
}

async function handleAgent(target, req, res, path, query, proof) {
  if (path === "/agents" && req.method === "POST") return create(target, req, res, proof);
  const agent = target.agent;
  const canAccess = agent && (agent.credentialSource !== "account" || proof);
  if (path === "/agents") return send(res, 200, { agents: canAccess ? [agent] : [] });
  if (!canAccess) return send(res, 404, {});
  if (path === session) return send(res, 200, agent);
  if (path === session + "/stream") return stream(target, res, Number(query.get("after")));
  if (path === session + "/messages") {
    const { text } = await readJSON(req);
    target.messages.push(text);
    target.append("message", { role: "user", text });
    target.append("message", { role: "assistant", text: `Reply from ${agent.workspace.checkout}` });
    return send(res, 200, agent);
  }
  if (path === session + "/stop") {
    agent.state = "stopped";
    return send(res, 200, agent);
  }
  if (path.startsWith(session + "/inputs/")) {
    const answer = await readJSON(req);
    target.answers.push(answer);
    target.append("input_answer", { requestId: path.split("/").at(-1), ...answer });
    return send(res, 200, agent);
  }
  return send(res, 404, {});
}

function readiness({ client, accountReady }, res, account) {
  const source = account ? "account" : "saved";
  const ready = client === "codex" ? account && accountReady : !account;
  const clients = [{ client, source, state: ready ? "ready" : "needs_setup", deploymentKey: false,
    canSaveKey: true, canSignIn: client === "codex" }];
  return send(res, 200, { clients });
}

function signIn(target, req, res, path, proof) {
  if (!proof || req.headers.authorization !== `Bearer ${operatorToken}`) return send(res, 403, {});
  if (path.endsWith("/start") && req.method === "POST") {
    target.signInStarted = true;
    return send(res, 200, { phase: "pending", instruction: `Approve synthetic Codex device code ${deviceCode(target)}.` });
  }
  if (path === "/clients/codex/sign-in" && req.method === "GET" && target.signInStarted) {
    if (target.accountReady) return send(res, 200, { phase: "completed" });
    return send(res, 200, { phase: "pending", instruction: `Approve synthetic Codex device code ${deviceCode(target)}.` });
  }
  return send(res, 404, {});
}

export function deviceCode({ name }) {
  return `SYNTHETIC-${name.toUpperCase().replaceAll(" ", "-")}`;
}

async function create(target, req, res, proof) {
  const spec = await readJSON(req);
  if (spec.credentialSource === "account" && !proof) return send(res, 403, {});
  if (!target.agent) seedTranscript(target);
  target.creates.push(spec);
  target.agent = agentOn(spec, target.worktree);
  return send(res, 200, target.agent);
}

function stream(target, res, after) {
  res.writeHead(200, { "Content-Type": "application/x-ndjson" });
  res.flushHeaders();
  target.events.slice(after).forEach(line => res.write(line));
  target.streams.add(res);
  res.on("close", () => target.streams.delete(res));
}

function pairingFixture(machines) {
  const pending = new Map();
  const codes = [];

  function issue(res, machineId) {
    const enrollmentCode = `synthetic-enrollment-${machineId}-${codes.length + 1}`;
    codes.push(enrollmentCode);
    pending.set(machineId, enrollmentCode);
    machines.get(machineId).state = "waiting";
    return send(res, 200, {
      machineId, enrollmentCode, expiresAt: new Date(Date.now() + 600_000).toISOString(),
    });
  }

  async function handle(req, res) {
    if (req.headers.authorization !== `Bearer ${operatorToken}` || req.headers["x-forge-subscriber-token"]) {
      return send(res, 403, {});
    }
    if (req.url === setupMachines && req.method === "GET") {
      return send(res, 200, { machines: listedMachines(machines).filter(({ machineId }) => machineId !== "default") });
    }
    if (req.url === setupMachines && req.method === "POST") {
      const machineId = [alphaId, betaId].find(id => !machines.has(id));
      if (!machineId) return send(res, 409, {});
      const { name, connectionIds } = await readJSON(req);
      machines.set(machineId, machine(name, "codex", { state: "waiting", accountReady: false, existing: false }));
      machines.get(machineId).connectionIds = connectionIds;
      return issue(res, machineId);
    }
    const [, machineId] = /^\/v1\/machines\/([^/]+)\/retry$/.exec(req.url) ?? [];
    if (req.method === "POST" && machines.get(machineId)?.state === "expired") return issue(res, machineId);
    return send(res, 404, {});
  }

  return {
    handle, codes,
    expire(machineId) {
      assert.ok(pending.delete(machineId));
      machines.get(machineId).state = "expired";
    },
    connect(machineId, code) {
      assert.ok(pending.has(machineId));
      assert.equal(pending.get(machineId), code);
      pending.delete(machineId);
      machines.get(machineId).setOnline(true);
    },
  };
}
