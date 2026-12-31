import assert from "node:assert/strict";
import { test } from "node:test";
import { ClientSetupSession } from "../src/client-setup.ts";
import { clientStatuses, readinessLabel, readyClients } from "../src/client-status.ts";

function status(client, source, state = "ready", extra = {}) {
  return { client, source, state, deploymentKey: false, canSaveKey: true, canSignIn: false, ...extra };
}

test("only ready sources in the matching credential scope become chat choices", () => {
  const shared = [
    status("codex", "saved"), status("claude", "environment", "needs_attention"), status("gemini", "account"),
    status("agy", "environment", "ready", { deploymentKey: true, canSaveKey: false }),
  ];
  const account = [
    status("codex", "account"), status("claude", "saved"), status("gemini", ""),
    status("agy", "account", "ready", { canSaveKey: false, canSignIn: true }),
  ];
  assert.deepEqual(readyClients(shared, account), [
    { client: "codex", label: "Codex", credentialSource: "saved" },
    { client: "agy", label: "Antigravity", credentialSource: "environment" },
    { client: "codex", label: "Codex", credentialSource: "account" },
    { client: "agy", label: "Antigravity", credentialSource: "account" },
  ]);
  assert.deepEqual(readyClients(
    [status("agy", "saved", "needs_setup"), status("agy", "account", "ready")],
    [status("agy", "account", "needs_attention"), status("agy", "saved", "ready")],
  ), []);
  assert.deepEqual(readyClients([], []), []);
});

test("status parsing handles mixed listings with agy and rejects invalid status", () => {
  const gemini = status("gemini", "environment", "ready", { deploymentKey: true });
  const agy = status("agy", "account", "needs_setup", { canSaveKey: false, canSignIn: true });
  assert.deepEqual(clientStatuses({ clients: [
    { ...gemini, key: "ignored", instruction: "ignored" },
    { ...agy, token: "ignored", instruction: "ignored" },
  ] }), [gemini, agy]);
  for (const clients of [
    [gemini, gemini],
    [agy, agy],
    [status("unrecognized", "saved")],
    [status("codex", "unknown")],
    [status("agy", "saved", "unknown")],
    [status("codex", "saved", "ready", { canSignIn: "true" })],
    [status("codex", "saved", "ready", { models: "not-an-array" })],
    [status("codex", "saved", "ready", { models: [{ id: "" }] })],
    [null],
  ]) {
    assert.throws(() => clientStatuses({ clients }));
  }

  const codexModels = [{ id: "gpt-6-astra", displayName: "GPT-6-Astra", efforts: ["low", "high"], defaultEffort: "high" }];
  const withModels = status("codex", "account", "ready", { canSignIn: true, models: codexModels });
  assert.deepEqual(clientStatuses({ clients: [withModels] }), [withModels]);
  assert.deepEqual(readyClients([], [withModels]), [
    { client: "codex", label: "Codex", credentialSource: "account", models: codexModels },
  ]);
});

test("readiness labels describe the effective billing method in both scopes", () => {
  assert.equal(readinessLabel(status("gemini", "environment")), "Ready · Deployment API key");
  assert.equal(readinessLabel(status("agy", "environment")), "Ready · Deployment API key");
  assert.equal(readinessLabel(status("agy", "saved", "needs_attention")), "Needs attention · Saved API key");
  assert.equal(readinessLabel(status("agy", "account", "needs_setup")), "Needs setup · Provider account");
  assert.equal(readinessLabel(status("agy", "", "needs_setup")), "Needs setup · No credential method selected");
  assert.equal(readinessLabel(status("claude", "saved", "needs_attention")), "Needs attention · Saved API key");
  assert.equal(readinessLabel(status("codex", "account", "needs_setup")), "Needs setup · Provider account");
  assert.equal(readinessLabel(status("codex", "", "needs_setup")), "Needs setup · No credential method selected");
  assert.equal(readinessLabel(), "Unavailable");
});

test("setup session tracks agy capability changes and 501 responses without promising Google access", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let canSaveKey = false;
  let canSignIn = true;
  let signInStatus = 501;
  let keyStatus = 501;
  globalThis.fetch = async (url, init) => {
    const path = String(url);
    if (path.endsWith("/clients") || path.endsWith("/clients?source=account")) {
      const account = path.includes("source=account");
      return jsonResponse(200, { clients: [{
        client: "agy", source: account ? "account" : "", state: "needs_setup",
        deploymentKey: false, canSaveKey, canSignIn,
      }] });
    }
    if (path.endsWith("/agy/sign-in/start") && init?.method === "POST") return jsonResponse(signInStatus, {});
    if (path.endsWith("/agy/key") && init?.method === "PUT") return jsonResponse(keyStatus, {});
    throw new Error(`Unexpected fetch ${init?.method ?? "GET"} ${path}`);
  };

  let latest;
  const session = new ClientSetupSession({ operator: "op", subscriber: "sub" }, state => { latest = state; });
  t.after(() => session.dispose());
  await session.refresh();
  assert.equal(latest.shared[0].canSaveKey, false);
  assert.equal(latest.shared[0].canSignIn, true);
  await session.native("agy", "start");
  assert.equal(latest.error, "Antigravity account sign-in is unavailable on this deployment.");
  assert.doesNotMatch(latest.error, /Google|API key/i);

  canSaveKey = true;
  await session.refresh();
  assert.equal(latest.shared[0].canSaveKey, true);
  await session.native("agy", "start");
  assert.equal(latest.error, "Antigravity account sign-in is unavailable on this deployment. Set up an API key above.");

  await session.key("agy", "save", "synthetic-key");
  assert.equal(latest.error, "This deployment does not support that setup method. Refresh readiness and try again.");
});

test("resetStep cancels in-flight step requests and stops pending sign-in polling", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let verifySignal;
  const verifyStarted = Promise.withResolvers();
  let polls = 0;
  globalThis.fetch = async (url, init) => {
    const path = String(url);
    if (path.endsWith("/clients") || path.endsWith("/clients?source=account")) {
      return jsonResponse(200, { clients: [
        status("codex", path.includes("source=account") ? "account" : "saved", "needs_setup", { canSignIn: true }),
      ] });
    }
    if (path.endsWith("/codex/sign-in/start")) {
      return jsonResponse(200, { phase: "pending", instruction: "Enter ABCD-1234" });
    }
    if (path.endsWith("/codex/sign-in")) {
      polls += 1;
      return jsonResponse(200, { phase: "pending", instruction: "Enter ABCD-1234" });
    }
    if (path.endsWith("/codex/key/verify")) {
      verifySignal = init?.signal;
      verifyStarted.resolve();
      return new Promise((_, reject) => {
        init?.signal?.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")), { once: true });
      });
    }
    throw new Error(`Unexpected fetch ${init?.method ?? "GET"} ${path}`);
  };

  let latest;
  const session = new ClientSetupSession({ operator: "op", subscriber: "sub" }, state => { latest = state; });
  t.after(() => session.dispose());
  await session.refresh();
  await session.native("codex", "start");
  assert.equal(latest.active?.progress.phase, "pending");

  session.resetStep();
  assert.equal(latest.active, undefined);
  assert.equal(latest.notice, undefined);
  assert.equal(latest.feedbackClient, undefined);

  const pendingVerify = session.key("codex", "verify", "synthetic-key");
  await verifyStarted.promise;
  assert.equal(verifySignal?.aborted, false);
  session.resetStep();
  await pendingVerify;
  assert.equal(verifySignal?.aborted, true);
  assert.equal(latest.working, undefined);
  assert.equal(latest.error, undefined);
  assert.equal(polls, 0);
});

test("ensureSubscriber provisions once, binds in workspace, and keeps 503 distinct from machine offline", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  const calls = [];
  let provisionStatus = 503;
  const issuedToken = "unit-provisioned-token";
  globalThis.fetch = async (url, init) => {
    const path = String(url);
    const headers = new Headers(init?.headers);
    calls.push([init?.method ?? "GET", path, headers.get("x-forge-subscriber-token")]);
    if (path === "/api/setup/v1/subscribers") {
      if (provisionStatus !== 200) return jsonResponse(provisionStatus, { message: "registry down" });
      return jsonResponse(200, { subscriberId: "unit-sub-1", subscriberToken: issuedToken });
    }
    if (path.endsWith("/clients") || path.endsWith("/clients?source=account")) {
      const account = path.includes("source=account");
      return jsonResponse(200, { clients: [
        status("codex", account ? "account" : "saved", "needs_setup", { canSignIn: true }),
      ] });
    }
    throw new Error(`Unexpected fetch ${init?.method ?? "GET"} ${path}`);
  };

  const bound = [];
  let latest;
  const machineId = "a".repeat(32);
  const session = new ClientSetupSession(
    { operator: "op", machineId, bindSubscriber: token => bound.push(token) },
    state => { latest = state; },
  );
  t.after(() => session.dispose());

  await session.refresh();
  assert.equal(calls.some(([, path]) => path.includes("source=account")), false);
  assert.equal(latest.hasSubscriber, false);

  await session.ensureSubscriber("codex");
  assert.equal(latest.error, "Forge subscriber setup is unavailable right now. Try again.");
  assert.equal(latest.shared.length, 1);
  assert.deepEqual(bound, []);
  assert.equal(calls.some(([, path]) => path.includes("source=account")), false);

  provisionStatus = 200;
  await session.ensureSubscriber("codex");
  assert.deepEqual(bound, [issuedToken]);
  assert.equal(latest.hasSubscriber, true);
  assert.equal(latest.subscriberVerified, true);
  assert.equal(latest.provisionedToken, issuedToken);
  assert.equal(latest.error, undefined);

  await session.ensureSubscriber("codex");
  assert.equal(calls.filter(([, path]) => path === "/api/setup/v1/subscribers").length, 2);
  assert.ok(calls.some(([, path, proof]) => path.endsWith("/clients?source=account") && proof === issuedToken));
});

function jsonResponse(statusCode, body) {
  return new Response(JSON.stringify(body), { status: statusCode, headers: { "Content-Type": "application/json" } });
}
