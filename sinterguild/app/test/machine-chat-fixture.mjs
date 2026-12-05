import { chatToken, fixtureServer, operatorToken, readJSON, send, subscriberToken } from "./fixture.mjs";

export const alphaId = "a".repeat(32);
export const betaId = "b".repeat(32);
export const sharedId = "same";
const directory = "/v1/chat-machines";
const session = `/agents/${sharedId}`;

export function machineChatFixture() {
  const alpha = machine("Alpha", "codex");
  const beta = machine("Beta", "claude");
  const legacy = machine("Legacy", "gemini");
  alpha.agent = undefined;
  const machines = new Map([["default", legacy], [alphaId, alpha], [betaId, beta]]);
  const listing = (_req, res) => send(res, 200, { machines: [...machines].map(([machineId, { name, online }]) => {
    const state = online ? "connected" : "offline";
    return { machineId, name, state: machineId === "default" ? "configured" : state };
  }) });
  const service = fixtureServer(chatToken, async (req, res) => {
    const url = new URL(req.url, "http://localhost");
    if (url.pathname === directory) return listing(req, res);
    const [, machineId, path] = /^\/v1\/chat-machines\/([^/]+)(\/.*)$/.exec(url.pathname) ?? ["", "default", url.pathname.slice(3)];
    const target = machines.get(machineId);
    if (!target) return send(res, 404, {});
    await handle(target, req, res, path, url.searchParams);
  }, req => {
    if (req.url === directory && req.headers.authorization === `Bearer ${operatorToken}`) return listing;
  });
  return { ...service, alpha, beta, legacy };
}

function machine(name, client) {
  const worktree = `${name} worktree`;
  const target = {
    name, online: true, client, worktree, accountReady: true, streams: new Set(), events: [], creates: [], messages: [], answers: [],
    agent: {
      id: sharedId, client, state: "idle", updatedAt: "2026-01-01T00:00:00Z", workspace: { kind: "checkout", checkout: worktree },
    },
    setOnline(online) {
      target.online = online;
      if (!online) target.streams.forEach(stream => stream.end());
    },
    append(kind, fields) {
      const event = { seq: String(target.events.length + 1), kind, turn: 1, ...fields };
      const line = JSON.stringify({ event }) + "\n";
      target.events.push(line);
      target.streams.forEach(stream => stream.write(line));
    },
  };
  target.append("message", { role: "assistant", text: `Transcript from ${worktree}` });
  return target;
}

async function handle(target, req, res, path, query) {
  const proof = req.headers["x-forge-subscriber-token"] === subscriberToken;
  if (path === "/chat-metadata") return send(res, 200, { chats: [] });
  if (path === "/clients" && query.has("source") && !proof) return send(res, 403, {});
  if (!target.online) return send(res, 503, { code: "machine_offline" });
  if (path === "/clients") return readiness(target, res, query.has("source"));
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
    target.append("message", { role: "assistant", text: `Reply from ${agent.workspace.checkout}` });
    return send(res, 200, agent);
  }
  if (path === session + "/inputs/question") {
    const answer = await readJSON(req);
    target.answers.push(answer);
    target.append("input_answer", { requestId: "question", ...answer });
    return send(res, 200, agent);
  }
  return send(res, 404, {});
}

function readiness({ name, client, accountReady }, res, account) {
  const source = account ? "account" : "saved";
  const ready = name === "Alpha" ? account && accountReady : !account;
  const clients = [{ client, source, state: ready ? "ready" : "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: false }];
  return send(res, 200, { clients });
}

async function create(target, req, res, proof) {
  const spec = await readJSON(req);
  if (spec.credentialSource === "account" && !proof) return send(res, 403, {});
  target.creates.push(spec);
  target.agent = { ...spec, id: sharedId, state: "idle", updatedAt: "2026-01-01T00:00:00Z",
    workspace: { kind: "checkout", checkout: target.worktree } };
  return send(res, 200, target.agent);
}

function stream(target, res, after) {
  res.writeHead(200, { "Content-Type": "application/x-ndjson" });
  res.flushHeaders();
  target.events.slice(after).forEach(line => res.write(line));
  target.streams.add(res);
  res.on("close", () => target.streams.delete(res));
}
