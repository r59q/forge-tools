import assert from "node:assert/strict";
import { chromium } from "playwright";
import { repositorySelectionKey } from "../../connection/src/repository-selection.ts";
import { operatorToken, startFixture, target } from "./fixture.mjs";
import { observeURLs } from "./journey-enrollment.mjs";

export const endpoint = "/api/setup/v1/machines";

export async function openApp(t) {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const context = await browser.newContext({ permissions: ["clipboard-read", "clipboard-write"] });
  const storage = [repositorySelectionKey("sinterguild"), JSON.stringify([target])];
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), storage);
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);
  const urls = observeURLs(page);
  const diagnostics = [];
  page.on("console", message => diagnostics.push(message.text()));
  page.on("pageerror", error => diagnostics.push(error.message));
  await page.goto(url);
  await action(page, "Set up agent clients").click();
  await page.getByLabel("Management operator token").fill(operatorToken);
  await action(page, "Open client setup").click();
  return { page, urls, diagnostics };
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
