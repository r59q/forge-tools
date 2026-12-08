import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { forgeToken, operatorToken, personal, startFixture, target } from "./fixture.mjs";

test("the desktop picker reloads an empty listing and restores exact saved identities", { timeout: 25_000 }, async t => {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  page.setDefaultTimeout(5_000);
  await page.goto(url);
  await signInOnDesktop(page);
  const storageKey = "sinterguild.repository-selection:sinterguild";
  await page.evaluate(({ storageKey, personal }) => {
    localStorage.setItem(storageKey, JSON.stringify([personal, { ...personal, sourceId: "removed" }]));
  }, { storageKey, personal });
  const listingURL = "**/api/management/v1/repositories";
  const publicListing = repositories => ({ json: { configured: true, repositories } });
  await page.route(listingURL, route => route.fulfill(publicListing([personal, target])));
  await page.route(listingURL, route => route.fulfill(publicListing([])), { times: 1 });
  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).click();
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await page.getByRole("status").getByText(/No repositories are visible/).waitFor();
  await page.getByRole("button", { name: "Reload repositories" }).click();

  const checkbox = ({ path, sourceId }) => page.getByRole("checkbox", { name: `${path} Source ${sourceId}`, exact: true });
  const saved = checkbox(personal);
  const other = checkbox(target);
  await saved.waitFor();
  assert.ok(await saved.isChecked());
  assert.equal(await other.isChecked(), false);
  await page.keyboard.press("Tab");
  assert.ok(await saved.evaluate(input => input === document.activeElement && getComputedStyle(input).outlineStyle === "solid"));
  await page.keyboard.press("Space");
  const confirm = page.getByRole("button", { name: "Confirm selection" });
  assert.ok(await confirm.isDisabled());
  await page.keyboard.press("Tab");
  await page.keyboard.press("Space");
  assert.ok(await other.isChecked());
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await page.getByRole("heading", { name: "Set up agent clients" }).waitFor();
  assert.deepEqual(await page.evaluate(key => JSON.parse(localStorage.getItem(key)), storageKey), [target]);
});

async function signInOnDesktop(page) {
  await page.getByLabel("Management operator token").fill(operatorToken);
  await page.getByRole("button", { name: "Begin setup" }).click();
  await page.getByRole("heading", { name: "Connect a forge" }).waitFor();
}
