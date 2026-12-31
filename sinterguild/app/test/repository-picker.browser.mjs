import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { chatToken, personal, startFixture, target } from "./fixture.mjs";

test("New chat loads repositories on demand and reloads an empty listing", { timeout: 25_000 }, async t => {
  const { url, chat } = await startFixture(t);
  chat.enableDefault();
  Object.assign(chat.setup.shared.gemini, { source: "environment", state: "ready", deploymentKey: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  page.setDefaultTimeout(5_000);
  const listingURL = "**/api/chat/v1/repositories";
  const publicListing = repositories => ({ json: { configured: true, repositories } });
  await page.route(listingURL, route => route.fulfill(publicListing([personal, target])));
  await page.route(listingURL, route => route.fulfill(publicListing([])), { times: 1 });

  await openDesktopChats(page, url);
  assert.equal(chat.requests.filter(({ url: reqUrl }) => reqUrl === "/v1/repositories").length, 0);

  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("status").getByText(/No repositories are visible/).waitFor();
  await page.getByRole("button", { name: "Reload repositories" }).first().click();

  const option = ({ path, sourceId }) => page.getByRole("radio", { name: `${path} Connection ${sourceId}`, exact: true });
  await option(target).waitFor();
  assert.ok(await page.getByRole("button", { name: "Create chat", exact: true }).isDisabled());
  await option(target).click();
  assert.ok(!await page.getByRole("button", { name: "Create chat", exact: true }).isDisabled());
  await page.getByRole("button", { name: "Create chat", exact: true }).click();
  await page.getByRole("textbox", { name: "Message", exact: true }).waitFor();
  assert.deepEqual(chat.creates[0].workspace, { kind: "checkout", repository: { source: target.sourceId, path: target.path } });
});

test("New chat searches repositories in a scrollable list while keeping selection intact", { timeout: 25_000 }, async t => {
  const { url, chat } = await startFixture(t);
  chat.enableDefault();
  Object.assign(chat.setup.shared.gemini, { source: "environment", state: "ready", deploymentKey: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1280, height: 720 } });
  page.setDefaultTimeout(5_000);

  const many = Array.from({ length: 30 }, (_, index) => ({
    sourceId: index % 2 === 0 ? "github-1" : "forgejo-2",
    path: `org/project-${String(index + 1).padStart(2, "0")}`,
  }));
  await page.route("**/api/chat/v1/repositories", route => route.fulfill({
    json: { configured: true, repositories: many },
  }));

  await openDesktopChats(page, url);
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: "org/project-01 Connection github-1", exact: true }).waitFor();

  const listMetrics = await page.locator(".chat-repository-list").evaluate(list => ({
    overflowY: getComputedStyle(list).overflowY,
    scrollHeight: list.scrollHeight,
    clientHeight: list.clientHeight,
  }));
  assert.ok(listMetrics.overflowY === "auto" || listMetrics.overflowY === "scroll");
  assert.ok(listMetrics.scrollHeight > listMetrics.clientHeight);

  const search = page.getByLabel("Search repositories");
  await search.fill("project-02");
  await search.press("Enter");
  assert.equal(chat.creates.length, 0);
  assert.equal(await page.getByRole("radio").count(), 1);
  await page.getByRole("radio", { name: "org/project-02 Connection forgejo-2", exact: true }).click();

  await page.getByRole("button", { name: "org/project-02" }).click();
  await search.fill("no-such-repository");
  await page.getByRole("status").getByText("No repositories match your search.", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Clear search" }).click();
  assert.equal(await page.getByRole("radio").count(), 30);

  await search.fill("github-1 project-25");
  assert.equal(await page.getByRole("radio").count(), 1);
  await page.getByText("Showing 1 of 30 · Selected: org/project-02", { exact: true }).waitFor();
  await page.getByRole("radio", { name: "org/project-25 Connection github-1", exact: true }).click();
  await page.getByRole("button", { name: "org/project-25" }).waitFor();

  await page.getByRole("button", { name: "Create chat", exact: true }).click();
  await page.getByRole("textbox", { name: "Message", exact: true }).waitFor();
  assert.deepEqual(chat.creates[0].workspace, { kind: "checkout", repository: { source: many[24].sourceId, path: many[24].path } });
});

async function openDesktopChats(page, url) {
  await page.goto(url);
  await page.getByRole("button", { name: "Sign in to chat" }).click();
  await page.getByLabel("Chat service token").fill(chatToken);
  await page.getByRole("button", { name: "Open chats" }).click();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
}
