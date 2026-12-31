import assert from "node:assert/strict";
import { test } from "node:test";
import {
  addAllowlistEntry,
  createInvite,
  listUsers,
  updateUserRole,
} from "../src/auth-admin-api.ts";
import {
  AuthError,
  authErrorMessage,
  bootstrapLocalAdmin,
  fetchAuthStatus,
  listMyAuthMethods,
  loginLocal,
  logoutSession,
  registerLocalWithInvite,
  startProviderLogin,
} from "../src/auth-api.ts";
import {
  canAccessAdmin,
  extractAuthErrorCode,
  formatProviderLabels,
  inviteState,
  isLastActiveAdmin,
  resolveStartupRoute,
  unlinkedProviders,
} from "../src/auth-state.ts";
import { chatMachines, chatReadiness, checkedCreate } from "../src/chat-machines.ts";
import { ClientSetupSession } from "../src/client-setup.ts";
import { provisionSubscriber } from "../src/invite-api.ts";
import { MachineAPI } from "../src/machine-api.ts";
import { managementTransport } from "../src/management.ts";
import { SetupAPI } from "../src/setup-api.ts";

const providers = [
  { id: "oidc", kind: "oidc", displayName: "Pocket ID" },
  { id: "github", kind: "github", displayName: "GitHub" },
];
const adminUser = {
  id: "usr_admin1", role: "admin", status: "active",
  displayName: "Ada", login: "ada", email: "ada@example.test", createdAt: "", updatedAt: "",
};
const memberUser = {
  id: "usr_member2", role: "member", status: "active",
  displayName: "Bob", login: "bob", email: "bob@example.test", createdAt: "", updatedAt: "",
};
test("resolveStartupRoute handles legacy fallback, bootstrap, and login routes", () => {
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, false, false), { kind: "legacy-operator" });
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, true, false), { kind: "legacy-workspace" });
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, false, true), { kind: "legacy-workspace" });

  assert.deepEqual(
    resolveStartupRoute(
      { mode: "enabled", authenticated: false, bootstrapRequired: true, bootstrapCodeRequired: true, localAuthEnabled: true, providers },
      false,
      false,
      "invalid_bootstrap_code",
    ),
    {
      kind: "bootstrap",
      providers,
      bootstrapCodeRequired: true,
      localAuthEnabled: true,
      initialError: "The bootstrap code was not accepted. Check the code and try again.",
    },
  );
  assert.deepEqual(
    resolveStartupRoute(
      { mode: "enabled", authenticated: false, bootstrapRequired: true, bootstrapCodeRequired: false, localAuthEnabled: true, providers: [] },
      false,
      false,
    ),
    { kind: "bootstrap", providers: [], bootstrapCodeRequired: false, localAuthEnabled: true, initialError: undefined },
  );
  assert.deepEqual(
    resolveStartupRoute(
      { mode: "enabled", authenticated: false, bootstrapRequired: false, bootstrapCodeRequired: false, localAuthEnabled: true, providers },
      false,
      false,
      "registration_closed",
    ),
    {
      kind: "login",
      providers,
      localAuthEnabled: true,
      initialError: "Registration is closed. Ask an administrator for an invite or allowlist entry.",
    },
  );
  // Untrusted error codes are never reflected.
  assert.deepEqual(
    resolveStartupRoute(
      { mode: "enabled", authenticated: false, bootstrapRequired: false, bootstrapCodeRequired: false, localAuthEnabled: false, providers },
      false,
      false,
      "secret-value",
    ),
    { kind: "login", providers, localAuthEnabled: false, initialError: undefined },
  );
});

test("resolveStartupRoute handles authenticated admin onboarding and member chats", () => {
  const base = {
    mode: "enabled", authenticated: true, bootstrapRequired: false,
    bootstrapCodeRequired: false, localAuthEnabled: true, providers,
  };
  const adminDefault = resolveStartupRoute({ ...base, user: adminUser }, false, false);
  assert.equal(adminDefault.kind, "authenticated");
  assert.equal(adminDefault.checkOnboarding, true);
  assert.equal(adminDefault.session.localAuthEnabled, true);

  const adminBookmarked = resolveStartupRoute({ ...base, localAuthEnabled: false, user: adminUser }, false, true);
  assert.equal(adminBookmarked.kind, "authenticated");
  assert.equal(adminBookmarked.checkOnboarding, false);

  const member = resolveStartupRoute({ ...base, user: memberUser }, false, false);
  assert.equal(member.kind, "authenticated");
  assert.equal(member.checkOnboarding, false);
});

test("role gating, last-admin protection, invite states, provider helpers, and query error parsing", () => {
  assert.equal(canAccessAdmin({ user: adminUser, providers }), true);
  assert.equal(canAccessAdmin({ user: { ...adminUser, status: "disabled" }, providers }), false);
  assert.equal(canAccessAdmin({ user: memberUser, providers }), false);

  assert.equal(isLastActiveAdmin([adminUser, memberUser], adminUser.id), true);
  assert.equal(isLastActiveAdmin([adminUser, memberUser], memberUser.id), false);
  assert.equal(isLastActiveAdmin([adminUser, { ...memberUser, role: "admin" }], adminUser.id), false);

  const now = Date.parse("2026-12-18T12:00:00Z");
  assert.equal(inviteState({ id: "i1", role: "member", note: "", createdBy: "", createdAt: "", expiresAt: "2026-12-19T00:00:00Z" }, now), "active");
  assert.equal(inviteState({ id: "i2", role: "member", note: "", createdBy: "", createdAt: "", expiresAt: "2026-12-17T00:00:00Z" }, now), "expired");
  assert.equal(inviteState({ id: "i3", role: "member", note: "", createdBy: "", createdAt: "", expiresAt: "2026-12-19T00:00:00Z", usedAt: "2026-12-18T01:00:00Z" }, now), "used");
  assert.equal(inviteState({ id: "i4", role: "member", note: "", createdBy: "", createdAt: "", expiresAt: "2026-12-19T00:00:00Z", revokedAt: "2026-12-18T01:00:00Z" }, now), "revoked");

  const linked = [{ id: "id1", userId: adminUser.id, providerId: "oidc", subject: "sub1", issuer: "", displayName: "", login: "", email: "", linkedAt: "" }];
  assert.deepEqual(unlinkedProviders(providers, linked).map(p => p.id), ["github"]);
  assert.equal(formatProviderLabels(linked, providers), "Pocket ID");
  assert.equal(formatProviderLabels(linked, providers, true), "Password, Pocket ID");
  assert.equal(formatProviderLabels([], providers, true), "Password");
  assert.equal(extractAuthErrorCode("?authError=registration_closed"), "registration_closed");
  assert.equal(extractAuthErrorCode("?authError=leaked-secret"), undefined);
});

function mockAuthReply(url, init, callIndex) {
  const routes = {
    "/api/auth/local/bootstrap": () => Response.json({ user: adminUser }, { status: 201 }),
    "/api/auth/local/register": () => Response.json({ user: memberUser }, { status: 201 }),
    "/api/auth/me/identities": () => Response.json({ identities: [], hasLocalPassword: true }),
    "/api/auth/login/github": () => Response.json({ authUrl: "javascript:alert(1)" }),
    "/api/auth/logout": () => new Response(null, { status: 204 }),
    "/api/auth/admin/users": () => Response.json({ users: [adminUser, memberUser] }),
    "/api/auth/admin/users/usr_member2/role": () => Response.json({ user: { ...memberUser, role: "admin" } }),
    "/api/auth/admin/invites": () => Response.json({
      invite: { id: "inv_1", role: "member", note: "team", createdBy: adminUser.id, createdAt: "", expiresAt: "2027-01-01T00:00:00Z" },
      token: "tok_1",
    }, { status: 201 }),
    "/api/auth/admin/allowlist": () => Response.json({
      entry: { id: "alw_1", providerId: "oidc", subject: "sub-2", issuer: "", role: "member", note: "", createdBy: adminUser.id, createdAt: "" },
    }, { status: 201 }),
  };
  if (url === "/api/auth/status") {
    if (callIndex === 1) return new Response("", { status: 404 });
    return Response.json({
      authenticated: true, bootstrapRequired: false, bootstrapCodeRequired: false,
      localAuthEnabled: true, providers, user: adminUser,
    });
  }
  if (url === "/api/auth/local/login") {
    return init.body?.includes("wrong")
      ? Response.json({ error: "invalid_credentials" }, { status: 401 })
      : Response.json({ user: adminUser });
  }
  if (url === "/api/auth/login/oidc") {
    return init.body?.includes("bad")
      ? Response.json({ error: "invalid_bootstrap_code", detail: "bad-secret" }, { status: 403 })
      : Response.json({ authUrl: "https://idp.example.test/auth" });
  }
  return Object.hasOwn(routes, url) ? routes[url]() : new Response("", { status: 404 });
}

test("auth API parses status, local auth, login start, logout, admin actions, and maps safe errors", async t => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    requests.push({ url, method: init.method, credentials: init.credentials, body: init.body });
    return mockAuthReply(url, init, requests.length);
  });

  assert.deepEqual(await fetchAuthStatus(), { mode: "disabled" });
  const enabled = await fetchAuthStatus();
  assert.equal(enabled.mode, "enabled");
  assert.equal(enabled.authenticated, true);
  assert.equal(enabled.bootstrapCodeRequired, false);
  assert.equal(enabled.localAuthEnabled, true);

  assert.equal((await bootstrapLocalAdmin({ username: "ada", password: "strong-password-1" })).role, "admin");
  assert.equal((await loginLocal({ username: "ada", password: "strong-password-1" })).id, adminUser.id);
  await assert.rejects(loginLocal({ username: "ada", password: "wrong-password" }), error =>
    error instanceof AuthError && authErrorMessage(error) === "Invalid username or password.");
  assert.equal((await registerLocalWithInvite({ inviteCode: "tok_1", username: "bob", password: "member-password-1" })).role, "member");
  assert.deepEqual(await listMyAuthMethods(), { identities: [], hasLocalPassword: true });

  await assert.rejects(startProviderLogin("oidc", { bootstrapCode: "bad-secret" }), error =>
    error instanceof AuthError && !authErrorMessage(error).includes("bad-secret")
    && authErrorMessage(error).includes("bootstrap code"));

  assert.equal(await startProviderLogin("oidc", { inviteCode: "inv-1", redirectTo: "/" }), "https://idp.example.test/auth");
  await assert.rejects(startProviderLogin("github"), /Invalid provider redirect URL/);
  await logoutSession();
  assert.equal((await listUsers()).length, 2);
  assert.equal((await updateUserRole("usr_member2", "admin")).role, "admin");
  assert.equal((await createInvite({ role: "member", note: "team" })).token, "tok_1");
  assert.equal((await addAllowlistEntry({ providerId: "oidc", subject: "sub-2", role: "member" })).id, "alw_1");
  assert.ok(requests.every(req => req.credentials === "same-origin"));
});

test("cookie-session transport omits bearer and subscriber headers while preserving bearer mode", async t => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({
      url,
      credentials: init.credentials,
      auth: new Headers(init.headers).get("Authorization"),
      subscriber: new Headers(init.headers).get("X-Forge-Subscriber-Token"),
    });
    if (url.includes("/chat-machines")) return Response.json({ machines: [] });
    if (url.includes("/clients?source=account")) {
      return Response.json({ clients: [{ client: "codex", source: "account", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: true }] });
    }
    if (url.includes("/clients")) {
      return Response.json({ clients: [{ client: "codex", source: "environment", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: true }] });
    }
    if (url.includes("/sign-in/start")) return Response.json({ phase: "pending", instruction: "Use code 1234" });
    if (url.includes("/machines")) return Response.json({ machines: [] });
    if (url.includes("/subscribers")) return Response.json({ subscriberId: "sub1", subscriberToken: "tok1" });
    return Response.json({ connections: [] });
  });

  const controller = new AbortController();
  await managementTransport(undefined, controller.signal)("/v1/connections");
  await chatMachines(undefined, controller.signal);
  await new MachineAPI(undefined, controller.signal).list(controller.signal);
  await provisionSubscriber(undefined, controller.signal);
  const readiness = await chatReadiness(undefined, "default", controller.signal);
  assert.equal(readiness.clients.some(c => c.client === "codex" && c.credentialSource === "account"), true);

  const create = checkedCreate({ create: async spec => ({ id: "a1", ...spec }) }, undefined, undefined, []);
  await create({ client: "codex", credentialSource: "account", machineId: "default" }, controller.signal);

  let latest;
  const setupSession = new ClientSetupSession({ sessionUserId: adminUser.id }, state => { latest = state; });
  await setupSession.refresh();
  await setupSession.ensureSubscriber("codex");
  await setupSession.native("codex", "start");
  setupSession.dispose();
  assert.equal(latest.subscriberVerified, true);
  assert.equal(latest.provisionedToken, undefined);

  assert.ok(calls.every(call => call.credentials === "same-origin" && call.auth === null && call.subscriber === null));
  assert.equal(calls.filter(call => call.url.includes("/subscribers")).length, 1, "ClientSetupSession never provisions a subscriber token");

  calls.length = 0;
  await new SetupAPI("op-bearer", controller.signal).listing("sub-bearer", controller.signal);
  assert.equal(calls[0].credentials, "omit");
  assert.equal(calls[0].auth, "Bearer op-bearer");
  assert.equal(calls[0].subscriber, "sub-bearer");
});
