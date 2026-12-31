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
  assert.ok(await action(page, "Use subscription").isEnabled());
  await page.getByLabel("Antigravity API key").fill("synthetic-agy-key");
  await action(page, "Save or replace API key").click();
  await page.getByText("Shared · Ready · Saved API key").waitFor();

  await completeAgySignIn(page, agy, state);
  await completeInteractiveAgySignIn(page, state);

  state.shared = { ...state.shared, canSaveKey: false, canSignIn: false };
  state.account = { ...state.account, canSaveKey: false, canSignIn: false };
  await action(page, "Refresh readiness").click();
  await page.getByText(/API key setup is unavailable on this deployment/).waitFor();
  await page.getByText("Antigravity account sign-in is unavailable on this deployment.", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Antigravity API key").count(), 0);
  assert.equal(await action(page, "Sign out of provider account").count(), 0);
  await action(page, "Back to AI providers").click();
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

async function completeInteractiveAgySignIn(page, state) {
  const oauthURL = "https://accounts.google.com/o/oauth2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=s1";
  state.acceptsInput = true;
  state.instruction = `Open ${oauthURL} in your browser, sign in with Google, then paste the authorization code or callback URL below.`;
  await action(page, "Sign out of provider account").click();
  await action(page, "Retry provider sign-in").click();
  const link = page.getByRole("link", { name: "Open accounts.google.com sign-in", exact: true });
  await link.waitFor();
  assert.equal(await link.getAttribute("href"), oauthURL);
  await page.getByLabel("Authorization code or callback URL").fill("pasted-oauth-code");
  await action(page, "Complete sign-in").click();
  await page.getByText("Account · Ready · Provider account").waitFor();
  assert.equal(state.completedInput, "pasted-oauth-code");
  assert.equal(await page.getByLabel("Authorization code or callback URL").count(), 0);
}

test("new chat offers only ready agy choices for the selected machine and preserves defaults", { timeout: 25_000 }, async t => {
  const creates = [];
  const page = await openAgyChatPage(t, creates);
  const selectMachine = async name => {
    await page.getByRole("button", { name: /^Machine/ }).click();
    await page.getByRole("region", { name: "Machine selector" }).getByRole("option", { name: new RegExp(name) }).click();
  };
  const modelTrigger = page.getByRole("button", { name: /^Model:/ });
  const effortTrigger = page.getByRole("button", { name: /^Effort:/ });
  await selectMachine("Unready host");
  await page.getByText("Ready clients for this machine").waitFor();
  assert.equal(await page.getByLabel("Client and billing method").count(), 0);
  assert.match(await modelTrigger.innerText(), /Gemini CLI/);
  assert.equal(await effortTrigger.count(), 0);

  await selectMachine("Ready host");
  await page.getByText("Ready clients for this machine").waitFor();
  await modelTrigger.click();
  const selector = page.getByRole("region", { name: "Model selector" });
  await selector.getByRole("option", { name: /Claude Sonnet/ }).click();
  await page.getByRole("button", { name: "Agent options" }).click();
  assert.equal(await page.getByLabel("Ask for tool permission").count(), 1);
  await effortTrigger.click();
  const effortList = page.getByRole("listbox", { name: "Effort" });
  assert.deepEqual(await effortList.getByRole("option").allTextContents(), ["Default effort", "Low", "Medium", "High", "XHigh", "Max"]);
  await page.keyboard.press("Escape");

  await modelTrigger.click();
  await selector.getByRole("option", { name: /Gemini Neon \(High\)/ }).click();
  assert.equal(await page.getByRole("button", { name: "Agent options" }).count(), 0);
  assert.equal(await effortTrigger.count(), 0);
  await createAgyChat(page, "agy · agy-one-");

  await page.getByRole("button", { name: "New chat", exact: true }).click();
  await selectMachine("Ready host");
  await page.getByText("Ready clients for this machine").waitFor();
  await modelTrigger.click();
  await selector.getByRole("option", { name: /Gemini 4 Neon\b/ }).click();
  await effortTrigger.click();
  await page.getByRole("listbox", { name: "Effort" }).getByRole("option", { name: "High", exact: true }).click();
  await createAgyChat(page, "agy · agy-two-");

  assert.deepEqual(creates, [
    {
      machineId: second,
      subscriber: subscriberToken,
      body: {
        client: "agy", credentialSource: "account", model: "gemini-neon-high", effort: "",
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

async function openAgyChatPage(t, creates) {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext();
  const storage = [repositorySelectionKey("sinterguild"), JSON.stringify([target])];
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), storage);
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);
  await routeAgyChat(page, creates);
  await page.goto(url);
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
  await connectSubscriber(page, "chat");
  await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
  return page;
}

async function createAgyChat(page, expectedHeading) {
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}`, exact: true }).click();
  await action(page, "Create chat").click();
  await page.getByRole("heading", { name: expectedHeading }).waitFor();
}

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
    const signIn = handleAgySignInRoute(url.pathname, req, state);
    if (signIn) return route.fulfill({ json: signIn });
    return route.fulfill({ json: {} });
  });
}

function handleAgySignInRoute(pathname, req, state) {
  const instruction = state.instruction ?? agyInstruction;
  const pending = { phase: "pending", instruction, ...(state.acceptsInput ? { acceptsInput: true } : {}) };
  if (pathname.endsWith("/agy/sign-in/start")) {
    state.phase = "pending";
    return pending;
  }
  if (pathname.endsWith("/agy/sign-in/complete")) {
    state.completedInput = req.postDataJSON()?.input;
    state.phase = "completed";
    state.account.state = "ready";
    return { phase: "completed" };
  }
  if (pathname.endsWith("/agy/sign-in/sign-out")) {
    state.phase = "cancelled";
    state.account.state = "needs_setup";
    return { phase: "cancelled" };
  }
  if (pathname.endsWith("/agy/sign-in")) {
    return state.phase === "pending" ? pending : { phase: state.phase };
  }
  return undefined;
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
    if (account) return [{
      client: "agy", source: "account", state: "ready", deploymentKey: true, canSaveKey: false, canSignIn: true,
      models: [{ id: "gemini-neon-high", displayName: "Gemini Neon (High)" }],
    }];
    return [
      {
        client: "agy", source: "environment", state: "ready", deploymentKey: true, canSaveKey: false, canSignIn: true,
        models: [{ id: "gemini-4-neon", displayName: "Gemini 4 Neon" }],
      },
      {
        client: "claude", source: "saved", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: false,
        models: [{ id: "claude-sonnet-4-6", displayName: "Claude Sonnet", efforts: ["low", "medium", "high", "xhigh", "max"] }],
      },
    ];
  }
  return [];
}

async function openMachineSetup(page, id) {
  await action(page, "Next: Machines").click();
  const row = page.locator(".machine-row").filter({ has: page.getByText(id, { exact: true }) });
  await action(row, "Open client setup").click();
  await page.getByText(id, { exact: true }).waitFor();
}
