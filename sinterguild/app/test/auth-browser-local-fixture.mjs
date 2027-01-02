import { send } from "./fixture.mjs";

const usernamePattern = /^[a-z0-9][a-z0-9._-]{0,63}$/;

/** Handle /auth/local/{bootstrap,login,register} routes for the browser auth test fixture. */
export function handleLocalAuth(state, req, res, path, rawBody, helpers) {
  if (req.method !== "POST") return send(res, 404, { error: "not_found" });
  const body = JSON.parse(rawBody || "{}");
  if (path === "/auth/local/bootstrap") return handleLocalBootstrap(state, res, body, helpers);
  if (path === "/auth/local/login") return handleLocalLogin(state, res, body, helpers);
  if (path === "/auth/local/register") return handleLocalRegister(state, res, body, helpers);
  return send(res, 404, { error: "not_found" });
}

/** Report whether userId holds local password credentials in the test fixture. */
export function userHasLocalPassword(state, userId) {
  return [...state.localCredentials.values()].some(cred => cred.userId === userId);
}

/** Handle admin invite and allowlist endpoints for the browser auth test fixture. */
export function handleAdminAccess(state, req, res, rest, rawBody, createdBy, nowISO) {
  if (rest.startsWith("invites")) return handleAdminInvites(state, req, res, rest, rawBody, createdBy, nowISO);
  if (rest.startsWith("allowlist")) return handleAdminAllowlist(state, req, res, rest, rawBody, createdBy, nowISO);
  return send(res, 404, { error: "not_found" });
}

function handleLocalBootstrap(state, res, body, helpers) {
  const username = String(body.username || "").trim().toLowerCase();
  const password = String(body.password || "");
  if (!usernamePattern.test(username) || password.length < 8) {
    return send(res, 400, { error: "invalid_request" });
  }
  if (state.bootstrapClaimed) return send(res, 403, { error: "bootstrap_closed" });
  if (state.bootstrapCodeRequired && body.bootstrapCode !== helpers.bootstrapCode) {
    return send(res, 403, { error: "invalid_bootstrap_code" });
  }
  const user = createLocalUser(state, {
    username,
    displayName: String(body.displayName || "").trim(),
    email: String(body.email || "").trim(),
    password,
    role: "admin",
  }, helpers.nowISO);
  state.bootstrapClaimed = true;
  const token = helpers.issueSession(state, user.id);
  res.setHeader("Set-Cookie", [`forge_users_session=${token}; Path=/; HttpOnly; SameSite=Lax`]);
  return send(res, 201, { user });
}

function handleLocalLogin(state, res, body, helpers) {
  if (!state.bootstrapClaimed && state.users.size === 0) {
    return send(res, 403, { error: "bootstrap_required" });
  }
  const username = String(body.username || "").trim().toLowerCase();
  const password = String(body.password || "");
  const cred = state.localCredentials.get(username);
  if (!cred || cred.password !== password) {
    return send(res, 401, { error: "invalid_credentials" });
  }
  const user = state.users.get(cred.userId);
  if (!user || user.status !== "active") {
    return send(res, 403, { error: "user_disabled" });
  }
  const token = helpers.issueSession(state, user.id);
  res.setHeader("Set-Cookie", [`forge_users_session=${token}; Path=/; HttpOnly; SameSite=Lax`]);
  return send(res, 200, { user });
}

function handleLocalRegister(state, res, body, helpers) {
  const invite = helpers.findUsableInvite(state, body.inviteCode);
  if (!invite) return send(res, 403, { error: "invalid_invite" });
  const username = String(body.username || "").trim().toLowerCase();
  const password = String(body.password || "");
  if (!usernamePattern.test(username) || password.length < 8) {
    return send(res, 400, { error: "invalid_request" });
  }
  if (state.localCredentials.has(username)) return send(res, 409, { error: "conflict" });
  const user = createLocalUser(state, {
    username,
    displayName: String(body.displayName || "").trim(),
    email: String(body.email || "").trim(),
    password,
    role: invite.role,
  }, helpers.nowISO);
  invite.usedAt = helpers.nowISO();
  invite.usedByUserId = user.id;
  const token = helpers.issueSession(state, user.id);
  res.setHeader("Set-Cookie", [`forge_users_session=${token}; Path=/; HttpOnly; SameSite=Lax`]);
  return send(res, 201, { user });
}

function createLocalUser(state, { username, displayName, email, password, role }, nowISO) {
  const id = `usr_${++state.seq}`;
  const now = nowISO();
  const user = { id, role, status: "active", displayName, login: username, email, createdAt: now, updatedAt: now };
  state.users.set(id, user);
  state.localCredentials.set(username, { userId: id, password });
  return user;
}

function handleAdminInvites(state, req, res, rest, rawBody, createdBy, nowISO) {
  if (rest === "invites" && req.method === "GET") {
    return send(res, 200, { invites: [...state.invites.values()].map(({ token: _ignored, ...invite }) => invite) });
  }
  if (rest === "invites" && req.method === "POST") {
    const body = JSON.parse(rawBody || "{}");
    const id = `inv_${++state.seq}`;
    const token = `invite-secret-${id}`;
    const invite = {
      id, role: body.role || "member", note: body.note || "", createdBy,
      createdAt: nowISO(), expiresAt: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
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

function handleAdminAllowlist(state, req, res, rest, rawBody, createdBy, nowISO) {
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
