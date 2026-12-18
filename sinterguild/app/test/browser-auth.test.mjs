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
  fetchAuthStatus,
  logoutSession,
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
const repo = { sourceId: "work", path: "org/repo" };

test("resolveStartupRoute handles legacy fallback, bootstrap, login, admin onboarding, and member chats", () => {
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, [], false), { kind: "legacy-operator" });
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, [repo], false), { kind: "legacy-workspace", repositories: [repo] });
  assert.deepEqual(resolveStartupRoute({ mode: "disabled" }, [], true), { kind: "legacy-workspace", repositories: [] });

  assert.deepEqual(
    resolveStartupRoute({ mode: "enabled", authenticated: false, bootstrapRequired: true, providers }, [], false, "invalid_bootstrap_code"),
    { kind: "bootstrap", providers, initialError: "The bootstrap code was not accepted. Check the code and try again." },
  );
  assert.deepEqual(
    resolveStartupRoute({ mode: "enabled", authenticated: false, bootstrapRequired: false, providers }, [], false, "registration_closed"),
    { kind: "login", providers, initialError: "Registration is closed. Ask an administrator for an invite or allowlist entry." },
  );
  // Untrusted error codes are never reflected.
  assert.deepEqual(
    resolveStartupRoute({ mode: "enabled", authenticated: false, bootstrapRequired: false, providers }, [], false, "secret-value"),
    { kind: "login", providers, initialError: undefined },
  );

  const adminFirst = resolveStartupRoute(
    { mode: "enabled", authenticated: true, bootstrapRequired: false, providers, user: adminUser }, [], false,
  );
  assert.equal(adminFirst.kind, "authenticated");
  assert.equal(adminFirst.needsOnboarding, true);

  const adminReturning = resolveStartupRoute(
    { mode: "enabled", authenticated: true, bootstrapRequired: false, providers, user: adminUser }, [repo], false,
  );
  assert.equal(adminReturning.kind, "authenticated");
  assert.equal(adminReturning.needsOnboarding, false);

  const member = resolveStartupRoute(
    { mode: "enabled", authenticated: true, bootstrapRequired: false, providers, user: memberUser }, [], false,
  );
  assert.equal(member.kind, "authenticated");
  assert.equal(member.needsOnboarding, false);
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
  assert.equal(extractAuthErrorCode("?authError=registration_closed"), "registration_closed");
  assert.equal(extractAuthErrorCode("?authError=leaked-secret"), undefined);
});

test("auth API parses status, login start, logout, admin actions, and maps safe errors", async t => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    requests.push({ url, method: init.method, credentials: init.credentials, body: init.body });
    if (url === "/api/auth/status" && requests.length === 1) return new Response("", { status: 404 });
    if (url === "/api/auth/status") return Response.json({ authenticated: true, bootstrapRequired: false, providers, user: adminUser });
    if (url === "/api/auth/login/oidc" && init.body?.includes("bad")) {
      return Response.json({ error: "invalid_bootstrap_code", detail: "bad-secret" }, { status: 403 });
    }
    if (url === "/api/auth/login/oidc") return Response.json({ authUrl: "https://idp.example.test/auth" });
    if (url === "/api/auth/login/github") return Response.json({ authUrl: "javascript:alert(1)" });
    if (url === "/api/auth/logout") return new Response(null, { status: 204 });
    if (url === "/api/auth/admin/users") return Response.json({ users: [adminUser, memberUser] });
    if (url === "/api/auth/admin/users/usr_member2/role") return Response.json({ user: { ...memberUser, role: "admin" } });
    if (url === "/api/auth/admin/invites") {
      return Response.json({ invite: { id: "inv_1", role: "member", note: "team", createdBy: adminUser.id, createdAt: "", expiresAt: "2027-01-01T00:00:00Z" }, token: "tok_1" }, { status: 201 });
    }
    if (url === "/api/auth/admin/allowlist") {
      return Response.json({ entry: { id: "alw_1", providerId: "oidc", subject: "sub-2", issuer: "", role: "member", note: "", createdBy: adminUser.id, createdAt: "" } }, { status: 201 });
    }
    return new Response("", { status: 404 });
  });

  assert.deepEqual(await fetchAuthStatus(), { mode: "disabled" });
  const enabled = await fetchAuthStatus();
  assert.equal(enabled.mode, "enabled");
  assert.equal(enabled.authenticated, true);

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
