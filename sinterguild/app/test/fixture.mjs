import { createServer } from "node:http";
import { once } from "node:events";
import { createSinterGuild } from "../server.mjs";

export const operatorToken = "fixture-management-operator";
export const chatToken = "fixture-chat-access";
export const forgeToken = "fixture-forge-accepted";
export const subscriberToken = "fixture-forge-subscriber";
export const apiKey = "fixture-verified-key";
export const replacementKey = "fixture-replacement-key";
export const instruction = "Use provider verification code FIXTURE-CODE. <b>Provider text</b>";
export const target = {
  sourceId: "a-fixture-connection-with-a-long-shared-prefix-work",
  path: "example-organization/shared-repository-with-a-long-name",
};
export const personal = { sourceId: "a-fixture-connection-with-a-long-shared-prefix-personal", path: target.path };
export const ignored = { sourceId: target.sourceId, path: "example-organization/other-repo" };
export const agentId = "fixture-agent";
export const reply = "The repository uses npm test.";

export async function startFixture(t, chat = chatFixture()) {
  const management = managementFixture();
  const managementURL = await serve(t, management.server);
  const chatURL = await serve(t, chat.server);
  const url = await serve(t, createSinterGuild({ managementURL, chatURL }));
  return { url, management, chat };
}

async function serve(t, server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => new Promise(resolve => {
    server.close(resolve);
    server.closeAllConnections();
  }));
  return `http://127.0.0.1:${server.address().port}`;
}

function fixtureServer(token, handler, setup) {
  const requests = [];
  const server = createServer((req, res) => {
    requests.push({ method: req.method, url: req.url, headers: req.headers });
    const handle = setup && req.url.startsWith("/v1/clients") ? setup.handle : handler;
    if (handle === handler && req.headers.authorization !== `Bearer ${token}`) return send(res, 401, {});
    void handle(req, res).catch(error => res.destroy(error));
  });
  return { requests, server };
}

function managementFixture() {
  const attempts = [];
  const connections = [];
  const service = fixtureServer(operatorToken, async (req, res) => {
    if (req.url === "/v1/connections" && req.method === "GET") return send(res, 200, { configured: true, connections });
    if (req.url === "/v1/connections" && req.method === "POST") {
      const { origin, host, "sec-fetch-site": site } = req.headers;
      if (site === "cross-site" || (origin && new URL(origin).host !== host)) return send(res, 403, {});
      const details = await readJSON(req);
      attempts.push(details);
      if (details.credential !== forgeToken) return send(res, 400, { message: `Rejected ${details.credential}` });
      const id = details.name === "Personal" ? personal.sourceId : target.sourceId;
      const connection = { id, name: details.name, status: "ok" };
      connections.push(connection);
      return send(res, 200, connection);
    }
    if (req.url === "/v1/repositories" && req.method === "GET") {
      const repositories = [personal, target, ignored].filter(repo => connections.some(({ id }) => id === repo.sourceId));
      return send(res, 200, { configured: true, repositories });
    }
    return send(res, 404, {});
  });
  return { ...service, attempts };
}

function chatFixture() {
  const creates = [];
  const messages = [];
  const agents = [];
  const events = [];
  const streams = new Set();
  const setup = setupFixture();
  const service = fixtureServer(chatToken, async (req, res) => {
    if (req.url === "/v1/chat-metadata") return send(res, 200, { chats: [] });
    if (req.url === "/v1/agents" && req.method === "GET") {
      return send(res, 200, { agents: agents.filter(agent => agent.credentialSource !== "account" || subscriber(req)) });
    }
    if (req.url === "/v1/agents" && req.method === "POST") {
      const spec = await readJSON(req);
      if (spec.credentialSource === "account" && !subscriber(req)) return send(res, 403, {});
      creates.push(spec);
      const agent = { id: agentId, state: "created", turns: 0, updatedAt: "2026-01-01T00:00:00Z", ...spec };
      agents.push(agent);
      return send(res, 200, agent);
    }
    if (requiresSubscriber(req, agents[0])) return send(res, 403, {});
    if (req.url === `/v1/agents/${agentId}/stream?after=0` && agents.length) {
      res.writeHead(200, { "Content-Type": "application/x-ndjson" });
      res.flushHeaders();
      events.forEach(event => res.write(event));
      streams.add(res);
      res.on("close", () => streams.delete(res));
      return;
    }
    if (req.url === `/v1/agents/${agentId}/messages` && req.method === "POST" && agents.length) {
      const { text } = await readJSON(req);
      messages.push(text);
      events.push(event(1, "user", text), event(2, "assistant", reply));
      streams.forEach(stream => events.forEach(entry => stream.write(entry)));
      const agent = Object.assign(agents[0], { state: "idle", turns: 1 });
      return send(res, 200, agent);
    }
    return send(res, 404, {});
  }, setup);
  return { ...service, creates, messages, streams, setup };
}

function setupFixture() {
  const shared = {
    gemini: { client: "gemini", source: "environment", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: false },
    claude: {
      client: "claude", source: "environment", state: "needs_attention", deploymentKey: true, canSaveKey: true, canSignIn: false,
    },
    codex: { client: "codex", source: "environment", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: true },
  };
  const account = { ...shared.codex, source: "account" };
  const setup = { shared, account, saved: new Set(), phase: "cancelled", nextPhase: "pending", mutations: [], handle };
  async function handle(req, res) {
    const operator = req.headers.authorization === `Bearer ${operatorToken}`;
    const listing = req.url === "/v1/clients" || req.url === "/v1/clients?source=account";
    if (!operator && !(listing && req.headers.authorization === `Bearer ${chatToken}`)) return send(res, 401, {});
    if (req.url === "/v1/clients") return send(res, 200, { clients: Object.values(shared) });
    if (req.url === "/v1/clients?source=account") {
      if (!subscriber(req)) return send(res, 403, {});
      return send(res, 200, { clients: [account] });
    }
    const [, , , name, route, action] = req.url.split("/");
    const status = shared[name];
    if (!status) return send(res, 404, {});
    if (route === "sign-in") return nativeFixture(setup, req, res, name, action);
    if (route === "key") return keyFixture(setup, req, res, status);
    if (route === "source") {
      const { source } = await readJSON(req);
      selectSource(setup, status, source);
      return send(res, 200, {});
    }
    return send(res, 404, {});
  }
  return setup;
}

function subscriber(req) {
  return req.headers["x-forge-subscriber-token"] === subscriberToken;
}

function requiresSubscriber(req, agent) {
  return req.url.startsWith(`/v1/agents/${agentId}`) && agent?.credentialSource === "account" && !subscriber(req);
}

async function keyFixture(setup, req, res, status) {
  setup.mutations.push([req.method, req.url]);
  if (req.method === "DELETE") {
    setup.saved.delete(status.client);
    if (status.source === "saved") status.state = "needs_setup";
    return send(res, 200, {});
  }
  const { key } = await readJSON(req);
  if (![apiKey, replacementKey].includes(key)) return send(res, 422, { message: key });
  if (req.method === "PUT") {
    setup.saved.add(status.client);
    selectSource(setup, status, "saved");
  }
  return send(res, 200, {});
}

async function nativeFixture(setup, req, res, name, action) {
  if (!subscriber(req)) return send(res, 403, {});
  if (name !== "codex") return send(res, 404, {});
  for await (const _part of req) return send(res, 400, {});
  if (action) setup.mutations.push([req.method, req.url]);
  const transitions = { start: "pending", cancel: "cancelled", "sign-out": "cancelled" };
  setup.phase = action ? transitions[action] : setup.nextPhase;
  setup.account.state = setup.phase === "completed" ? "ready" : "needs_setup";
  return send(res, 200, { phase: setup.phase, instruction });
}

function selectSource(setup, status, source) {
  const available = source === "saved" ? setup.saved.has(status.client) : status.deploymentKey;
  Object.assign(status, { source, state: available ? "ready" : "needs_setup" });
}

function event(seq, role, text) {
  return JSON.stringify({ event: { seq: String(seq), kind: "message", turn: 1, role, text } }) + "\n";
}

function send(res, status, value) {
  res.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(value));
}

async function readJSON(req) {
  const parts = [];
  for await (const part of req) parts.push(part);
  return JSON.parse(Buffer.concat(parts).toString());
}
