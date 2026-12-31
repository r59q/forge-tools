import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { chatToken, startFixture, subscriberToken, target } from "./fixture.mjs";
import { alphaId, machineChatFixture, sharedId } from "./machine-chat-fixture.mjs";

test("chat workspace honors system light and dark color schemes", { timeout: 25_000 }, async t => {
  const { url, chat } = await startFixture(t);
  chat.enableDefault();
  Object.assign(chat.setup.shared.gemini, { source: "environment", state: "ready", deploymentKey: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());

  const lightPalette = await capturePalette(browser, url, "light");
  const darkPalette = await capturePalette(browser, url, "dark");

  assert.equal(lightPalette.background, "rgb(243, 246, 248)");
  assert.equal(lightPalette.sidebar, "rgb(235, 240, 244)");
  assert.equal(lightPalette.card, "rgb(255, 255, 255)");
  assert.equal(lightPalette.foreground, "rgb(39, 53, 68)");
  assert.equal(darkPalette.background, "rgb(24, 34, 41)");
  assert.equal(darkPalette.sidebar, "rgb(29, 40, 48)");
  assert.equal(darkPalette.card, "rgb(36, 49, 59)");
  assert.equal(darkPalette.foreground, "rgb(232, 239, 244)");
});

test("center-stage new chat starts with an initial prompt and renders AI Elements traces and markdown", { timeout: 30_000 }, async t => {
  const fixture = machineChatFixture();
  const { url, chat } = await startFixture(t, fixture);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    colorScheme: "dark",
    permissions: ["clipboard-read", "clipboard-write"],
  });
  t.after(() => context.close());
  const page = await context.newPage();
  page.setDefaultTimeout(5_000);

  await page.goto(url);
  await page.getByRole("button", { name: "Sign in to chat" }).click();
  await page.getByLabel("Chat service token").fill(chatToken);
  await page.getByRole("button", { name: "Open chats" }).click();
  await page.getByRole("button", { name: "Connect Forge subscriber" }).click();
  await page.getByLabel("Forge subscriber token").fill(subscriberToken);
  await page.getByRole("button", { name: "Connect subscriber" }).click();
  await page.getByRole("button", { name: "Disconnect Forge subscriber" }).waitFor();

  await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
  await page.getByRole("button", { name: /^Machine/ }).click();
  await page.getByRole("region", { name: "Machine selector" }).getByRole("option", { name: /Alpha/ }).click();
  await page.getByRole("button", { name: "Model: Codex" }).waitFor();
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}`, exact: true }).click();
  await page.getByLabel("Initial prompt").fill("Inspect the build script");
  await page.getByRole("button", { name: "Start chat", exact: true }).click();

  const region = page.getByRole("region", { name: "Transcript" });
  await region.getByText("Inspect the build script", { exact: true }).waitFor();
  assert.deepEqual(chat.alpha.messages, ["Inspect the build script"]);

  chat.alpha.append("message", { role: "reasoning", text: "Checking package scripts first." });
  chat.alpha.append("tool_call", { toolId: "cmd-1", toolName: "Read", input: "package.json" });
  chat.alpha.append("tool_result", { toolId: "cmd-1", text: "{\"scripts\":{\"test\":\"node --test\"}}" });
  chat.alpha.append("message", {
    role: "assistant",
    text: "## Build check\n\nRun `npm test` to verify:\n\n```sh\nnpm test\n```",
  });
  chat.alpha.append("usage", { usage: { inputTokens: "210", outputTokens: "64", cachedTokens: "100" } });
  chat.alpha.append("result", { status: "completed", text: "## Build check\n\nRun `npm test` to verify:\n\n```sh\nnpm test\n```" });

  const traceSummary = region.locator('[data-slot="trace"] > summary');
  await traceSummary.getByText("Reasoned and used 1 tool").waitFor();
  await traceSummary.click();
  await region.locator('[data-slot="reasoning"]').getByText("Checking package scripts first.").waitFor();
  await region.locator('[data-slot="tool"]').getByText("Done", { exact: true }).waitFor();
  await assertHoverUsage(page, region);

  await region.locator('[data-slot="message-code-block"]').getByRole("button", { name: "Copy code" }).click();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "npm test");
  assert.equal(await region.getByText(/^Turn \d+/).count(), 0);

  await page.getByRole("button", { name: "Hide sidebar" }).click();
  await page.getByRole("button", { name: "Show sidebar" }).click();
  await page.getByRole("button", { name: "New chat", exact: true }).click();
  await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
  await page.getByRole("button", { name: "Back to chat" }).click();
  await region.getByText("Inspect the build script", { exact: true }).waitFor();
  assert.equal(page.url(), `${url}/#chat/${alphaId}/${sharedId}`);
});

async function assertHoverUsage(page, region) {
  assert.equal(await region.getByText("Token usage").count(), 0);
  await page.mouse.move(0, 0);
  const usage = region.locator('[data-slot="usage-summary"]').filter({ hasText: /210 in · 64 out · 100 cached/ });
  await usage.waitFor({ state: "hidden" });
  await region.getByText("Inspect the build script", { exact: true }).hover();
  await usage.waitFor({ state: "visible" });
  await page.mouse.move(0, 0);
  await usage.waitFor({ state: "hidden" });
  await region.locator('[data-slot="message"][data-role="assistant"]').filter({ hasText: "Build check" }).hover();
  await usage.waitFor({ state: "visible" });
}

async function capturePalette(browser, url, colorScheme) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme });
  try {
    const page = await context.newPage();
    page.setDefaultTimeout(5_000);
    await page.goto(url);
    await page.getByRole("button", { name: "Sign in to chat" }).click();
    await page.getByLabel("Chat service token").fill(chatToken);
    await page.getByRole("button", { name: "Open chats" }).click();
    await page.getByRole("heading", { name: "Start a new chat" }).waitFor();
    return await page.evaluate(() => ({
      background: getComputedStyle(document.body).backgroundColor,
      foreground: getComputedStyle(document.body).color,
      sidebar: getComputedStyle(document.querySelector(".chat-sidebar")).backgroundColor,
      card: getComputedStyle(document.querySelector('[data-slot="prompt-input"]')).backgroundColor,
    }));
  } finally {
    await context.close();
  }
}
