import { readFile } from "node:fs/promises";
import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";

const defaultCookieName = "forge_users_session";
const cookieNamePattern = /^[A-Za-z0-9._-]{1,64}$/;
const userIdPattern = /^[A-Za-z0-9_-]{1,64}$/;
const id = "[A-Za-z0-9_-]{1,64}";
const provider = "(?!\\.\\.?$)[a-z0-9._-]{1,64}";
const maxResolveBytes = 16_384;
const defaultResolveTimeoutMs = 10_000;
const resolvePath = "/v1/sessions:resolve";

const authRoutes = {
  GET: [
    [/^\/api(\/auth\/status)$/, { allowQuery: false, allowRedirect: false }],
    [new RegExp(`^/api(/auth/callback/${provider})$`), { allowQuery: true, allowRedirect: true }],
    [new RegExp(`^(/auth/callback/${provider})$`), { allowQuery: true, allowRedirect: true }],
    [/^\/api(\/auth\/me\/identities)$/, { allowQuery: false, allowRedirect: false }],
    [/^\/api(\/auth\/admin\/users)$/, { allowQuery: false, allowRedirect: false }],
    [new RegExp(`^/api(/auth/admin/users/${id})$`), { allowQuery: false, allowRedirect: false }],
    [new RegExp(`^/api(/auth/admin/users/${id}/(?:sessions|identities))$`), { allowQuery: false, allowRedirect: false }],
    [/^\/api(\/auth\/admin\/(?:invites|allowlist))$/, { allowQuery: false, allowRedirect: false }],
  ],
  POST: [
    [/^\/api(\/auth\/local\/(?:bootstrap|login|register))$/, { allowQuery: false, allowRedirect: false }],
    [new RegExp(`^/api(/auth/login/${provider})$`), { allowQuery: false, allowRedirect: true }],
    [/^\/api(\/auth\/logout)$/, { allowQuery: false, allowRedirect: false }],
    [/^\/api(\/auth\/me\/identities\/unlink)$/, { allowQuery: false, allowRedirect: false }],
    [new RegExp(`^/api(/auth/admin/users/${id}/(?:disable|enable|sessions/revoke|identities/unlink))$`), {
      allowQuery: false, allowRedirect: false,
    }],
    [/^\/api(\/auth\/admin\/(?:invites|allowlist))$/, { allowQuery: false, allowRedirect: false }],
  ],
  PATCH: [
    [new RegExp(`^/api(/auth/admin/users/${id}/role)$`), { allowQuery: false, allowRedirect: false }],
  ],
  DELETE: [
    [new RegExp(`^/api(/auth/admin/(?:sessions|invites|allowlist)/${id})$`), { allowQuery: false, allowRedirect: false }],
  ],
};

/** Create the optional stateless auth gateway backed by forge-users/service. */
export function createAuthGateway(options = {}) {
  const rawURL = options.usersURL?.trim();
  if (!rawURL) return null;

  const usersURL = parseServiceURL(rawURL, "usersURL");
  const cookieName = parseCookieName(options.usersCookieName);
  const resolveTimeoutMs = options.resolveTimeoutMs ?? defaultResolveTimeoutMs;
  const usersToken = secretReader("users", options.usersToken, options.usersTokenFile);
  const serviceTokens = {
    management: secretReader("management gateway", options.managementGatewayToken, options.managementGatewayTokenFile),
    chat: secretReader("chat gateway", options.chatGatewayToken, options.chatGatewayTokenFile),
  };

  return {
    matchRoute(pathname, search, method) {
      return matchAuthRoute(usersURL, pathname, search, method);
    },
    authorize(req, res, service, { adminOnly = false } = {}) {
      return authorizeRequest(req, res, {
        usersURL, cookieName, resolveTimeoutMs, usersToken,
        gatewayToken: serviceTokens[service], adminOnly,
      });
    },
  };
}

/** Match an allowlisted browser auth route and map it to its forge-users target URL. */
export function matchAuthRoute(usersURL, pathname, search, method) {
  const entries = Object.hasOwn(authRoutes, method) ? authRoutes[method] : null;
  if (!entries) return null;
  for (const [pattern, policy] of entries) {
    const match = pattern.exec(pathname);
    if (!match) continue;
    if (search && !policy.allowQuery) return null;
    const query = policy.allowQuery ? search : "";
    return {
      target: new URL(match[1] + query, usersURL),
      allowRedirect: policy.allowRedirect,
    };
  }
  return null;
}

/** Report whether an upstream Location header is safe to relay on an OAuth redirect route. */
export function safeRedirectLocation(location) {
  if (typeof location !== "string" || !location) return false;
  if (/[\x00-\x1f\x7f]/.test(location)) return false;
  if (location.startsWith("/")) return !location.startsWith("//") && !location.includes("\\");
  try {
    const parsed = new URL(location);
    return (parsed.protocol === "http:" || parsed.protocol === "https:") && !parsed.username && !parsed.password;
  } catch {
    return false;
  }
}

/** Extract a single session cookie token from a Cookie header without tolerating duplicates. */
export function extractSessionCookie(cookieHeader, cookieName = defaultCookieName) {
  if (typeof cookieHeader !== "string" || !cookieHeader) return { present: false, valid: false };
  const matches = [];
  for (const part of cookieHeader.split(";")) {
    const separator = part.indexOf("=");
    if (separator < 0) continue;
    const name = part.slice(0, separator).trim();
    if (name !== cookieName) continue;
    matches.push(part.slice(separator + 1).trim());
  }
  if (matches.length === 0) return { present: false, valid: false };
  if (matches.length > 1) return { present: true, valid: false };
  const [token] = matches;
  if (!token || /[\x00-\x20\x7f]/.test(token)) return { present: true, valid: false };
  return { present: true, valid: true, token };
}

function parseServiceURL(raw, label) {
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error(`Invalid ${label}`);
  }
  if ((parsed.protocol !== "http:" && parsed.protocol !== "https:") || parsed.username || parsed.password) {
    throw new Error(`Invalid ${label}`);
  }
  return parsed;
}

function parseCookieName(raw) {
  const name = raw?.trim() || defaultCookieName;
  if (!cookieNamePattern.test(name)) throw new Error("Invalid usersCookieName");
  return name;
}

function secretReader(label, inlineValue, filePath) {
  const value = inlineValue?.trim() || "";
  const path = filePath?.trim() || "";
  if (value && path) throw new Error(`Conflicting ${label} token sources`);
  if (value) return async () => value;
  if (path) {
    return async () => {
      try {
        return (await readFile(path, "utf8")).trim() || undefined;
      } catch {
        return undefined;
      }
    };
  }
  return async () => undefined;
}

async function authorizeRequest(req, res, config) {
  if (req.headers.authorization?.trim()) return { mode: "passthrough" };
  const cookie = extractSessionCookie(req.headers.cookie, config.cookieName);
  if (!cookie.present) return { mode: "passthrough" };
  if (!cookie.valid) return { mode: "reject", status: 401 };

  const serviceToken = await config.usersToken();
  if (!serviceToken) return { mode: "reject", status: 503 };

  const resolved = await resolveSession(config.usersURL, serviceToken, cookie.token, res, config.resolveTimeoutMs);
  if (!resolved.ok) return { mode: "reject", status: resolved.status };

  if (config.adminOnly && resolved.role !== "admin") return { mode: "reject", status: 403 };

  const gatewayToken = await config.gatewayToken();
  if (!gatewayToken) return { mode: "reject", status: 503 };

  return {
    mode: "gateway",
    headers: {
      authorization: `Bearer ${gatewayToken}`,
      "x-forge-user-id": resolved.userId,
      "x-forge-user-role": resolved.role,
    },
  };
}

function resolveSession(usersURL, serviceToken, sessionToken, res, timeoutMs) {
  const target = new URL(resolvePath, usersURL);
  const payload = JSON.stringify({ token: sessionToken });
  const headers = {
    authorization: `Bearer ${serviceToken}`,
    "content-type": "application/json",
    "content-length": String(Buffer.byteLength(payload)),
    accept: "application/json",
  };
  const send = target.protocol === "https:" ? httpsRequest : httpRequest;

  return new Promise(resolve => {
    let settled = false;
    const finish = result => {
      if (settled) return;
      settled = true;
      res.off("close", onClientClose);
      resolve(result);
    };
    const upstream = send(target, { method: "POST", headers, timeout: timeoutMs }, reply => {
      void handleResolveReply(reply).then(finish);
    });
    const onClientClose = () => {
      if (!res.writableFinished) upstream.destroy();
    };
    res.once("close", onClientClose);
    upstream.once("timeout", () => {
      upstream.destroy();
      finish({ ok: false, status: 503 });
    });
    upstream.once("error", () => finish({ ok: false, status: 503 }));
    upstream.end(payload);
  });
}

async function handleResolveReply(reply) {
  const status = reply.statusCode ?? 0;
  if (status === 400 || status === 401) {
    reply.resume();
    return { ok: false, status: 401 };
  }
  if (status >= 300 && status < 400) {
    reply.destroy();
    return { ok: false, status: 502 };
  }
  if (status !== 200) {
    reply.resume();
    return { ok: false, status: 503 };
  }
  return parseResolveBody(reply);
}

async function parseResolveBody(reply) {
  try {
    const parts = [];
    let length = 0;
    for await (const chunk of reply) {
      length += chunk.length;
      if (length > maxResolveBytes) {
        reply.destroy();
        return { ok: false, status: 502 };
      }
      parts.push(chunk);
    }
    const parsed = JSON.parse(Buffer.concat(parts).toString("utf8"));
    const user = parsed?.user;
    const userId = user?.id;
    const role = user?.role;
    if (typeof userId !== "string" || !userIdPattern.test(userId)) return { ok: false, status: 502 };
    if (role !== "admin" && role !== "member") return { ok: false, status: 502 };
    if (user.status !== undefined && user.status !== "active") return { ok: false, status: 401 };
    return { ok: true, userId, role };
  } catch {
    return { ok: false, status: 502 };
  }
}
