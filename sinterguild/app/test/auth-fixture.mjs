import { once } from "node:events";
import { createServer } from "node:http";
import { text } from "node:stream/consumers";
import { createSinterGuild } from "../server.mjs";

export const usersToken = "fixture-users-service-token";
export const managementGatewayToken = "fixture-management-gateway-token";
export const chatGatewayToken = "fixture-chat-gateway-token";
export const operatorToken = "fixture-operator-bearer";
export const chatToken = "fixture-chat-bearer";
export const adminCookie = "session-admin-valid";
export const memberCookie = "session-member-valid";
export const expiredCookie = "session-expired";
export const revokedCookie = "session-revoked";
export const disabledCookie = "session-disabled";
export const adminUser = { id: "usr_admin01", role: "admin", status: "active" };
export const memberUser = { id: "usr_member02", role: "member", status: "active" };
export const machineId = "a".repeat(32);

export const spoofedHeaders = {
  "X-Forge-User-Id": "spoofed_user",
  "X-Forge-User-Role": "admin",
  "X-Forge-Operator": "true",
  "X-Forge-Subscriber": "spoofed_sub",
  "Grpc-Metadata-Authorization": "Bearer spoofed",
  "Grpc-Metadata-X-Forge-User-Id": "spoofed_user",
  "Grpc-Metadata-X-Forge-User-Role": "admin",
};

const stubProduct = (_req, res) => res.writeHead(404).end();

export async function listen(t, server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => new Promise(resolve => {
    server.close(resolve);
    server.closeAllConnections();
  }));
  return `http://127.0.0.1:${server.address().port}`;
}

export function createUsersMock() {
  const requests = [];
  const sessions = new Map([
    [adminCookie, { user: adminUser, session: { id: "ses_admin", userId: adminUser.id } }],
    [memberCookie, { user: memberUser, session: { id: "ses_member", userId: memberUser.id } }],
  ]);
  let resolveMode = "";
  let authMode = "";
  let expectedToken = usersToken;

  const server = createServer(async (req, res) => {
    const body = await text(req);
    requests.push({ method: req.method, url: req.url, headers: req.headers, body });
    if (req.url === "/v1/sessions:resolve" && req.method === "POST") {
      return handleResolve(req, res, body);
    }
    return handleBrowserAuth(req, res, body);
  });

  return {
    server,
    requests,
    sessions,
    setResolveMode: mode => { resolveMode = mode; },
    setAuthMode: mode => { authMode = mode; },
    setExpectedToken: token => { expectedToken = token; },
  };

  function handleResolve(req, res, body) {
    if (req.headers.authorization !== `Bearer ${expectedToken}`) return json(res, 401, { message: "unauthenticated" });
    if (resolveMode === "500") return json(res, 500, { message: "boom" });
    if (resolveMode === "302") return res.writeHead(302, { Location: "/other" }).end();
    if (resolveMode === "bad-json") return res.writeHead(200, { "Content-Type": "application/json" }).end("{bad");
    if (resolveMode === "bad-role") return json(res, 200, { user: { id: "usr_1", role: "superuser", status: "active" } });
    if (resolveMode === "disabled-in-200") return json(res, 200, { user: { id: "usr_1", role: "member", status: "disabled" } });

    const { token } = JSON.parse(body || "{}");
    const entry = sessions.get(token);
    if (!entry) return json(res, 401, { message: "unauthenticated" });
    return json(res, 200, entry);
  }

  function handleBrowserAuth(req, res, body) {
    if (authMode === "redirect-status" && req.url === "/auth/status") {
      return res.writeHead(302, { Location: "/", "Set-Cookie": "leaked=1" }).end();
    }
    if (authMode.startsWith("unsafe-location:")) {
      const location = authMode.slice("unsafe-location:".length);
      const headers = { "Set-Cookie": "forge_users_session=leaked; Path=/; HttpOnly" };
      if (location) headers.Location = location;
      return res.writeHead(303, headers).end();
    }
    if (authMode === "login-redirect" && req.url.startsWith("/auth/login/")) {
      res.setHeader("Set-Cookie", ["forge_users_session_flow=flow1; Path=/auth/callback; HttpOnly"]);
      return res.writeHead(302, { Location: "https://idp.example.test/authorize?state=s1" }).end();
    }
    if (req.url.startsWith("/auth/callback/")) {
      res.setHeader("Set-Cookie", [
        "forge_users_session_flow=; Path=/auth/callback; Max-Age=0; HttpOnly",
        `forge_users_session=${adminCookie}; Path=/; HttpOnly; SameSite=Lax`,
      ]);
      res.setHeader("Cache-Control", "public, max-age=300");
      return res.writeHead(303, { Location: "/?welcome=1" }).end();
    }
    if (req.url.startsWith("/auth/login/") && req.method === "POST") {
      res.setHeader("Set-Cookie", ["forge_users_session_flow=flow-digest; Path=/auth/callback; HttpOnly; SameSite=Lax"]);
      res.setHeader("Cache-Control", "public, max-age=60");
      return json(res, 200, { authUrl: "https://idp.example.test/authorize", path: req.url, body });
    }
    if (req.url.startsWith("/auth/local/") && req.method === "POST") {
      res.setHeader("Set-Cookie", [`forge_users_session=${adminCookie}; Path=/; HttpOnly; SameSite=Lax`]);
      res.setHeader("Cache-Control", "public, max-age=60");
      return json(res, 200, { method: req.method, url: req.url, body });
    }
    if (req.url === "/auth/logout" && req.method === "POST") {
      res.setHeader("Set-Cookie", ["forge_users_session=; Path=/; Max-Age=0; HttpOnly"]);
      return res.writeHead(204).end();
    }
    res.setHeader("Cache-Control", "public, max-age=60");
    return json(res, 200, { method: req.method, url: req.url, body });
  }
}

export function createUpstreamMock() {
  const requests = [];
  const streams = [];
  let mode = "";

  const server = createServer(async (req, res) => {
    if (req.url.includes("/stream")) {
      requests.push({ method: req.method, url: req.url, headers: req.headers, body: "" });
      return handleStream(res);
    }
    const body = await text(req);
    requests.push({ method: req.method, url: req.url, headers: req.headers, body });
    if (mode === "redirect") {
      return res.writeHead(302, { Location: "/private", "Set-Cookie": "upstream=1" }).end();
    }
    if (req.url === "/v1/machines" && req.method === "POST") {
      return json(res, 200, { machineId, enrollmentCode: "code-1", expiresAt: "2027-01-01T00:00:00Z" });
    }
    if (req.url === `/v1/machines/${machineId}/retry` && req.method === "POST") {
      return json(res, 200, { machineId, enrollmentCode: "code-2", expiresAt: "2027-01-01T00:00:00Z" });
    }
    return json(res, 200, {
      ok: true,
      method: req.method,
      url: req.url,
      userId: req.headers["x-forge-user-id"] ?? null,
      role: req.headers["x-forge-user-role"] ?? null,
    });
  });

  return { server, requests, streams, setMode: next => { mode = next; } };

  function handleStream(res) {
    const state = { res, closed: false };
    streams.push(state);
    res.on("close", () => { state.closed = true; });
    res.writeHead(200, { "Content-Type": "application/x-ndjson" });
    res.flushHeaders();
    res.write('{"event":{"seq":"1","text":"first"}}\n');
  }
}

export async function startAuthGateway(t, overrides = {}) {
  const users = overrides.users ?? createUsersMock();
  const management = overrides.management ?? createUpstreamMock();
  const chat = overrides.chat ?? createUpstreamMock();
  const managementURL = await listen(t, management.server);
  const chatURL = await listen(t, chat.server);
  const usersURL = overrides.disableUsers ? undefined : (overrides.usersURL ?? await listen(t, users.server));
  const gateway = createSinterGuild({
    devHandler: stubProduct,
    managementURL,
    chatURL,
    usersURL,
    usersToken: overrides.disableUsers ? undefined : usersToken,
    managementGatewayToken: overrides.disableUsers ? undefined : managementGatewayToken,
    chatGatewayToken: overrides.disableUsers ? undefined : chatGatewayToken,
    ...overrides.serverOptions,
  });
  const url = await listen(t, gateway);
  return { url, users, management, chat };
}

function json(res, status, payload) {
  res.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(payload));
}
