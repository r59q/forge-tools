import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { repositorySelectionKey } from "../../connection/src/repository-selection.ts";
import { chatToken, startFixture, target } from "./fixture.mjs";
import { action, connectSubscriber, openApp, routePairings } from "./machine-setup-fixture.mjs";

const cpuHostId = "1".repeat(32);
const gpuHostId = "2".repeat(32);
const gib = 1024 ** 3;

const cpuSpecs = {
  cpuCores: 16, ramBytes: String(32 * gib), ramAvailableBytes: String(24 * gib), gpuAvailable: false,
};
const gpuSpecs = {
  cpuCores: 64, ramBytes: String(128 * gib), ramAvailableBytes: String(96 * gib),
  gpuAvailable: true, gpuName: "NVIDIA RTX 4090",
};

test("Setup displays each machine's CPU cores, available RAM, and GPU status", { timeout: 25_000 }, async t => {
  const { page } = await openApp(t);
  await routePairings(page, route => route.fulfill({
    json: {
      machines: [
        { machineId: cpuHostId, name: "CPU Runner", state: "connected", connectionIds: [target.sourceId], specs: cpuSpecs },
        { machineId: gpuHostId, name: "GPU Workstation", state: "connected", connectionIds: [target.sourceId], specs: gpuSpecs },
      ],
    },
  }));

  await action(page, "Next: Machines").click();
  const cpuCard = page.getByRole("region", { name: "CPU Runner", exact: true });
  await cpuCard.getByText("16 cores", { exact: true }).waitFor();
  await cpuCard.getByText("24.0 GiB / 32.0 GiB RAM free", { exact: true }).waitFor();
  await cpuCard.getByText("No GPU", { exact: true }).waitFor();

  const gpuCard = page.getByRole("region", { name: "GPU Workstation", exact: true });
  await gpuCard.getByText("64 cores", { exact: true }).waitFor();
  await gpuCard.getByText("96.0 GiB / 128.0 GiB RAM free", { exact: true }).waitFor();
  await gpuCard.getByText("GPU: NVIDIA RTX 4090", { exact: true }).waitFor();
});

test("Auto-select machine exposes specs in overlay dropdown, customizes pre-prompt, routes to GPU, and shows reason", {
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

  const recorded = { selects: [], creates: [], messages: [] };
  await routeAutoSelectFixture(page, recorded);
  await page.goto(url);
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
  await connectSubscriber(page, "chat");

  await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);

  // Open Machine overlay dropdown and verify zero layout shift + full hardware specs.
  const panel = await assertMachineOverlay(page);

  // Enable Auto-select machine and inspect/customize the pre-prompt instructions + injected specs preview.
  await panel.getByLabel(/Auto-select machine/).check();
  await panel.getByRole("button", { name: "Customize pre-prompt" }).click();
  const preview = panel.getByLabel("Specs included in pre-prompt");
  await preview.getByText(/CPU Runner: 16 cores, 24\.0 GiB \/ 32\.0 GiB RAM free, No GPU/).waitFor();
  await preview.getByText(/GPU Workstation: 64 cores, 96\.0 GiB \/ 128\.0 GiB RAM free, GPU: NVIDIA RTX 4090/).waitFor();

  const customRule = "Always route CUDA and PyTorch jobs to GPU Workstation.";
  await panel.getByLabel("Machine selection instructions").fill(customRule);
  await panel.getByRole("button", { name: "Reset default" }).waitFor();
  await panel.getByRole("button", { name: "Close machine selector" }).click();
  await page.getByRole("button", { name: "Machine: Auto-select" }).waitFor();

  // Choose repository and verify a task prompt is required before submitting auto-select.
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}`, exact: true }).click();
  const submit = page.getByRole("button", { name: "Create chat", exact: true });
  assert.ok(await submit.isDisabled());
  await page.getByText("Describe your task above so auto-select can choose the best machine.").waitFor();

  await page.getByLabel("Initial prompt").fill("Train a CUDA PyTorch model on this repo");
  await page.getByRole("button", { name: "Start chat", exact: true }).click();

  // Opened conversation displays the chosen machine and pre-prompt routing reason.
  await page.getByRole("heading", { name: "codex · gpu-chat" }).waitFor();
  await page.getByText("Auto-selected GPU Workstation: CUDA PyTorch training benefits from the RTX 4090 GPU.").waitFor();

  assert.equal(recorded.selects.length, 1);
  assert.equal(recorded.selects[0].customInstructions, customRule);
  assert.equal(recorded.selects[0].repository, target.path);
  assert.deepEqual(recorded.selects[0].candidates.map(c => [c.machineId, c.credentialSource, c.model]), [
    [cpuHostId, "account", "gpt-6-astra"],
    [gpuHostId, "saved", "gpt-6-astra"],
  ]);
  assert.deepEqual(recorded.creates, [{
    machineId: gpuHostId,
    body: {
      client: "codex", credentialSource: "saved", model: "gpt-6-astra", effort: "",
      workspace: { kind: "checkout", repository: { source: target.sourceId, path: target.path } },
    },
  }]);
  assert.deepEqual(recorded.messages, ["Train a CUDA PyTorch model on this repo"]);
});

async function assertMachineOverlay(page) {
  const readiness = page.getByRole("button", { name: "Refresh machine readiness" });
  const scrollContainer = page.locator(".chat-creation-scroll");
  const readinessBefore = (await readiness.boundingBox()).y + await scrollContainer.evaluate(el => el.scrollTop);
  await page.getByRole("button", { name: /^Machine/ }).click();

  const panel = page.getByRole("region", { name: "Machine selector" });
  await panel.getByRole("option", { name: /CPU Runner.*16 cores.*24\.0 GiB \/ 32\.0 GiB RAM free.*No GPU/ }).waitFor();
  await panel.getByRole("option", { name: /GPU Workstation.*64 cores.*96\.0 GiB \/ 128\.0 GiB RAM free.*GPU: NVIDIA RTX 4090/ }).waitFor();
  const readinessAfter = (await readiness.boundingBox()).y + await scrollContainer.evaluate(el => el.scrollTop);
  assert.ok(Math.abs(readinessAfter - readinessBefore) < 1, "machine menu must overlay without shifting layout");
  assert.equal(
    await page.locator("[data-radix-popper-content-wrapper]").evaluate(el => getComputedStyle(el).position),
    "fixed",
  );
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
  return panel;
}

async function routeAutoSelectFixture(page, recorded) {
  await page.route("**/api/chat/v1/chat-machines", route => route.fulfill({ json: { machines: [
    { machineId: cpuHostId, name: "CPU Runner", state: "connected", connectionIds: [target.sourceId], specs: cpuSpecs },
    { machineId: gpuHostId, name: "GPU Workstation", state: "connected", connectionIds: [target.sourceId], specs: gpuSpecs },
  ] } }));
  await page.route("**/api/chat/v1/chat-machines/select", route => {
    recorded.selects.push(route.request().postDataJSON());
    return route.fulfill({
      json: { machineId: gpuHostId, reason: "CUDA PyTorch training benefits from the RTX 4090 GPU." },
    });
  });
  await page.route("**/api/chat/v1/**/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route("**/api/chat/v1/chat-metadata", route => route.fulfill({ json: { chats: [] } }));
  await page.route(/\/api\/chat\/v1\/chat-machines\/([^/]+)\/agents$/, route => {
    const req = route.request();
    if (req.method() === "GET") return route.fulfill({ json: { agents: [] } });
    const machineId = /\/chat-machines\/([^/]+)\/agents$/.exec(new URL(req.url()).pathname)?.[1] ?? "";
    const body = req.postDataJSON();
    recorded.creates.push({ machineId, body });
    return route.fulfill({ json: { id: "gpu-chat-1", state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z", ...body } });
  });
  await page.route(/\/api\/chat\/v1\/chat-machines\/[^/]+\/agents\/gpu-chat-1/, route => {
    const req = route.request();
    const agent = { id: "gpu-chat-1", client: "codex", state: "idle", turns: 0, updatedAt: "2026-01-01T00:00:00Z" };
    if (req.url().includes("/messages") && req.method() === "POST") {
      recorded.messages.push(req.postDataJSON().text);
      return route.fulfill({ json: { ...agent, state: "running", turns: 1 } });
    }
    if (req.url().includes("/stream")) return route.fulfill({ status: 200, contentType: "application/x-ndjson", body: "" });
    return route.fulfill({ json: agent });
  });
  await page.route(/\/api\/setup\/v1\/chat-machines\/([^/]+)\/clients(?:\?source=account)?$/, route => {
    const url = new URL(route.request().url());
    const machineId = /\/chat-machines\/([^/]+)\/clients/.exec(url.pathname)?.[1] ?? "";
    const account = url.search === "?source=account";
    return route.fulfill({ json: { clients: autoSelectClients(machineId, account) } });
  });
}

function autoSelectClients(machineId, account) {
  const model = { id: "gpt-6-astra", displayName: "GPT-6 Astra" };
  if (machineId === cpuHostId) {
    return [{
      client: "codex", source: account ? "account" : "environment", state: "ready",
      deploymentKey: !account, canSaveKey: true, canSignIn: true, models: [model],
    }];
  }
  if (account) return [{ client: "codex", source: "account", state: "needs_setup", deploymentKey: false, canSaveKey: true, canSignIn: true }];
  return [{ client: "codex", source: "saved", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: true, models: [model] }];
}
