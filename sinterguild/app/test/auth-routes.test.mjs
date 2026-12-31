import assert from "node:assert/strict";
import { once } from "node:events";
import { request } from "node:http";
import { text } from "node:stream/consumers";
import { test } from "node:test";
import { createSinterGuild } from "../server.mjs";
import {
  adminCookie,
  operatorToken,
  spoofedHeaders,
  startAuthGateway,
} from "./auth-fixture.mjs";

const allowedRoutes = [
  ["GET", "/api/auth/status", "/auth/status"],
  ["POST", "/api/auth/local/bootstrap", "/auth/local/bootstrap"],
  ["POST", "/api/auth/local/login", "/auth/local/login"],
  ["POST", "/api/auth/local/register", "/auth/local/register"],
  ["GET", "/api/auth/me/identities", "/auth/me/identities"],
  ["POST", "/api/auth/me/identities/unlink", "/auth/me/identities/unlink"],
  ["GET", "/api/auth/admin/users", "/auth/admin/users"],
  ["GET", "/api/auth/admin/users/usr_1", "/auth/admin/users/usr_1"],
  ["PATCH", "/api/auth/admin/users/usr_1/role", "/auth/admin/users/usr_1/role"],
  ["POST", "/api/auth/admin/users/usr_1/disable", "/auth/admin/users/usr_1/disable"],
  ["POST", "/api/auth/admin/users/usr_1/enable", "/auth/admin/users/usr_1/enable"],
  ["GET", "/api/auth/admin/users/usr_1/sessions", "/auth/admin/users/usr_1/sessions"],
  ["POST", "/api/auth/admin/users/usr_1/sessions/revoke", "/auth/admin/users/usr_1/sessions/revoke"],
  ["DELETE", "/api/auth/admin/sessions/ses_1", "/auth/admin/sessions/ses_1"],
  ["GET", "/api/auth/admin/users/usr_1/identities", "/auth/admin/users/usr_1/identities"],
  ["POST", "/api/auth/admin/users/usr_1/identities/unlink", "/auth/admin/users/usr_1/identities/unlink"],
  ["GET", "/api/auth/admin/invites", "/auth/admin/invites"],
  ["POST", "/api/auth/admin/invites", "/auth/admin/invites"],
  ["DELETE", "/api/auth/admin/invites/inv_1", "/auth/admin/invites/inv_1"],
  ["GET", "/api/auth/admin/allowlist", "/auth/admin/allowlist"],
  ["POST", "/api/auth/admin/allowlist", "/auth/admin/allowlist"],
  ["DELETE", "/api/auth/admin/allowlist/alw_1", "/auth/admin/allowlist/alw_1"],
];

const rejectedRoutes = [
  ["GET", "/api/auth"],
  ["GET", "/api/auth/"],
  ["GET", "/api/auth/status/"],
  ["GET", "/api/auth/status?x=1"],
  ["GET", "/api/auth/status?"],
  ["GET", "/api/auth/./status"],
  ["GET", "/api/auth/%73tatus"],
  ["POST", "/api/auth/v1/sessions:resolve"],
  ["POST", "/api/auth/../v1/sessions:resolve"],
  ["GET", "/api/auth/login/github"],
  ["POST", "/api/auth/login/.."],
  ["POST", "/api/auth/login/."],
  ["POST", "/api/auth/login/GitHub"],
  ["POST", "/api/auth/login/github%2Fextra"],
  ["POST", "/api/auth/login/github?bootstrapCode=secret"],
  ["POST", "/api/auth/callback/github"],
  ["GET", "/api/auth/callback/.."],
  ["GET", "/auth/callback/.."],
  ["GET", "/auth/status"],
  ["GET", "/api/auth/logout"],
  ["POST", "/api/auth/logout?"],
  ["GET", "/api/auth/local/login"],
  ["POST", "/api/auth/local/login?password=secret"],
  ["POST", "/api/auth/local/unknown"],
  ["POST", "/api/auth/admin/users/usr_1/role"],
  ["GET", "/api/auth/admin/users/usr%2F1"],
  ["GET", "/api/auth/admin/invites/inv_1"],
  ["GET", "/api/auth/admin/unknown"],
];

test("auth gateway validates options and preserves legacy mode when usersURL is unset", async t => {
  const base = { devHandler: (_req, res) => res.writeHead(404).end(), managementURL: "http://127.0.0.1:1", chatURL: "http://127.0.0.1:2" };
  for (const bad of [
    { usersURL: "file:///etc/passwd" },
    { usersURL: "http://user:pass@127.0.0.1:8100" },
    { usersURL: "http://127.0.0.1:8100", usersCookieName: "bad cookie!" },
    { usersURL: "http://127.0.0.1:8100", usersToken: "a", usersTokenFile: "/tmp/a" },
    { usersURL: "http://127.0.0.1:8100", managementGatewayToken: "a", managementGatewayTokenFile: "/tmp/a" },
    { usersURL: "http://127.0.0.1:8100", chatGatewayToken: "a", chatGatewayTokenFile: "/tmp/a" },
  ]) {
    assert.throws(() => createSinterGuild({ ...base, ...bad }));
  }

  const { url, management } = await startAuthGateway(t, { disableUsers: true });
  for (const path of ["/api/auth/status", "/auth/callback/github?state=s&code=c"]) {
    const reply = await fetch(url + path);
    assert.equal(reply.status, 404, path);
    await reply.body?.cancel();
  }
  const reply = await fetch(url + "/api/management/v1/connections", {
    headers: { Authorization: `Bearer ${operatorToken}`, Cookie: `forge_users_session=${adminCookie}`, ...spoofedHeaders },
  });
  assert.equal(reply.status, 200);
  await reply.json();
  assert.equal(management.requests.length, 1);
  assert.equal(management.requests[0].headers.authorization, `Bearer ${operatorToken}`);
  assert.equal(management.requests[0].headers.cookie, undefined);
  assert.equal(management.requests[0].headers["x-forge-user-id"], undefined);
  assert.equal(management.requests[0].headers["x-forge-user-role"], undefined);
});

test("browser auth routes proxy cookies, Set-Cookie, origin metadata, and OAuth redirects safely", async t => {
  const { url, users, management, chat } = await startAuthGateway(t);
  const common = { Origin: url, "Sec-Fetch-Site": "same-origin", Cookie: `forge_users_session=${adminCookie}`, ...spoofedHeaders };

  const login = await fetch(url + "/api/auth/login/oidc.corp-1", {
    method: "POST",
    headers: { ...common, Authorization: "Bearer should-not-forward", "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ redirectTo: "/" }),
  });
  assert.equal(login.status, 200);
  assert.equal(login.headers.get("cache-control"), "no-store");
  assert.deepEqual(login.headers.getSetCookie(), ["forge_users_session_flow=flow-digest; Path=/auth/callback; HttpOnly; SameSite=Lax"]);
  await login.json();
  const loginReq = users.requests.at(-1);
  assert.equal(loginReq.url, "/auth/login/oidc.corp-1");
  assert.equal(loginReq.headers.cookie, common.Cookie);
  assert.equal(loginReq.headers.host, new URL(url).host);
  assert.equal(loginReq.headers.origin, url);
  assert.equal(loginReq.headers["sec-fetch-site"], "same-origin");
  assert.equal(loginReq.headers.authorization, undefined);
  assert.equal(loginReq.headers["x-forge-user-id"], undefined);

  for (const cbPath of ["/api/auth/callback/github?state=s1&code=c1", "/auth/callback/github?state=s1&code=c1"]) {
    const cb = await fetch(url + cbPath, { redirect: "manual", headers: { Cookie: "forge_users_session_flow=flow-digest" } });
    assert.equal(cb.status, 303, cbPath);
    assert.equal(cb.headers.get("location"), "/?welcome=1");
    assert.equal(cb.headers.get("cache-control"), "no-store");
    assert.equal(cb.headers.getSetCookie().length, 2);
    await cb.body?.cancel();
    assert.equal(users.requests.at(-1).url, "/auth/callback/github?state=s1&code=c1");
  }

  users.setAuthMode("login-redirect");
  const loginRedir = await fetch(url + "/api/auth/login/github", { method: "POST", redirect: "manual", headers: common });
  assert.equal(loginRedir.status, 302);
  assert.equal(loginRedir.headers.get("location"), "https://idp.example.test/authorize?state=s1");
  assert.equal(loginRedir.headers.getSetCookie().length, 1);
  await loginRedir.body?.cancel();

  users.setAuthMode("");
  const localLogin = await fetch(url + "/api/auth/local/login", {
    method: "POST",
    headers: { ...common, Authorization: "Bearer should-not-forward", "Content-Type": "application/json" },
    body: JSON.stringify({ username: "ada", password: "secret-password" }),
  });
  assert.equal(localLogin.status, 200);
  assert.equal(localLogin.headers.get("cache-control"), "no-store");
  assert.deepEqual(localLogin.headers.getSetCookie(), [`forge_users_session=${adminCookie}; Path=/; HttpOnly; SameSite=Lax`]);
  await localLogin.json();
  const localReq = users.requests.at(-1);
  assert.equal(localReq.url, "/auth/local/login");
  assert.equal(localReq.headers.authorization, undefined);
  assert.equal(localReq.headers["x-forge-user-id"], undefined);

  const logout = await fetch(url + "/api/auth/logout", { method: "POST", headers: common });
  assert.equal(logout.status, 204);
  assert.equal(logout.headers.get("cache-control"), "no-store");
  assert.deepEqual(logout.headers.getSetCookie(), ["forge_users_session=; Path=/; Max-Age=0; HttpOnly"]);
  assert.equal(management.requests.length, 0);
  assert.equal(chat.requests.length, 0);
});

test("allowlisted self-service and admin auth routes map cleanly while unknown or non-canonical paths return 404", async t => {
  const { url, users } = await startAuthGateway(t);
  for (const [method, path, upstreamPath] of allowedRoutes) {
    const reply = await fetch(url + path, { method });
    assert.equal(reply.status, 200, `${method} ${path}`);
    assert.equal(reply.headers.get("cache-control"), "no-store");
    assert.equal((await reply.json()).url, upstreamPath);
  }

  const countBefore = users.requests.length;
  for (const [method, path] of rejectedRoutes) {
    const req = request(url, { method, path });
    req.end();
    const [reply] = await once(req, "response");
    assert.equal(reply.statusCode, 404, `${method} ${path}`);
    await text(reply);
  }
  assert.equal(users.requests.length, countBefore);
});

test("auth proxy blocks redirects on non-redirect routes and rejects unsafe redirect locations with 502", async t => {
  const { url, users } = await startAuthGateway(t);
  users.setAuthMode("redirect-status");
  const statusRedir = await fetch(url + "/api/auth/status", { redirect: "manual" });
  assert.equal(statusRedir.status, 502);
  assert.equal(statusRedir.headers.get("location"), null);
  assert.deepEqual(statusRedir.headers.getSetCookie(), []);
  assert.equal(statusRedir.headers.get("cache-control"), "no-store");
  await statusRedir.body?.cancel();

  for (const badLocation of ["", "javascript:alert(1)", "//evil.example/cb", "/\\evil", "data:text/html,x", "http://u:p@example.com"]) {
    users.setAuthMode(`unsafe-location:${badLocation}`);
    const reply = await fetch(url + "/api/auth/callback/github?state=s&code=c", { redirect: "manual" });
    assert.equal(reply.status, 502, `location=${badLocation}`);
    assert.equal(reply.headers.get("location"), null);
    assert.deepEqual(reply.headers.getSetCookie(), []);
    await reply.body?.cancel();
  }
});
