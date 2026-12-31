import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { repositorySelectionKey } from "../../connection/src/repository-selection.ts";
import { chatToken, startFixture, target } from "./fixture.mjs";
import { action, connectSubscriber } from "./machine-setup-fixture.mjs";

const hostId = "c".repeat(32);

test("unified model selector collapses AGY reasoning levels into Effort dropdown and anchors shadcn Popovers cleanly", {
  timeout: 30_000,
}, async t => {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 320, height: 640 }, colorScheme: "dark" });
  t.after(() => context.close());
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), [
    repositorySelectionKey("sinterguild"), JSON.stringify([target]),
  ]);
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);

  const cspViolations = [];
  await page.exposeFunction("recordCSPViolation", directive => cspViolations.push(directive));
  await page.addInitScript(() => {
    window.addEventListener("securitypolicyviolation", event => window.recordCSPViolation(event.violatedDirective));
  });

  const creates = [];
  await routeMultiProviderModels(page, creates);
  await page.goto(url);
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
  await connectSubscriber(page, "chat");

  await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
  assert.equal(await page.getByLabel("Client and billing method").count(), 0);

  const trigger = page.getByRole("button", { name: /^Model:/ });
  await trigger.waitFor();
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);

  const readiness = page.getByRole("button", { name: "Refresh machine readiness" });
  const readinessBefore = (await readiness.boundingBox()).y;
  const selector = page.getByRole("region", { name: "Model selector" });
  await assertAnchoredPopover(page, trigger, selector, readiness, readinessBefore);

  // Pick a Codex model via search; shadcn Effort dropdown lists CLI-reported efforts including max and ultra.
  await trigger.click();
  await selector.getByLabel("Search models").fill("terra");
  await selector.getByRole("option", { name: /GPT-6\.1 Terra/ }).click();

  await selectEffortOption(page, ["Default (Medium)", "Low", "Medium", "High", "Max", "Ultra"], "Ultra");
  await selectTargetRepo(page, readiness);
  await action(page, "Create chat").click();
  await page.getByRole("heading", { name: "codex · chat-1" }).waitFor();

  // AGY Neon variants collapse into ONE "Gemini 4 Neon" model with separate reasoning Effort dropdown!
  await page.getByRole("button", { name: "Chat sessions" }).click();
  await page.getByRole("button", { name: "New chat", exact: true }).click();
  await trigger.click();
  await selector.getByLabel("Search models").fill("neon");
  assert.equal(await selector.getByRole("option").count(), 1, "AGY Neon effort variants must collapse into one model");
  await selector.getByRole("option", { name: /Gemini 4 Neon/ }).click();
  await selectEffortOption(page, ["Default (High)", "Low", "Medium", "High", "XHigh"], "XHigh");
  await selectTargetRepo(page);
  await action(page, "Create chat").click();
  await page.getByRole("heading", { name: "agy · chat-2" }).waitFor();

  assert.deepEqual(cspViolations, [], "Popovers must comply with strict CSP");
  assert.deepEqual(creates, [
    {
      client: "codex", credentialSource: "account", model: "gpt-6.1-terra", effort: "ultra",
      workspace: { kind: "checkout", repository: { source: target.sourceId, path: target.path } },
    },
    {
      client: "agy", credentialSource: "account", model: "gemini-4-neon-xhigh", effort: "",
      workspace: { kind: "checkout", repository: { source: target.sourceId, path: target.path } },
    },
  ]);
});

async function assertAnchoredPopover(page, trigger, selector, readiness, readinessBefore) {
  await trigger.click();
  await selector.getByRole("group", { name: "Antigravity" }).waitFor();
  await selector.getByRole("group", { name: "Codex" }).waitFor();
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
  assert.ok(Math.abs((await readiness.boundingBox()).y - readinessBefore) < 1, "model popover must not shift layout");
  assert.equal(
    await page.locator("[data-radix-popper-content-wrapper]").evaluate(el => getComputedStyle(el).position),
    "fixed",
  );
  const triggerBox = await trigger.boundingBox();
  const popoverBox = await selector.boundingBox();
  const attachedBelow = Math.abs(popoverBox.y - (triggerBox.y + triggerBox.height)) <= 24;
  const attachedAbove = Math.abs((popoverBox.y + popoverBox.height) - triggerBox.y) <= 24;
  assert.ok(attachedBelow || attachedAbove, "model popover must anchor directly to its trigger button");

  await page.keyboard.press("Escape");
  assert.equal(await selector.count(), 0);

  await trigger.click();
  await selector.waitFor();
  const popover = page.locator('[data-slot="popover-content"]');
  const side = await popover.getAttribute("data-side");
  await page.evaluate(() => new Promise(resolve => setTimeout(resolve, 20)));
  const outside = side === "top"
    ? page.locator(".chat-readiness-text")
    : page.getByRole("heading", { name: "Start a new chat" });
  await outside.click();
  await selector.waitFor({ state: "detached" });
}

async function selectEffortOption(page, expectedOptions, choice) {
  await page.getByRole("button", { name: /^Effort:/ }).click();
  const listbox = page.getByRole("listbox", { name: "Effort" });
  await listbox.waitFor();
  assert.deepEqual(await listbox.getByRole("option").allTextContents(), expectedOptions);
  await listbox.getByRole("option", { name: choice, exact: true }).click();
}

function layoutTop(locator) {
  return locator.evaluate(el => el.getBoundingClientRect().top + (el.closest(".chat-creation-scroll")?.scrollTop ?? 0));
}

async function selectTargetRepo(page, readiness) {
  const trigger = page.getByRole("button", { name: "Select repository" });
  await trigger.scrollIntoViewIfNeeded();
  const before = readiness ? await layoutTop(readiness) : 0;
  await trigger.click();
  const radio = page.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}`, exact: true });
  await radio.waitFor();
  if (readiness) assert.ok(Math.abs((await layoutTop(readiness)) - before) < 1, "repository popover must not shift layout");
  await radio.click();
}

async function routeMultiProviderModels(page, creates) {
  await page.route("**/api/chat/v1/chat-machines", route => route.fulfill({ json: { machines: [
    { machineId: hostId, name: "Multi-provider host", state: "connected" },
  ] } }));
  await page.route("**/api/chat/v1/**/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route("**/api/chat/v1/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route(/\/api\/chat\/v1\/(?:chat-machines\/[^/]+\/)?agents$/, route => {
    const req = route.request();
    if (req.method() === "GET") return route.fulfill({ json: { agents: [] } });
    const body = req.postDataJSON();
    creates.push(body);
    const id = `chat-${creates.length}`;
    return route.fulfill({ json: { id, state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z", ...body } });
  });
  await page.route(/\/api\/chat\/v1\/chat-machines\/[^/]+\/agents\/chat-\d+/, route => {
    const url = route.request().url();
    if (url.includes("/stream")) return route.fulfill({ status: 200, contentType: "application/x-ndjson", body: "" });
    const id = /chat-\d+/.exec(url)?.[0] ?? "chat-1";
    const client = id === "chat-1" ? "codex" : "agy";
    return route.fulfill({ json: { id, client, state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z" } });
  });
  await page.route(/\/api\/setup\/v1\/(?:chat-machines\/[^/]+\/)?clients(?:\?source=account)?$/, route => {
    const account = new URL(route.request().url()).search === "?source=account";
    return route.fulfill({ json: { clients: providerCatalog(account) } });
  });
}

function providerCatalog(account) {
  if (!account) {
    return [
      {
        client: "agy", source: "environment", state: "ready", deploymentKey: true, canSaveKey: true, canSignIn: true,
        models: [{ id: "gemini-4-neon-high", displayName: "Gemini 4 Neon (High)" }],
      },
      { client: "codex", source: "", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: true },
    ];
  }
  return [
    {
      client: "agy", source: "account", state: "ready", deploymentKey: true, canSaveKey: true, canSignIn: true,
      models: [
        { id: "gemini-4-neon-high", displayName: "Gemini 4 Neon (High)" },
        { id: "gemini-4-neon-xhigh", displayName: "Gemini 4 Neon (XHigh)" },
        { id: "gemini-4-neon-medium", displayName: "Gemini 4 Neon (Medium)" },
        { id: "gemini-4-neon-low", displayName: "Gemini 4 Neon (Low)" },
        { id: "gemini-4-helium-high", displayName: "Gemini 4 Helium (High)" },
      ],
    },
    {
      client: "codex", source: "account", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: true,
      models: [
        {
          id: "gpt-6-astra", displayName: "GPT-6-Astra", description: "Frontier coding model.",
          efforts: ["low", "medium", "high", "xhigh", "max"], defaultEffort: "high",
        },
        {
          id: "gpt-6.1-terra", displayName: "GPT-6.1 Terra", description: "Fast coding model.",
          efforts: ["low", "medium", "high", "max", "ultra"], defaultEffort: "medium",
        },
      ],
    },
  ];
}
