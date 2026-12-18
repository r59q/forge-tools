import { createServer } from "node:http";
import { text } from "node:stream/consumers";
import { chatFixture, send, serve, startFixture } from "./fixture.mjs";

export const bootstrapCode = "fixture-bootstrap-code-secret";
export const usersServiceToken = "fixture-users-service-token";
export const managementGatewayToken = "fixture-management-gateway-token";
export const chatGatewayToken = "fixture-chat-gateway-token";

const defaultProviders = [
  { id: "oidc", kind: "oidc", displayName: "OIDC" },
  { id: "github", kind: "github", displayName: "GitHub" },
];

/** Start a full SinterGuild gateway with fake forge-users and fake OIDC/GitHub IdP redirects. */
export async function startAuthBrowserFixture(t) {
  const state = createAuthState();
  const idp = createIdpServer(state);
  const idpURL = await serve(t, idp.server);
  state.idpURL = idpURL;

  const users = createUsersService(state);
  const usersURL = await serve(t, users.server);
  const chat = chatFixture(chatGatewayToken);
  const started = await startFixture(t, chat, undefined, {
    usersURL,
    usersToken: usersServiceToken,
    managementGatewayToken,
    chatGatewayToken,
  });
  state.appURL = started.url;
  return { ...started, users: state, idp };
}

function createAuthState() {
  return {
    appURL: "",
    idpURL: "",
    providers: defaultProviders,
    bootstrapClaimed: false,
    users: new Map(),
    identities: new Map(),
    sessions: new Map(),
    invites: new Map(),
    allowlist: new Map(),
    flows: new Map(),
    nextPersona: {
      providerId: "oidc",
      subject: "oidc-admin-1",
      displayName: "Ada Admin",
      login: "ada",
      email: "ada@example.test",
    },
    seq: 0,
    setPersona(persona) {
      this.nextPersona = persona;
    },
  };
}

function createIdpServer(state) {
  const server = createServer((req, res) => {
    const parsed = new URL(req.url, "http://127.0.0.1");
    if (parsed.pathname !== "/authorize") return send(res, 404, {});
    const provider = parsed.searchParams.get("provider");
    const flowState = parsed.searchParams.get("state");
    const callback = `${state.appURL}/auth/callback/${encodeURIComponent(provider)}?state=${encodeURIComponent(flowState)}&code=code-${flowState}`;
    res.writeHead(302, { Location: callback }).end();
  });
  return { server };
}

function createUsersService(state) {
  const server = createServer(async (req, res) => {
    const body = await text(req);
    const parsed = new URL(req.url, "http://127.0.0.1");
    if (parsed.pathname === "/v1/sessions:resolve" && req.method === "POST") {
      return handleResolve(state, req, res, body);
    }
    if (parsed.pathname === "/auth/status" && req.method === "GET") {
      return handleStatus(state, req, res);
    }
    if (parsed.pathname.startsWith("/auth/login/") && req.method === "POST") {
      return handleLoginStart(state, req, res, parsed.pathname.slice("/auth/login/".length), body);
    }
    if (parsed.pathname.startsWith("/auth/callback/") && req.method === "GET") {
      return handleCallback(state, req, res, parsed.pathname.slice("/auth/callback/".length), parsed.searchParams);
    }
    if (parsed.pathname === "/auth/logout" && req.method === "POST") {
      return handleLogout(state, req, res);
    }
    if (parsed.pathname.startsWith("/auth/me/")) {
      return handleSelfService(state, req, res, parsed.pathname, body);
    }
    if (parsed.pathname.startsWith("/auth/admin/")) {
      return handleAdmin(state, req, res, parsed.pathname, body);
    }
    return send(res, 404, { error: "not_found" });
  });
  return { server };
}

function handleResolve(state, req, res, body) {
  if (req.headers.authorization !== `Bearer ${usersServiceToken}`) return send(res, 401, { error: "unauthenticated" });
  const { token } = JSON.parse(body || "{}");
  const entry = lookupActiveSession(state, token);
  if (!entry) return send(res, 401, { error: "unauthenticated" });
  return send(res, 200, { user: entry.user, session: entry.session });
}

function handleStatus(state, req, res) {
  const verified = sessionFromCookie(state, req);
  return send(res, 200, {
    authenticated: Boolean(verified),
    bootstrapRequired: !state.bootstrapClaimed,
    providers: state.providers,
    ...(verified ? { user: verified.user } : {}),
  });
}

function handleLoginStart(state, req, res, providerId, rawBody) {
  const body = rawBody ? JSON.parse(rawBody) : {};
  if (!state.providers.some(provider => provider.id === providerId)) return send(res, 404, { error: "not_found" });
  if (body.bootstrapCode) {
    if (state.bootstrapClaimed) return send(res, 403, { error: "bootstrap_closed" });
    if (body.bootstrapCode !== bootstrapCode) return send(res, 403, { error: "invalid_bootstrap_code" });
  }
  if (body.inviteCode && !findUsableInvite(state, body.inviteCode)) {
    return send(res, 403, { error: "invalid_invite" });
  }
  let targetUserId;
  if (body.link) {
    const verified = sessionFromCookie(state, req);
    if (!verified) return send(res, 401, { error: "unauthenticated" });
    targetUserId = verified.user.id;
  }
  const flowId = `flow_${++state.seq}`;
  state.flows.set(flowId, {
    providerId,
    bootstrapCode: body.bootstrapCode,
    inviteCode: body.inviteCode,
    link: Boolean(body.link),
    targetUserId,
    redirectTo: body.redirectTo || "/",
  });
  res.setHeader("Set-Cookie", [`forge_users_session_flow=${flowId}; Path=/auth/callback; HttpOnly; SameSite=Lax`]);
  const authUrl = `${state.idpURL}/authorize?provider=${encodeURIComponent(providerId)}&state=${encodeURIComponent(flowId)}`;
  return send(res, 200, { authUrl, expiresAt: "2027-01-01T00:00:00Z" });
}

function handleCallback(state, req, res, providerId, params) {
  const flowId = params.get("state");
  const flow = flowId ? state.flows.get(flowId) : undefined;
  state.flows.delete(flowId);
  if (!flow || flow.providerId !== providerId || readCookie(req, "forge_users_session_flow") !== flowId) {
    return redirectWithError(state, res, "invalid_flow_cookie");
  }
  const persona = { ...state.nextPersona, providerId };
  const result = completeFlow(state, flow, persona);
  if (result.error) return redirectWithError(state, res, result.error);
  const cookies = ["forge_users_session_flow=; Path=/auth/callback; Max-Age=0; HttpOnly"];
  if (result.token) cookies.push(`forge_users_session=${result.token}; Path=/; HttpOnly; SameSite=Lax`);
  res.setHeader("Set-Cookie", cookies);
  res.writeHead(303, { Location: `${state.appURL}${flow.redirectTo}` }).end();
}

function completeFlow(state, flow, persona) {
  if (flow.link) {
    const user = state.users.get(flow.targetUserId);
    if (!user || user.status !== "active") return { error: "user_disabled" };
    if (findIdentity(state, persona.providerId, persona.subject)) return { error: "conflict" };
    addIdentity(state, user.id, persona);
    return {};
  }
  if (flow.bootstrapCode) {
    if (state.bootstrapClaimed) return { error: "bootstrap_closed" };
    const user = createUser(state, persona, "admin");
    state.bootstrapClaimed = true;
    return { token: issueSession(state, user.id) };
  }
  if (flow.inviteCode) {
    const invite = findUsableInvite(state, flow.inviteCode);
    if (!invite) return { error: "invalid_invite" };
    const user = createUser(state, persona, invite.role);
    invite.usedAt = nowISO();
    invite.usedByUserId = user.id;
    return { token: issueSession(state, user.id) };
  }
  return completeLogin(state, persona);
}

function completeLogin(state, persona) {
  const existing = findIdentity(state, persona.providerId, persona.subject);
  if (existing) {
    const user = state.users.get(existing.userId);
    if (!user || user.status !== "active") return { error: "user_disabled" };
    return { token: issueSession(state, user.id) };
  }
  const allowed = [...state.allowlist.values()].find(
    entry => entry.providerId === persona.providerId && entry.subject === persona.subject,
  );
  if (!allowed) return { error: "registration_closed" };
  const user = createUser(state, persona, allowed.role);
  return { token: issueSession(state, user.id) };
}

function handleLogout(state, req, res) {
  const token = readCookie(req, "forge_users_session");
  if (token) {
    const session = state.sessions.get(token);
    if (session) session.revokedAt = nowISO();
  }
  res.setHeader("Set-Cookie", ["forge_users_session=; Path=/; Max-Age=0; HttpOnly"]);
  res.writeHead(204).end();
}

function handleSelfService(state, req, res, path, rawBody) {
  const verified = sessionFromCookie(state, req);
  if (!verified) return send(res, 401, { error: "unauthenticated" });
  if (path === "/auth/me/identities" && req.method === "GET") {
    return send(res, 200, { identities: userIdentities(state, verified.user.id) });
  }
  if (path === "/auth/me/identities/unlink" && req.method === "POST") {
    const { providerId, subject } = JSON.parse(rawBody || "{}");
    const list = userIdentities(state, verified.user.id);
    if (list.length <= 1) return send(res, 409, { error: "last_identity" });
    const match = list.find(item => item.providerId === providerId && item.subject === subject);
    if (!match) return send(res, 404, { error: "not_found" });
    state.identities.delete(match.id);
    return res.writeHead(204).end();
  }
  return send(res, 404, { error: "not_found" });
}

function handleAdmin(state, req, res, path, rawBody) {
  const verified = sessionFromCookie(state, req);
  if (!verified) return send(res, 401, { error: "unauthenticated" });
  if (verified.user.role !== "admin") return send(res, 403, { error: "admin_required" });
  const rest = path.slice("/auth/admin/".length);
  if (rest === "users" && req.method === "GET") return send(res, 200, { users: [...state.users.values()] });
  if (rest.startsWith("users/")) return handleAdminUser(state, req, res, rest.slice("users/".length), rawBody);
  if (rest.startsWith("invites")) return handleAdminInvites(state, req, res, rest, rawBody, verified.user.id);
  if (rest.startsWith("allowlist")) return handleAdminAllowlist(state, req, res, rest, rawBody, verified.user.id);
  if (rest.startsWith("sessions/") && req.method === "DELETE") {
    const sessionId = rest.slice("sessions/".length);
    for (const session of state.sessions.values()) {
      if (session.id === sessionId) session.revokedAt = nowISO();
    }
    return res.writeHead(204).end();
  }
  return send(res, 404, { error: "not_found" });
}

function handleAdminUser(state, req, res, rest, rawBody) {
  const [userId, action, sub] = rest.split("/");
  const user = state.users.get(userId);
  if (!user) return send(res, 404, { error: "not_found" });
  if (action === "identities" && req.method === "GET") return send(res, 200, { identities: userIdentities(state, userId) });
  if (action === "sessions") return handleAdminUserSessions(state, req, res, userId, sub);
  return handleAdminUserMutation(state, req, res, user, action, rawBody);
}

function handleAdminUserSessions(state, req, res, userId, sub) {
  if (!sub && req.method === "GET") {
    return send(res, 200, { sessions: [...state.sessions.values()].filter(item => item.userId === userId) });
  }
  if (sub === "revoke" && req.method === "POST") {
    return send(res, 200, { revokedCount: revokeActiveSessions(state, userId) });
  }
  return send(res, 404, { error: "not_found" });
}

function handleAdminUserMutation(state, req, res, user, action, rawBody) {
  if (action === "role" && req.method === "PATCH") {
    const { role } = JSON.parse(rawBody || "{}");
    if (user.role === "admin" && role === "member" && activeAdminCount(state) <= 1) return send(res, 409, { error: "last_admin" });
    user.role = role;
    return send(res, 200, { user });
  }
  if (action === "disable" && req.method === "POST") {
    if (user.role === "admin" && activeAdminCount(state) <= 1) return send(res, 409, { error: "last_admin" });
    user.status = "disabled";
    revokeActiveSessions(state, user.id);
    return send(res, 200, { user });
  }
  if (action === "enable" && req.method === "POST") {
    user.status = "active";
    return send(res, 200, { user });
  }
  return send(res, 404, { error: "not_found" });
}

function revokeActiveSessions(state, userId) {
  let revokedCount = 0;
  for (const session of state.sessions.values()) {
    if (session.userId === userId && !session.revokedAt) {
      session.revokedAt = nowISO();
      revokedCount += 1;
    }
  }
  return revokedCount;
}

function handleAdminInvites(state, req, res, rest, rawBody, createdBy) {
  if (rest === "invites" && req.method === "GET") {
    return send(res, 200, { invites: [...state.invites.values()].map(({ token: _ignored, ...invite }) => invite) });
  }
  if (rest === "invites" && req.method === "POST") {
    const body = JSON.parse(rawBody || "{}");
    const id = `inv_${++state.seq}`;
    const token = `invite-secret-${id}`;
    const invite = {
      id, role: body.role || "member", note: body.note || "", createdBy,
      createdAt: nowISO(), expiresAt: "2027-01-01T00:00:00Z",
    };
    state.invites.set(id, { ...invite, token });
    return send(res, 201, { invite, token });
  }
  if (rest.startsWith("invites/") && req.method === "DELETE") {
    const invite = state.invites.get(rest.slice("invites/".length));
    if (!invite) return send(res, 404, { error: "not_found" });
    invite.revokedAt = nowISO();
    return res.writeHead(204).end();
  }
  return send(res, 404, { error: "not_found" });
}

function handleAdminAllowlist(state, req, res, rest, rawBody, createdBy) {
  if (rest === "allowlist" && req.method === "GET") return send(res, 200, { entries: [...state.allowlist.values()] });
  if (rest === "allowlist" && req.method === "POST") {
    const body = JSON.parse(rawBody || "{}");
    const id = `alw_${++state.seq}`;
    const entry = {
      id, providerId: body.providerId, subject: body.subject, issuer: body.issuer || "",
      role: body.role || "member", note: body.note || "", createdBy, createdAt: nowISO(),
    };
    state.allowlist.set(id, entry);
    return send(res, 201, { entry });
  }
  if (rest.startsWith("allowlist/") && req.method === "DELETE") {
    state.allowlist.delete(rest.slice("allowlist/".length));
    return res.writeHead(204).end();
  }
  return send(res, 404, { error: "not_found" });
}

function createUser(state, persona, role) {
  const id = `usr_${++state.seq}`;
  const now = nowISO();
  const user = {
    id, role, status: "active", displayName: persona.displayName, login: persona.login,
    email: persona.email, createdAt: now, updatedAt: now,
  };
  state.users.set(id, user);
  addIdentity(state, id, persona);
  return user;
}

function addIdentity(state, userId, persona) {
  const id = `idn_${++state.seq}`;
  state.identities.set(id, {
    id, userId, providerId: persona.providerId, subject: persona.subject, issuer: "",
    displayName: persona.displayName, login: persona.login, email: persona.email, linkedAt: nowISO(),
  });
}

function issueSession(state, userId) {
  const id = `ses_${++state.seq}`;
  const token = `session-secret-${id}`;
  state.sessions.set(token, { id, userId, createdAt: nowISO(), expiresAt: "2027-01-01T00:00:00Z" });
  return token;
}

function lookupActiveSession(state, token) {
  const session = state.sessions.get(token);
  if (!session || session.revokedAt) return undefined;
  const user = state.users.get(session.userId);
  if (!user || user.status !== "active") return undefined;
  return { user, session };
}

function sessionFromCookie(state, req) {
  const token = readCookie(req, "forge_users_session");
  return token ? lookupActiveSession(state, token) : undefined;
}

function findIdentity(state, providerId, subject) {
  return [...state.identities.values()].find(item => item.providerId === providerId && item.subject === subject);
}

function userIdentities(state, userId) {
  return [...state.identities.values()].filter(item => item.userId === userId);
}

function findUsableInvite(state, token) {
  return [...state.invites.values()].find(invite => invite.token === token && !invite.usedAt && !invite.revokedAt);
}

function activeAdminCount(state) {
  return [...state.users.values()].filter(user => user.role === "admin" && user.status === "active").length;
}

function redirectWithError(state, res, code) {
  res.setHeader("Set-Cookie", ["forge_users_session_flow=; Path=/auth/callback; Max-Age=0; HttpOnly"]);
  res.writeHead(303, { Location: `${state.appURL}/?authError=${encodeURIComponent(code)}` }).end();
}

function readCookie(req, name) {
  const header = req.headers.cookie || "";
  for (const part of header.split(";")) {
    const idx = part.indexOf("=");
    if (idx > 0 && part.slice(0, idx).trim() === name) return part.slice(idx + 1).trim();
  }
  return undefined;
}

function nowISO() {
  return "2026-12-18T12:00:00Z";
}
