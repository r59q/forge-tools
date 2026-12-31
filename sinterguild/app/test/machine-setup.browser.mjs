import assert from "node:assert/strict";
import { test } from "node:test";
import { operatorToken, subscriberToken, target } from "./fixture.mjs";
import { assertPrivate } from "./journey-enrollment.mjs";
import {
  action, assertCopy, assertFocus, chooseMachine, connectSubscriber, delayedResponse, endpoint, openApp, operatorRequest, routePairings,
} from "./machine-setup-fixture.mjs";

const first = "a".repeat(32);
const second = "b".repeat(32);
const code = "fixture-machine-enrollment-code";
const replacement = "fixture-fresh-machine-code";
const deviceUrl = "https://auth.openai.com/codex/device";
const deviceCode = "FIRST-MACHINE";
const device = `Open ${deviceUrl}, sign in to ChatGPT, and enter ${deviceCode} within 15 minutes.`;
const instructions = {
  compose: "services:\n  worker:\n    image: fixture/sinterguild-worker\n",
  commands: "docker compose config\ndocker compose up -d\n",
  prerequisites: ["Install Docker with Compose."],
  sinterGuildUrl: "https://sinterguild.example/",
};

test("operators can copy enrollment instructions, retry an expired pairing and revoke a disconnected worker",
  { timeout: 25_000 }, async t => {
    const { page, urls, diagnostics } = await openApp(t);
    const worker = { machineId: first, name: "Build worker", state: "waiting" };
    const calls = [];
    let created = false;
    let statusFailed = false;
    await routePairings(page, async route => {
      const { method, path, body } = await operatorRequest(route);
      if (method === "GET") {
        if (statusFailed) return route.fulfill({ status: 502, json: { message: code } });
        return route.fulfill({ json: { machines: created ? [worker] : [] } });
      }
      calls.push({ method, path, body });
      if (method === "POST" && path === endpoint) {
        created = true;
        return route.fulfill({ json: enrollment(code) });
      }
      if (method === "POST") {
        worker.state = "waiting";
        return route.fulfill({ json: enrollment(replacement) });
      }
      worker.state = "revoked";
      return route.fulfill({ json: {} });
    });
    await action(page, "Next: Machines").click();
    await page.getByLabel("Machine name").fill(" Build worker ");
    await action(page, "Generate instructions").click();
    await page.getByText("Waiting for machine", { exact: true }).waitFor();
    assert.equal(await action(page, "Open client setup").count(), 0);
    await assertInstructions(page);
    statusFailed = true;
    await page.getByText(/Could not check the machine connection/).waitFor();
    assert.equal(await action(page, "Open client setup").count(), 0);
    worker.state = "expired";
    statusFailed = false;
    await page.getByText("Pairing expired", { exact: true }).waitFor();
    assert.equal(await page.getByLabel("Enrollment code").count(), 0);
    await action(page, "Retry pairing").click();
    await assertCopy(page, "Enrollment code", "Copy enrollment code", replacement);
    await page.getByText("Waiting for machine", { exact: true }).waitFor();
    worker.state = "offline";
    await page.getByText("Connecting", { exact: true }).waitFor();
    assert.equal(await page.getByLabel("Enrollment code").count(), 0);
    worker.state = "connected";
    await page.getByText("Connected", { exact: true }).waitFor();
    worker.state = "offline";
    await page.getByText("Disconnected", { exact: true }).waitFor();
    const revoke = action(page, "Revoke pairing");
    await revoke.press("Enter");
    const dialog = page.getByRole("dialog", { name: "Revoke pairing for Build worker?" });
    await assertFocus(action(dialog, "Cancel"));
    assert.equal(await page.evaluate(() => getComputedStyle(document.body).overflow), "hidden");
    await page.keyboard.press("Escape");
    await assertFocus(revoke);
    assert.ok(calls.every(call => call.method !== "DELETE"));
    await revoke.press("Enter");
    await action(dialog, "Revoke pairing").press("Enter");
    await page.getByText("Pairing revoked", { exact: true }).waitFor();
    await assertFocus(page.getByRole("heading", { name: "Build worker", exact: true }));
    for (const label of ["Open client setup", "Retry pairing", "Revoke pairing"]) {
      assert.equal(await action(page, label).count(), 0);
    }
    assert.equal(await page.getByLabel("Enrollment code").count(), 0);
    assert.deepEqual(calls, [
      { method: "POST", path: endpoint, body: { name: "Build worker" } },
      { method: "POST", path: `${endpoint}/${first}/retry`, body: null },
      { method: "DELETE", path: `${endpoint}/${first}`, body: null },
    ]);
    await assertPrivate(page, [...urls, ...diagnostics], code, replacement, subscriberToken);
  });

test("a status poll superseded by retry cannot show the old pairing as connected", { timeout: 20_000 }, async t => {
  const { page } = await openApp(t);
  const late = Promise.withResolvers();
  const release = Promise.withResolvers();
  t.after(() => release.resolve());
  const worker = { machineId: first, name: "Builder", state: "offline" };
  const connected = { machineId: second, name: "Reviewer", state: "connected" };
  let polls = 0;
  await routePairings(page, async route => {
    const { method } = await operatorRequest(route);
    if (method === "POST") {
      worker.state = "waiting";
      return route.fulfill({ json: { ...enrollment(replacement), instructions: undefined } });
    }
    if (++polls === 2) {
      late.resolve(route.request());
      await release.promise;
      return route.fulfill({ json: { machines: [{ ...worker, state: "connected" }, connected] } }).catch(() => {});
    }
    return route.fulfill({ json: { machines: [worker, connected] } });
  });
  await action(page, "Next: Machines").click();
  const builder = page.getByRole("region", { name: "Builder", exact: true });
  const reviewer = page.getByRole("region", { name: "Reviewer", exact: true });
  await builder.getByText("Disconnected", { exact: true }).waitFor();
  const stalePoll = await late.promise;
  const cancelled = page.waitForEvent("requestfailed", request => request === stalePoll);
  await action(builder, "Retry pairing").click();
  await cancelled;
  release.resolve();
  await builder.getByText("Waiting for machine", { exact: true }).waitFor();
  assert.equal(await action(builder, "Open client setup").count(), 0);
  await assertCopy(page, "Enrollment code", "Copy enrollment code", replacement);
  await page.getByText(/did not supply a Compose file/).waitFor();
  assert.equal(await page.getByLabel("SinterGuild URL").inputValue(), new URL(page.url()).origin);
  await action(reviewer, "Open client setup").click();
  await page.getByRole("heading", { name: "AI providers for Reviewer" }).waitFor();
  await page.getByText(second, { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Enrollment code").count(), 0);
});

test("keyboard pairing at a narrow width clears replaced and locally expired codes", { timeout: 20_000 }, async t => {
  const { page, urls } = await openApp(t);
  await page.setViewportSize({ width: 320, height: 800 });
  await page.clock.install();
  const retry = Promise.withResolvers();
  t.after(() => retry.resolve());
  const nameless = target.sourceId;
  await page.route("**/api/management/v1/connections", route => route.fulfill({ json: { connections: [
    { id: nameless, status: "ok" },
    { id: "local", name: "Local forge", status: "ok" },
    { id: "disabled", status: "error" },
  ] } }));
  await routeKeyboardPairing(page, nameless, retry.promise);
  await action(page, "Next: Machines").click();
  await page.getByRole("status").getByText("No machines have been added.").waitFor();
  const choice = page.getByRole("checkbox", { name: nameless, exact: true });
  await choice.waitFor();
  const name = page.getByLabel("Machine name");
  await name.fill("Keyboard worker");
  await name.press("Tab");
  await assertFocus(choice);
  await page.keyboard.press("Space");
  assert.ok(await choice.isChecked());
  await page.keyboard.press("Tab");
  await assertFocus(page.getByRole("checkbox", { name: "Local forge · local", exact: true }));
  await page.keyboard.press("Tab");
  await assertFocus(action(page, "Generate instructions"));
  await page.keyboard.press("Enter");
  await assertFocus(page.getByRole("heading", { name: "Pair Keyboard worker", exact: true }));
  await assertInstructions(page);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await assertManualCopy(page);

  await action(page, "Retry pairing").press("Enter");
  await page.getByRole("status").getByText("Retrying pairing…").waitFor();
  assert.equal(await page.getByLabel("Enrollment code").count(), 0);
  retry.resolve();
  await assertCopy(page, "Enrollment code", "Copy enrollment code", replacement);
  await page.clock.fastForward(61_000);
  await page.getByRole("alert").getByText(/The enrollment code expired/).waitFor();
  assert.equal(await page.getByLabel("Enrollment code").count(), 0);
  assert.equal(await action(page, "Copy enrollment code").count(), 0);
  await assertPrivate(page, urls, code, replacement);
});

async function routeKeyboardPairing(page, connectionId, retry) {
  const worker = { machineId: first, name: "Keyboard worker", state: "waiting" };
  let created = false;
  await routePairings(page, async route => {
    const { method, path, body } = await operatorRequest(route);
    if (method === "GET") return route.fulfill({ json: { machines: created ? [worker] : [] } });
    if (path === endpoint) {
      assert.deepEqual(body, { name: worker.name, connectionIds: [connectionId] });
      created = true;
      return route.fulfill({ json: enrollment(code) });
    }
    await retry;
    const expiresAt = new Date(Date.now() + 60_000).toISOString();
    return route.fulfill({ json: { ...enrollment(replacement), expiresAt } });
  });
}

async function assertManualCopy(page) {
  await page.evaluate(commands => {
    const write = navigator.clipboard.writeText.bind(navigator.clipboard);
    navigator.clipboard.writeText = value => value === commands
      ? Promise.reject(new Error("Fixture clipboard denial"))
      : write(value);
  }, instructions.commands);
  await action(page, "Copy commands").press("Enter");
  await page.getByRole("status").getByText(/Clipboard unavailable/).waitFor();
  const field = page.getByLabel("Commands");
  assert.ok(await field.evaluate(input => input.readOnly && document.activeElement === input
    && input.selectionStart === 0 && input.selectionEnd === input.value.length));
}

test("client setup scopes keys, readiness and Codex approval to the selected machine", { timeout: 25_000 }, async t => {
  const { page, urls, diagnostics } = await openApp(t, { enableDefault: true });
  const calls = [];
  const delayed = delayedResponse();
  await setupMachineRoutes(page, calls, delayed);
  await chooseMachine(page, "Next: Machines", first);
  await connectSubscriber(page);
  await page.getByText("Account · Needs setup · Provider account").waitFor();
  await action(page, "Set up Codex").click();
  await action(page, "Use API key").click();
  await updateKeys(page);
  await action(page, "Use subscription").click();
  await action(page, "Start provider sign-in").click();
  await page.getByText(device, { exact: true }).waitFor();
  const link = page.getByRole("link", { name: `Open ${deviceUrl}`, exact: true });
  assert.equal(await link.getAttribute("href"), deviceUrl);
  assert.equal(await link.getAttribute("target"), "_blank");
  assert.equal(await link.getAttribute("rel"), "noopener noreferrer");
  assert.equal(await page.getByLabel("One-time code", { exact: true }).inputValue(), deviceCode);
  const poll = await delayed.request.promise;
  const cancelled = page.waitForEvent("requestfailed", request => request === poll);
  await chooseMachine(page, "Back to machines", second);
  await cancelled;
  delayed.release.resolve();
  await page.getByText("Account · Ready · Provider account").waitFor();
  assert.equal(await page.getByText(device, { exact: true }).count(), 0);
  assert.equal(await page.getByText("Account · Needs setup · Provider account").count(), 0);
  await action(page, "Set up Codex").click();
  await action(page, "Use subscription").click();
  await action(page, "Sign out of provider account").click();
  await page.getByRole("status").getByText(/Provider account signed out/).waitFor();
  await page.getByText("Account · Needs setup · Provider account").waitFor();
  assertCalls(calls);
  await assertPrivate(page, [...urls, ...diagnostics], device, subscriberToken);
});

test("switching machines cancels unfinished readiness checks", { timeout: 20_000 }, async t => {
  const { page } = await openApp(t);
  const delayed = delayedResponse();
  await routeConnectedMachines(page);
  await page.route(/\/api\/setup\/v1\/chat-machines\/[ab]+\/clients$/, async route => {
    if (route.request().url().includes(first)) {
      delayed.request.resolve(route.request());
      await delayed.release.promise;
      return route.fulfill({ json: scopedReadiness(first, "") }).catch(() => {});
    }
    return route.fulfill({ json: { clients: [] } });
  });
  await chooseMachine(page, "Next: Machines", first);
  const old = await delayed.request.promise;
  const cancelled = page.waitForEvent("requestfailed", request => request === old);
  await chooseMachine(page, "Back to machines", second);
  await cancelled;
  delayed.release.resolve();
  await action(page, "Refresh readiness").and(page.locator('button[aria-disabled="false"]')).waitFor();
  assert.equal(await page.getByText(/Shared · Needs setup/).count(), 0);
});

test("cancelling provider sign-in or stepping back aborts a pending poll on the selected machine", { timeout: 20_000 }, async t => {
  const { page } = await openApp(t);
  const calls = [];
  const delayed = delayedResponse();
  t.after(() => delayed.release.resolve());
  await setupMachineRoutes(page, calls, delayed);
  await chooseMachine(page, "Next: Machines", first);
  await connectSubscriber(page);
  await action(page, "Set up Codex").click();
  await action(page, "Use subscription").click();
  await action(page, "Start provider sign-in").click();
  const poll = await delayed.request.promise;
  const cancelled = page.waitForEvent("requestfailed", request => request === poll);
  await action(page, "Cancel sign-in").click();
  await cancelled;
  delayed.release.resolve();
  await page.getByRole("status").getByText(/Provider sign-in was cancelled/).waitFor();
  assert.equal(await page.locator(".native-instruction").count(), 0);
  assert.equal(await page.getByLabel("One-time code", { exact: true }).count(), 0);
  assert.deepEqual(calls.find(([, , path]) => path.endsWith("/cancel")), [first, "POST", "/codex/sign-in/cancel", subscriberToken]);

  await action(page, "Retry provider sign-in").click();
  await page.getByText(device, { exact: true }).waitFor();
  await action(page, "Back to AI providers").click();
  await page.getByRole("heading", { name: "Choose an AI provider to configure" }).waitFor();
  assert.equal(await page.locator(".native-instruction").count(), 0);
});

test("paired client setup can recover from denied subscriber access and a disconnected machine", { timeout: 20_000 }, async t => {
  const { page } = await openApp(t, { enableDefault: true });
  await action(page, "3. AI providers").click();
  await connectSubscriber(page);
  await routeConnectedMachines(page);
  let online = true;
  await page.route(`**/api/setup/v1/chat-machines/${first}/clients**`, route => {
    const { search } = new URL(route.request().url());
    if (!online) return route.fulfill({ status: 503 });
    if (search) return route.fulfill({ status: 403 });
    return route.fulfill({ json: scopedReadiness(first, "") });
  });

  await chooseMachine(page, "Back: Machines", first);
  const codex = page.getByRole("region", { name: "Codex", exact: true });
  await page.getByRole("alert").getByText(/Access denied/).waitFor();
  await codex.getByText("Shared · Needs setup · Saved API key").waitFor();
  await action(codex, "Set up Codex").click();
  await page.getByText(/connected Forge subscriber was not accepted/).waitFor();
  assert.ok(await action(page, "Use subscription").isDisabled());

  online = false;
  await action(page, "Refresh readiness").click();
  await page.getByRole("alert").getByText(/The machine is disconnected or unavailable/).waitFor();
  await codex.getByText("Unavailable", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Codex API key").count(), 0);

  online = true;
  await action(page, "Refresh readiness").click();
  await codex.getByText("Shared · Needs setup · Saved API key").waitFor();
  await action(page, "Change operator token").click();
  await action(page, "Back").click();
  await page.getByText(first, { exact: true }).waitFor();
  await codex.getByText("Shared · Needs setup · Saved API key").waitFor();
});

function enrollment(enrollmentCode) {
  return { machineId: first, enrollmentCode, expiresAt: new Date(Date.now() + 600_000).toISOString(), instructions };
}

async function assertInstructions(page) {
  await page.getByText(instructions.prerequisites[0]).waitFor();
  await page.getByText(/single-use code/).waitFor();
  await assertCopy(page, "Compose file", "Copy compose file", instructions.compose);
  await assertCopy(page, "Commands", "Copy commands", instructions.commands);
  await assertCopy(page, "SinterGuild URL", "Copy SinterGuild URL", instructions.sinterGuildUrl);
  await assertCopy(page, "Enrollment code", "Copy enrollment code", code);
}

function routeConnectedMachines(page) {
  return routePairings(page, route => route.fulfill({ json: { machines: [
    { machineId: first, name: "Build worker", state: "connected" },
    { machineId: second, name: "Build worker", state: "connected" },
  ] } }));
}

async function setupMachineRoutes(page, calls, delayed) {
  await routeConnectedMachines(page);
  let secondSignedOut = false;
  await page.route(/\/api\/setup\/v1\/chat-machines\/[ab]+\/clients/, async route => {
    const req = route.request();
    const url = new URL(req.url());
    const [, id, suffix = ""] = /\/chat-machines\/([ab]+)\/clients(.*)/.exec(url.pathname);
    const headers = await req.allHeaders();
    assert.equal(headers.authorization, `Bearer ${operatorToken}`);
    const proof = headers["x-forge-subscriber-token"];
    calls.push([id, req.method(), suffix + url.search, proof]);
    if (!suffix) return route.fulfill({ json: scopedReadiness(id, url.search, secondSignedOut) });
    if (suffix === "/codex/sign-in") {
      delayed.request.resolve(req);
      await delayed.release.promise;
      return route.fulfill({ json: { phase: "pending", instruction: device + " STALE" } }).catch(() => {});
    }
    if (suffix.endsWith("/start")) return route.fulfill({ json: { phase: "pending", instruction: device } });
    if (suffix.endsWith("/cancel")) return route.fulfill({ json: { phase: "cancelled" } });
    if (suffix.endsWith("/sign-out")) {
      secondSignedOut = id === second;
      return route.fulfill({ json: { phase: "cancelled" } });
    }
    return route.fulfill({ json: {} });
  });
}

function scopedReadiness(id, search, secondSignedOut = false) {
  const account = search === "?source=account";
  return { clients: [{
    client: "codex", source: account ? "account" : "saved",
    state: account && id === second && !secondSignedOut ? "ready" : "needs_setup",
    deploymentKey: true, canSaveKey: true, canSignIn: true,
  }] };
}

async function updateKeys(page) {
  const key = page.getByLabel("Codex API key");
  const verify = action(page, "Verify API key");
  await key.fill("fixture-scoped-key");
  await key.press("Tab");
  assert.ok(await verify.evaluate(button => button.matches(":focus-visible") && getComputedStyle(button).outlineWidth === "2px"));
  await page.keyboard.press("Enter");
  await page.getByText(/API key verified/).waitFor();
  assert.ok(await verify.evaluate(button => button === document.activeElement));
  await key.fill("fixture-scoped-key");
  await action(page, "Save or replace API key").click();
  await page.getByText(/API key saved/).waitFor();
  await action(page, "Use deployment API key").click();
  await action(page, "Remove saved API key").click();
}

function assertCalls(calls) {
  for (const expected of [
    [first, "GET", "?source=account", subscriberToken],
    [second, "GET", "?source=account", subscriberToken],
    [first, "POST", "/codex/key/verify", undefined],
    [first, "PUT", "/codex/key", undefined],
    [first, "PUT", "/codex/source", undefined],
    [first, "DELETE", "/codex/key", undefined],
    [first, "POST", "/codex/sign-in/start", subscriberToken],
    [first, "GET", "/codex/sign-in", subscriberToken],
    [second, "POST", "/codex/sign-in/sign-out", subscriberToken],
  ]) {
    assert.ok(calls.some(call => call.every((value, index) => value === expected[index])), JSON.stringify(expected.slice(0, 3)));
  }
}
