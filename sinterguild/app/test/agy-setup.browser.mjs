import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { repositorySelectionKey } from "../../connection/src/repository-selection.ts";
import { chatToken, operatorToken, startFixture, subscriberToken, target } from "./fixture.mjs";
import { action, connectSubscriber, openApp, routePairings } from "./machine-setup-fixture.mjs";

const first = "a".repeat(32);
const second = "b".repeat(32);
const agyInstruction = "Approve synthetic Antigravity sign-in AGY-CODE.";

test("Antigravity setup follows reported capabilities, access states and transitions", { timeout: 25_000 }, async t => {
  const { page } = await openApp(t);
  const state = { shared: undefined, account: undefined, phase: "cancelled" };
  await routeAgySetup(page, state);
  await openMachineSetup(page, first);

  const agy = page.getByRole("region", { name: "Antigravity", exact: true });
  await agy.getByText("Unavailable", { exact: true }).waitFor();
  assert.equal(await action(agy, "Set up Antigravity").count(), 0);
  assert.equal(await page.getByLabel("Antigravity API key").count(), 0);
  assert.equal(await action(page, "Start provider sign-in").count(), 0);

  state.shared = {
    client: "agy", source: "", state: "needs_setup", deploymentKey: false, canSaveKey: false, canSignIn: false,
  };
  await action(page, "Refresh readiness").click();
  await agy.getByText("Shared · Needs setup · No credential method selected").waitFor();
  await action(agy, "Set up Antigravity").click();
  await page.getByText("API key setup is unavailable on this deployment.", { exact: true }).waitFor();
  await page.getByText("Antigravity account sign-in is unavailable on this deployment.", { exact: true }).waitFor();
  assert.ok(await action(page, "Use API key").isDisabled());
  assert.ok(await action(page, "Use subscription").isDisabled());
  assert.equal(await page.getByText(/Google/).count(), 0);

  state.shared = {
    client: "agy", source: "saved", state: "needs_attention", deploymentKey: true, canSaveKey: true, canSignIn: true,
  };
  await action(page, "Refresh readiness").click();
  await page.getByText("Shared · Needs attention · Saved API key").waitFor();
  await page.getByText("Deployment API key configured", { exact: true }).waitFor();
  await page.getByText("Sign in with your Antigravity account.", { exact: true }).waitFor();
  assert.ok(await action(page, "Use subscription").isEnabled());
  await action(page, "Use API key").click();
  await page.getByLabel("Antigravity API key").fill("synthetic-agy-key");
  await action(page, "Save or replace API key").click();
  await page.getByText("Shared · Ready · Saved API key").waitFor();

  await completeAgySignIn(page, agy, state);

  state.shared = { ...state.shared, canSaveKey: false, canSignIn: false };
  state.account = { ...state.account, canSaveKey: false, canSignIn: false };
  await action(page, "Refresh readiness").click();
  await page.getByText(/API key setup is unavailable on this deployment/).waitFor();
  await page.getByText("Antigravity account sign-in is unavailable on this deployment.", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Antigravity API key").count(), 0);
  assert.equal(await action(page, "Sign out of provider account").count(), 0);
  await action(page, "Back to clients").click();
  await page.getByRole("region", { name: "Gemini CLI", exact: true }).getByText("Shared · Ready · Deployment API key").waitFor();
});

async function completeAgySignIn(page, agy, state) {
  state.account = {
    client: "agy", source: "account", state: "needs_setup", deploymentKey: true, canSaveKey: true, canSignIn: true,
  };
  await connectSubscriber(page);
  await agy.getByText("Account · Needs setup · Provider account").waitFor();
  await action(agy, "Set up Antigravity").click();
  await action(page, "Use subscription").click();
  await action(page, "Start provider sign-in").click();
  await page.getByText(agyInstruction, { exact: true }).waitFor();
  assert.equal(await page.getByLabel("One-time code", { exact: true }).inputValue(), "AGY-CODE");
  state.phase = "completed";
  state.account.state = "ready";
  await action(page, "Check sign-in").click();
  await page.getByText("Account · Ready · Provider account").waitFor();
  assert.equal(await page.getByLabel("One-time code", { exact: true }).count(), 0);
  await action(page, "Sign out of provider account").waitFor();
}

test("new chat offers only ready agy choices for the selected machine and preserves defaults", { timeout: 25_000 }, async t => {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext();
  const storage = [repositorySelectionKey("sinterguild"), JSON.stringify([target])];
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), storage);
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);

  const creates = [];
  await routeAgyChat(page, creates);
  await page.goto(url);
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
  await connectSubscriber(page, "chat");

  await page.getByText("New chat", { exact: true }).click();
  const machine = page.getByLabel("Machine", { exact: true });
  const billing = page.getByLabel("Client and billing method");
  const effort = page.getByLabel("Effort", { exact: true });
  await machine.selectOption(first);
  await page.getByText("Ready clients for this machine").waitFor();
  assert.deepEqual(await billing.locator("option").allTextContents(), ["Gemini CLI · Deployment API key"]);
  await page.getByText("Agent options", { exact: true }).click();
  assert.ok(await effort.isDisabled());

  await machine.selectOption(second);
  await page.getByText("Ready clients for this machine").waitFor();
  assert.deepEqual(await billing.locator("option").allTextContents(), [
    "Antigravity · Deployment API key",
    "Claude Code · Saved API key",
    "Antigravity · Provider account",
  ]);
  await billing.selectOption({ label: "Claude Code · Saved API key" });
  assert.equal(await page.getByLabel("Ask for tool permission").count(), 1);
  assert.deepEqual(await effort.locator("option").allTextContents(), ["Client default", "low", "medium", "high", "xhigh", "max"]);

  await billing.selectOption({ label: "Antigravity · Provider account" });
  assert.equal(await page.getByLabel("Ask for tool permission").count(), 0);
  assert.ok(!(await effort.isDisabled()));
  assert.deepEqual(await effort.locator("option").allTextContents(), ["Client default", "none", "low", "medium", "high", "xhigh", "max"]);
  await page.getByRole("radio", { name: new RegExp(target.path) }).check();
  await action(page, "Create chat").click();
  await page.getByRole("heading", { name: "agy · agy-one-" }).waitFor();

  await page.getByText("New chat", { exact: true }).click();
  await billing.selectOption({ label: "Antigravity · Deployment API key" });
  await page.getByLabel("Model", { exact: true }).fill("gemini-4-neon");
  await effort.selectOption("high");
  await page.getByRole("radio", { name: new RegExp(target.path) }).check();
  await action(page, "Create chat").click();
  await page.getByRole("heading", { name: "agy · agy-two-" }).waitFor();

  assert.deepEqual(creates, [
    {
      machineId: second,
      subscriber: subscriberToken,
      body: {
        client: "agy", credentialSource: "account", model: "", effort: "",
        workspace: { kind: "checkout", repository: { source: target.sourceId, path: target.path } },
      },
    },
    {
      machineId: second,
      subscriber: subscriberToken,
      body: {
        client: "agy", credentialSource: "environment", model: "gemini-4-neon", effort: "high",
        workspace: { kind: "checkout", repository: { source: target.sourceId, path: target.path } },
      },
    },
  ]);
});

async function routeAgySetup(page, state) {
  await routePairings(page, route => route.fulfill({ json: { machines: [
    { machineId: first, name: "Antigravity host", state: "connected" },
  ] } }));
  const gemini = {
    client: "gemini", source: "environment", state: "ready", deploymentKey: true, canSaveKey: true, canSignIn: false,
  };
  await page.route(`**/api/setup/v1/chat-machines/${first}/clients**`, async route => {
    const req = route.request();
    const url = new URL(req.url());
    const headers = await req.allHeaders();
    assert.equal(headers.authorization, `Bearer ${operatorToken}`);
    if (url.pathname.endsWith("/clients")) {
      const account = url.search === "?source=account";
      const shared = state.shared ? [gemini, state.shared] : [gemini];
      const clients = account ? [state.account].filter(Boolean) : shared;
      return route.fulfill({ json: { clients } });
    }
    if (url.pathname.endsWith("/agy/key") && req.method() === "PUT") {
      state.shared = { ...state.shared, source: "saved", state: "ready" };
      return route.fulfill({ json: {} });
    }
    if (url.pathname.endsWith("/agy/sign-in/start")) {
      state.phase = "pending";
      return route.fulfill({ json: { phase: "pending", instruction: agyInstruction } });
    }
    if (url.pathname.endsWith("/agy/sign-in")) {
      return route.fulfill({ json: state.phase === "pending" ? { phase: "pending", instruction: agyInstruction } : { phase: state.phase } });
    }
    return route.fulfill({ json: {} });
  });
}

async function routeAgyChat(page, creates) {
  await page.route("**/api/chat/v1/chat-machines", route => route.fulfill({ json: { machines: [
    { machineId: first, name: "Unready host", state: "connected" },
    { machineId: second, name: "Ready host", state: "connected" },
  ] } }));
  await page.route("**/api/chat/v1/**/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route("**/api/chat/v1/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route(/\/api\/chat\/v1\/(?:chat-machines\/[^/]+\/)?agents$/, async route => {
    const req = route.request();
    if (req.method() === "GET") return route.fulfill({ json: { agents: [] } });
    const match = /\/chat-machines\/([^/]+)\/agents$/.exec(new URL(req.url()).pathname);
    const body = req.postDataJSON();
    const headers = await req.allHeaders();
    creates.push({ machineId: match?.[1] ?? "default", subscriber: headers["x-forge-subscriber-token"], body });
    const id = creates.length === 1 ? "agy-one-1" : "agy-two-2";
    return route.fulfill({ json: { id, state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z", ...body } });
  });
  await page.route(/\/api\/chat\/v1\/chat-machines\/[^/]+\/agents\/agy-(?:one-1|two-2)/, route => {
    const url = route.request().url();
    if (url.includes("/stream")) return route.fulfill({ status: 200, contentType: "application/x-ndjson", body: "" });
    const id = url.includes("agy-one-1") ? "agy-one-1" : "agy-two-2";
    return route.fulfill({ json: { id, client: "agy", state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z" } });
  });
  await page.route(/\/api\/setup\/v1\/(?:chat-machines\/([^/]+)\/)?clients(?:\?source=account)?$/, route => {
    const url = new URL(route.request().url());
    const machineId = /\/chat-machines\/([^/]+)\/clients/.exec(url.pathname)?.[1] ?? "default";
    return route.fulfill({ json: { clients: machineReadiness(machineId, url.search === "?source=account") } });
  });
}

function machineReadiness(machineId, account) {
  if (machineId === first) {
    if (account) return [{ client: "agy", source: "account", state: "needs_setup", deploymentKey: false, canSaveKey: false, canSignIn: true }];
    return [
      { client: "gemini", source: "environment", state: "ready", deploymentKey: true, canSaveKey: true, canSignIn: false },
      { client: "agy", source: "", state: "needs_setup", deploymentKey: false, canSaveKey: false, canSignIn: true },
    ];
  }
  if (machineId === second) {
    if (account) return [{ client: "agy", source: "account", state: "ready", deploymentKey: true, canSaveKey: false, canSignIn: true }];
    return [
      { client: "agy", source: "environment", state: "ready", deploymentKey: true, canSaveKey: false, canSignIn: true },
      { client: "claude", source: "saved", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: false },
    ];
  }
  return [];
}

async function openMachineSetup(page, id) {
  await action(page, "Add a machine").click();
  const row = page.locator(".machine-row").filter({ has: page.getByText(id, { exact: true }) });
  await action(row, "Open client setup").click();
  await page.getByText(id, { exact: true }).waitFor();
}
