import { createServer } from "node:http";
import { once } from "node:events";
import { createSinterGuild } from "../server.mjs";

export const operatorToken = "fixture-management-operator";
export const chatToken = "fixture-chat-access";
export const forgeToken = "fixture-forge-accepted";
export const subscriberToken = "fixture-forge-subscriber";
export const subscribersPath = "/v1/subscribers";
export const invitesPath = "/v1/subscriber-invites";
export const redeemPath = `${invitesPath}/redeem`;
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

export async function startFixture(t, chat = chatFixture(), publicURL, authOptions) {
  const management = managementFixture(authOptions?.managementGatewayToken);
  if (typeof chat.setRepositories === "function") {
    chat.setRepositories(() => management.connections.length ? management.listRepositories() : [target, personal]);
  }
  const managementURL = await serve(t, management.server);
  const chatURL = await serve(t, chat.server);
  const url = await serve(t, createSinterGuild({ managementURL, chatURL, publicURL, ...authOptions }));
  return { url, management, chat };
}

export async function serve(t, server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => new Promise(resolve => {
    server.close(resolve);
    server.closeAllConnections();
  }));
  return `http://127.0.0.1:${server.address().port}`;
}

export function fixtureServer(token, handler, extraHandler, gatewayToken) {
  const requests = [];
  const server = createServer((req, res) => {
    requests.push({ method: req.method, url: req.url, headers: req.headers });
    const handle = extraHandler?.(req) ?? handler;
    const okBearer = req.headers.authorization === `Bearer ${token}`;
    const okGateway = Boolean(gatewayToken && req.headers.authorization === `Bearer ${gatewayToken}` && req.headers["x-forge-user-id"]);
    if (handle === handler && !okBearer && !okGateway) return send(res, 401, {});
    void handle(req, res).catch(error => res.destroy(error));
  });
  return { requests, server };
}

function managementFixture(gatewayToken) {
  const attempts = [];
  const connections = [];
  const listRepositories = () => [personal, target, ignored].filter(repo => connections.some(({ id }) => id === repo.sourceId));
  const service = fixtureServer(operatorToken, async (req, res) => {
    if (isForbiddenGatewayAdmin(req, gatewayToken)) return send(res, 403, {});
    if (req.url === "/v1/connections" && req.method === "GET") return send(res, 200, { configured: true, connections });
    if (req.url === "/v1/connections" && req.method === "POST") return addManagementConnection(req, res, attempts, connections);
    if (req.url === "/v1/repositories" && req.method === "GET") {
      return send(res, 200, { configured: true, repositories: listRepositories() });
    }
    return send(res, 404, {});
  }, undefined, gatewayToken);
  return { ...service, attempts, connections, listRepositories };
}

function isForbiddenGatewayAdmin(req, gatewayToken) {
  return Boolean(gatewayToken && req.headers.authorization === `Bearer ${gatewayToken}` && req.headers["x-forge-user-role"] !== "admin");
}

async function addManagementConnection(req, res, attempts, connections) {
  const { origin, host, "sec-fetch-site": site } = req.headers;
  if (site === "cross-site" || (origin && new URL(origin).host !== host)) return send(res, 403, {});
  const details = await readJSON(req);
  attempts.push(details);
  if (details.credential !== forgeToken) return send(res, 400, { message: `Rejected ${details.credential}` });
  const id = details.name === "Personal" ? personal.sourceId : target.sourceId;
  const connection = { id, name: details.name || undefined, status: "ok" };
  connections.push(connection);
  return send(res, 200, connection);
}

export function chatFixture(gatewayToken) {
  const creates = [];
  const messages = [];
  const agents = [];
  const events = [];
  const streams = new Set();
  const enrollment = inviteFixture();
  const isGateway = req => Boolean(
    gatewayToken && req.headers.authorization === `Bearer ${gatewayToken}` && req.headers["x-forge-user-id"],
  );
  const subscriberIdOf = req => {
    if (isGateway(req)) return req.headers["x-forge-user-id"];
    const proof = req.headers["x-forge-subscriber-token"];
    return enrollment.tokens.has(proof) ? proof : undefined;
  };
  const setup = setupFixture(subscriberIdOf, isGateway);
  const machines = machinesFixture(isGateway);
  let getRepositories = () => [personal, target];
  const service = fixtureServer(chatToken, async (req, res) => {
    if (req.url === "/v1/chat-metadata") return send(res, 200, { chats: [] });
    if (req.url === "/v1/repositories" && req.method === "GET") {
      return send(res, 200, { configured: true, repositories: getRepositories() });
    }
    if (req.url === "/v1/agents" && req.method === "GET") {
      const caller = subscriberIdOf(req);
      return send(res, 200, {
        agents: agents.filter(agent => agent.credentialSource !== "account" || (caller && (!agent.owner || agent.owner === caller))),
      });
    }
    if (req.url === "/v1/agents" && req.method === "POST") {
      const spec = await readJSON(req);
      const caller = subscriberIdOf(req);
      if (spec.credentialSource === "account" && !caller) return send(res, 403, {});
      creates.push({ ...spec, userId: req.headers["x-forge-user-id"] });
      const id = agents.length === 0 ? agentId : `${agentId}-${agents.length + 1}`;
      const agent = {
        id, state: "created", turns: 0, updatedAt: "2026-01-01T00:00:00Z", ...spec,
        ...(spec.credentialSource === "account" ? { owner: caller } : {}),
      };
      agents.push(agent);
      return send(res, 200, agent);
    }
    return openAgent(req, res);
  }, req => {
    if (machines.matches(req.url)) return machines.handle;
    if (req.url.startsWith("/v1/clients")) return setup.handle;
    if ([subscribersPath, invitesPath, redeemPath].includes(req.url)) return enrollment.handle;
  }, gatewayToken);
  return {
    ...service, creates, messages, streams, setup, enrollment,
    setRepositories(loader) { getRepositories = loader; },
    enableDefault: machines.enableDefault,
    disableDefault: machines.disableDefault,
  };

  async function openAgent(req, res) {
    const agent = agents.find(({ id }) => req.url === `/v1/agents/${id}`
      || req.url.startsWith(`/v1/agents/${id}/`));
    if (!agent) return send(res, 404, {});
    const caller = subscriberIdOf(req);
    if (agent.credentialSource === "account" && (!caller || (agent.owner && agent.owner !== caller))) return send(res, 403, {});
    if (req.url === `/v1/agents/${agent.id}`) return send(res, 200, agent);
    if (req.url === `/v1/agents/${agent.id}/stream?after=0`) {
      res.writeHead(200, { "Content-Type": "application/x-ndjson" });
      res.flushHeaders();
      events.forEach(event => res.write(event));
      streams.add(res);
      res.on("close", () => streams.delete(res));
      return;
    }
    if (req.url === `/v1/agents/${agent.id}/messages` && req.method === "POST") {
      const { text } = await readJSON(req);
      messages.push(text);
      events.push(event(1, "user", text), event(2, "assistant", reply));
      streams.forEach(stream => events.forEach(entry => stream.write(entry)));
      Object.assign(agent, { state: "idle", turns: 1 });
      return send(res, 200, agent);
    }
    return send(res, 404, {});
  }
}

function machinesFixture(isGateway) {
  let builtIn = null;
  const isOperatorOrAdmin = req => req.headers.authorization === `Bearer ${operatorToken}`
    || (isGateway(req) && req.headers["x-forge-user-role"] === "admin");
  const list = () => (builtIn ? [builtIn] : []);
  return {
    matches: url => url === "/v1/chat-machines" || url === "/v1/machines" || url === "/v1/machines/default",
    enableDefault(name = "Built-in server") { builtIn = { machineId: "default", name, state: "configured" }; },
    disableDefault() { builtIn = null; },
    async handle(req, res) {
      if (req.url === "/v1/chat-machines" && req.method === "GET") {
        const ok = req.headers.authorization === `Bearer ${chatToken}` || isOperatorOrAdmin(req) || isGateway(req);
        return ok ? send(res, 200, { machines: list() }) : send(res, 401, {});
      }
      if (!isOperatorOrAdmin(req)) return send(res, isGateway(req) ? 403 : 401, {});
      if (req.url === "/v1/machines" && req.method === "GET") return send(res, 200, { machines: list() });
      if (req.url === "/v1/machines/default") return handleDefaultMachine(req, res);
      return send(res, 404, {});
    },
  };

  async function handleDefaultMachine(req, res) {
    if (req.method === "PUT") {
      const body = await readJSON(req);
      const name = typeof body?.name === "string" && body.name.trim() ? body.name.trim() : "Built-in server";
      builtIn = { machineId: "default", name, state: "configured" };
      return send(res, 200, builtIn);
    }
    if (req.method === "DELETE") {
      if (!builtIn) return send(res, 400, {});
      builtIn = null;
      return send(res, 200, {});
    }
    return send(res, 404, {});
  }
}

function inviteFixture() {
  const reserved = new Set();
  const pending = new Map();
  const tokens = new Set([subscriberToken]);
  const requests = [];
  let autoCount = 0;
  async function handle(req, res) {
    const { method, url, headers } = req;
    const provision = url === subscribersPath;
    const create = url === invitesPath;
    const bearer = headers.authorization;
    if (method !== "POST") return send(res, 405, {});
    if (bearer !== `Bearer ${operatorToken}` && (provision || create || bearer !== `Bearer ${chatToken}`)) {
      return send(res, 401, {});
    }
    const body = await readOptionalJSON(req);
    requests.push({ url, bearer, body, proof: headers["x-forge-subscriber-token"] });
    if (provision) {
      const subscriberId = body.subscriberId ?? `auto-subscriber-${++autoCount}`;
      if (reserved.has(subscriberId)) return send(res, 409, {});
      reserved.add(subscriberId);
      const token = `fixture-subscriber-${subscriberId}`;
      tokens.add(token);
      return send(res, 200, { subscriberId, subscriberToken: token });
    }
    if (create) {
      const { subscriberId } = body;
      if (reserved.has(subscriberId)) return send(res, 409, {});
      reserved.add(subscriberId);
      const inviteCode = `fixture-invite-${subscriberId}`;
      pending.set(inviteCode, `fixture-subscriber-${subscriberId}`);
      return send(res, 200, { inviteCode });
    }
    const { inviteCode } = body;
    const token = pending.get(inviteCode);
    // Echo a rejected value to exercise the browser's safe error display.
    if (!pending.delete(inviteCode)) return send(res, 400, { message: `Rejected ${inviteCode}` });
    tokens.add(token);
    return send(res, 200, { subscriberToken: token });
  }
  return { handle, requests, tokens };
}

function setupFixture(subscriberIdOf, isGateway) {
  const shared = {
    gemini: { client: "gemini", source: "environment", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: false },
    claude: {
      client: "claude", source: "environment", state: "needs_attention", deploymentKey: true, canSaveKey: true, canSignIn: false,
    },
    codex: { client: "codex", source: "environment", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: true },
  };
  const account = { ...shared.codex, source: "account" };
  const readySubscribers = new Set();
  const setup = { shared, readySubscribers, saved: new Set(), phase: "cancelled", nextPhase: "pending", mutations: [], handle };
  async function handle(req, res) {
    if (!setupAuthorized(req, isGateway)) return send(res, 401, {});
    if (req.url === "/v1/clients") return send(res, 200, { clients: Object.values(shared) });
    if (req.url === "/v1/clients?source=account") return accountListing(req, res, subscriberIdOf, readySubscribers, account);
    return handleSetupRoute(setup, req, res, subscriberIdOf);
  }
  return setup;
}

function setupAuthorized(req, isGateway) {
  const gateway = isGateway(req);
  const operator = req.headers.authorization === `Bearer ${operatorToken}` || (gateway && req.headers["x-forge-user-role"] === "admin");
  const listing = req.url === "/v1/clients" || req.url === "/v1/clients?source=account";
  const chatAllowed = req.headers.authorization === `Bearer ${chatToken}` || gateway;
  return operator || (listing && chatAllowed);
}

function accountListing(req, res, subscriberIdOf, readySubscribers, account) {
  const caller = subscriberIdOf(req);
  if (!caller) return send(res, 403, {});
  const state = readySubscribers.has(caller) ? "ready" : "needs_setup";
  return send(res, 200, { clients: [{ ...account, state }] });
}

async function handleSetupRoute(setup, req, res, subscriberIdOf) {
  const [, , , name, route, action] = req.url.split("/");
  const status = setup.shared[name];
  if (!status) return send(res, 404, {});
  const caller = subscriberIdOf(req);
  if (route === "sign-in") return caller ? nativeFixture(setup, req, res, name, action, caller) : send(res, 403, {});
  if (route === "key") return keyFixture(setup, req, res, status);
  if (route === "source") {
    const { source } = await readJSON(req);
    selectSource(setup, status, source);
    return send(res, 200, {});
  }
  return send(res, 404, {});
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

async function nativeFixture(setup, req, res, name, action, caller) {
  if (name !== "codex") return send(res, 404, {});
  for await (const _part of req) return send(res, 400, {});
  if (action) setup.mutations.push([req.method, req.url]);
  const transitions = { start: "pending", cancel: "cancelled", "sign-out": "cancelled" };
  setup.phase = action ? transitions[action] : setup.nextPhase;
  if (setup.phase === "completed") setup.readySubscribers.add(caller);
  else setup.readySubscribers.delete(caller);
  return send(res, 200, { phase: setup.phase, instruction });
}

function selectSource(setup, status, source) {
  const available = source === "saved" ? setup.saved.has(status.client) : status.deploymentKey;
  Object.assign(status, { source, state: available ? "ready" : "needs_setup" });
}

function event(seq, role, text) {
  return JSON.stringify({ event: { seq: String(seq), kind: "message", turn: 1, role, text } }) + "\n";
}

export function send(res, status, value) {
  res.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(value));
}

export async function readJSON(req) {
  const parts = [];
  for await (const part of req) parts.push(part);
  return JSON.parse(Buffer.concat(parts).toString());
}

async function readOptionalJSON(req) {
  const parts = [];
  for await (const part of req) parts.push(part);
  const raw = Buffer.concat(parts).toString().trim();
  return raw ? JSON.parse(raw) : {};
}
