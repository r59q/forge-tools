import assert from "node:assert/strict";
import { chromium } from "playwright";
import { setupCompleteKey } from "../src/main.ts";
import { operatorToken, startFixture, subscriberToken } from "./fixture.mjs";
import { observeURLs } from "./journey-enrollment.mjs";

export const endpoint = "/api/setup/v1/machines";

export async function openApp(t, { enableDefault = false } = {}) {
  const { url, chat } = await startFixture(t);
  if (enableDefault) chat.enableDefault();
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext({ permissions: ["clipboard-read", "clipboard-write"] });
  const storage = [setupCompleteKey("sinterguild"), "1"];
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), storage);
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);
  const urls = observeURLs(page);
  const diagnostics = [];
  page.on("console", message => diagnostics.push(message.text()));
  page.on("pageerror", error => diagnostics.push(error.message));
  await page.goto(url);
  await action(page, "Setup").click();
  await page.getByLabel("Management operator token").fill(operatorToken);
  await action(page, "Open setup").click();
  return { page, urls, diagnostics, chat };
}

export function routePairings(page, handler) {
  return page.route(url => url.pathname === endpoint || url.pathname.startsWith(endpoint + "/"), handler);
}

export async function operatorRequest(route) {
  const req = route.request();
  const headers = await req.allHeaders();
  assert.equal(headers.authorization, `Bearer ${operatorToken}`);
  assert.equal(headers["x-forge-subscriber-token"], undefined);
  const url = new URL(req.url());
  assert.equal(url.search, "");
  return { method: req.method(), path: url.pathname, body: req.postDataJSON() };
}

export function action(container, name) {
  return container.getByRole("button", { name, exact: true });
}

export async function connectSubscriber(page, origin = "setup") {
  if (origin === "setup") {
    await action(page, "Subscriber access").click();
    await page.getByRole("menuitem", { name: "Connect Forge subscriber", exact: true }).click();
  } else {
    await action(page, "Connect Forge subscriber").click();
  }
  await page.getByLabel("Forge subscriber token").fill(subscriberToken);
  await action(page, "Connect subscriber").click();
  if (origin === "setup") await action(page, "Subscriber access").waitFor();
  else await action(page, "Disconnect Forge subscriber").waitFor();
}

export async function assertCopy(page, label, name, value) {
  const input = page.getByLabel(label, { exact: true });
  await input.waitFor();
  assert.equal(await input.inputValue(), value);
  const copy = action(page, name);
  await copy.click();
  await copy.locator("..").getByRole("status").getByText("Copied to clipboard.").waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), value);
}

export function delayedResponse() {
  return { request: Promise.withResolvers(), release: Promise.withResolvers() };
}

export async function assertFocus(locator) {
  await locator.and(locator.page().locator(":focus-visible")).waitFor();
  assert.equal(await locator.evaluate(element => getComputedStyle(element).outlineWidth), "2px");
}

export async function chooseMachine(page, entry, id, name = "Build worker") {
  await action(page, entry).click();
  const row = page.locator(".machine-row").filter({ has: page.getByText(id, { exact: true }) });
  await action(row, "Open client setup").click();
  await page.getByRole("heading", { name: `AI providers for ${name}` }).waitFor();
  await page.getByText(id, { exact: true }).waitFor();
}
