import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { chatToken, operatorToken, startFixture, subscriberToken, target } from "./fixture.mjs";
import { alphaId, betaId, machineChatFixture, sharedId } from "./machine-chat-fixture.mjs";

const alphaRoute = `/v1/chat-machines/${alphaId}`;
const alphaAddress = `#chat/${alphaId}/${sharedId}`;

test("machine selection and bookmarks preserve the session through sign-in, reload and reconnect", { timeout: 35_000 }, async t => {
  const { url, chat } = await startFixture(t, machineChatFixture());
  chat.beta.name = chat.alpha.name;
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(5_000);
  await page.addInitScript(repository => {
    localStorage.setItem("sinterguild.repository-selection:sinterguild", JSON.stringify([repository]));
  }, target);
  await page.goto(url);
  await signIn(page, operatorToken);
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
  await signIn(page);
  await connectSubscriber(page);
  await createOnAlpha(page, chat);
  const bookmark = page.url();
  assert.equal(bookmark, url + "/" + alphaAddress);
  await newChat(page);
  await pickMachine(page, `Alpha · ${betaId}`);
  await page.getByRole("button", { name: "Back to chat" }).click();
  await sendMessage(page, "From the first page");
  assert.deepEqual(chat.alpha.messages, ["From the first page"]);
  assert.deepEqual(chat.beta.messages, []);

  const fresh = await browser.newPage();
  const errors = [];
  fresh.on("pageerror", error => errors.push(error.message));
  fresh.setDefaultTimeout(5_000);
  await fresh.goto(bookmark);
  assert.equal(await fresh.evaluate(() => localStorage.length), 0);
  await openAccountBookmark(fresh, bookmark);
  await switchHistory(fresh, url);
  await fresh.reload();
  await openAccountBookmark(fresh, bookmark);
  await reconnect(fresh, chat);
  await reopenOffline(fresh, chat);
  assert.equal(fresh.url(), bookmark);
  assert.equal(chat.alpha.creates.length, 1, "opening a bookmark never creates a replacement worktree");
  assert.deepEqual(errors, [], "the bookmarked shell hydrates and restores browser history");
  assert.deepEqual(chat.beta.answers, []);
  assert.deepEqual(chat.legacy.messages, []);
  assert.ok(chat.requests.every(({ url }) => !url.includes(chatToken) && !url.includes(subscriberToken)));
});

async function reopenOffline(page, chat) {
  chat.alpha.setOnline(false);
  await page.reload();
  await signIn(page);
  const offline = page.getByText("This machine is offline. Reconnecting…", { exact: true });
  await offline.waitFor();
  await page.getByRole("button", { name: "Connect Forge subscriber" }).click();
  await submitSubscriber(page, "invalid-subscriber");
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
  await submitSubscriber(page, subscriberToken);
  await offline.waitFor();
  chat.alpha.setOnline(true);
  await transcript(page, "Transcript from Alpha worktree").waitFor();
  await transcript(page, "Unit tests").waitFor();
}

async function createOnAlpha(page, chat) {
  const machine = await newChat(page);
  const create = page.getByRole("button", { name: "Create chat", exact: true });
  assert.equal(await machine.getAttribute("aria-label"), "Machine");
  await page.getByRole("button", { name: "Select repository" }).click();
  const repository = page.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}`, exact: true });
  await repository.click();
  assert.ok(await create.isDisabled());
  assert.equal(chat.requests.filter(({ url }) => url.includes("/clients?source=account")).length, 1, "only subscriber sign-in checked readiness");
  await pickMachine(page, `Alpha · ${betaId}`);
  await clientOption(page, "Claude Code").waitFor();
  await pickMachine(page, `Alpha · ${alphaId}`);
  await clientOption(page, "Codex").waitFor();
  await page.getByRole("button", { name: target.path }).waitFor();
  chat.alpha.accountReady = false;
  await create.click();
  await page.getByRole("alert").getByText(/billing method is no longer ready/).waitFor();
  assert.deepEqual(chat.alpha.creates, []);
  chat.alpha.accountReady = true;
  await page.getByRole("button", { name: "Refresh machine readiness" }).click();
  await clientOption(page, "Codex").waitFor();
  const before = chat.requests.length;
  await create.click();
  await transcript(page, "Transcript from Alpha worktree").waitFor();
  const calls = chat.requests.slice(before);
  const checked = calls.findIndex(({ url, headers }) => url === alphaRoute + "/clients?source=account"
    && headers["x-forge-subscriber-token"] === subscriberToken);
  assert.ok(checked >= 0);
  assert.ok(calls.findIndex(({ method, url }) => method === "POST" && url === alphaRoute + "/agents") > checked);
  assert.deepEqual(chat.alpha.creates.map(({ credentialSource, workspace }) => [credentialSource, workspace]), [
    ["account", { kind: "checkout", repository: { source: target.sourceId, path: target.path } }],
  ]);
  assert.deepEqual(chat.beta.creates, []);
}

async function openAccountBookmark(page, bookmark) {
  await signIn(page);
  await page.getByText("This chat is no longer available.", { exact: true }).waitFor();
  assert.equal(page.url(), bookmark);
  assert.equal(await page.getByRole("region", { name: "Transcript" }).count(), 0);
  await connectSubscriber(page);
  await transcript(page, "Transcript from Alpha worktree").waitFor();
  await transcript(page, "Reply from Alpha worktree").waitFor();
}

async function switchHistory(page, url) {
  await page.getByRole("button", { name: new RegExp(`claude code · same · Alpha · ${betaId}`, "i") }).click();
  await transcript(page, "Transcript from Beta worktree").waitFor();
  assert.equal(page.url(), `${url}/#chat/${betaId}/${sharedId}`);
  await page.getByRole("button", { name: /gemini · same/ }).click();
  await transcript(page, "Transcript from Legacy worktree").waitFor();
  assert.equal(page.url(), `${url}/#chat/default/${sharedId}`);
  await page.goBack();
  await transcript(page, "Transcript from Beta worktree").waitFor();
  await page.goBack();
  await transcript(page, "Transcript from Alpha worktree").waitFor();
}

async function reconnect(page, chat) {
  const before = chat.requests.length;
  chat.alpha.setOnline(false);
  await page.getByText("This machine is offline. Reconnecting…", { exact: true }).waitFor();
  await newChat(page);
  await pickMachine(page, `Alpha · ${alphaId}`);
  await page.getByText("This machine is offline. Refresh readiness after it reconnects.", { exact: true }).waitFor();
  await pickMachine(page, `Alpha · ${betaId}`);
  await clientOption(page, "Claude Code").waitFor();
  await page.getByRole("button", { name: "Back to chat" }).click();
  const after = chat.alpha.events.length;
  chat.alpha.append("input_request", { requestId: "question", requestKind: "question", text: "Which test?" });
  chat.alpha.setOnline(true);
  await transcript(page, "Which test?").waitFor();
  await page.getByRole("textbox", { name: "Answer", exact: true }).fill("Unit tests");
  await page.getByRole("button", { name: "Answer", exact: true }).click();
  await transcript(page, "Unit tests").waitFor();
  await sendMessage(page, "After the reconnect");
  assert.deepEqual(chat.alpha.answers, [{ text: "Unit tests" }]);
  assert.deepEqual(chat.alpha.messages, ["From the first page", "After the reconnect"]);
  const calls = chat.requests.slice(before);
  assert.ok(calls.some(({ url }) => url === `${alphaRoute}/agents/${sharedId}/stream?after=${after}`));
  assert.ok(calls.some(({ url, headers }) => url === `${alphaRoute}/agents/${sharedId}/inputs/question`
    && headers["x-forge-subscriber-token"] === subscriberToken));
  assert.equal(await transcript(page, "Transcript from Alpha worktree").count(), 1);
}

async function signIn(page, token = chatToken) {
  await page.getByLabel("Chat service token").fill(token);
  await page.getByRole("button", { name: "Open chats" }).click();
}

async function connectSubscriber(page) {
  await page.getByRole("button", { name: "Connect Forge subscriber" }).click();
  await submitSubscriber(page, subscriberToken);
  await page.getByRole("button", { name: "Disconnect Forge subscriber" }).waitFor();
}

async function submitSubscriber(page, token) {
  await page.getByLabel("Forge subscriber token").fill(token);
  await page.getByRole("button", { name: "Connect subscriber" }).click();
}

async function newChat(page) {
  if (await page.getByRole("heading", { name: "Start a new chat" }).count() === 0) {
    await page.getByRole("button", { name: "New chat", exact: true }).click();
  }
  return page.getByRole("button", { name: /^Machine/ });
}

async function pickMachine(page, label) {
  await page.getByRole("button", { name: /^Machine/ }).click();
  await page.getByRole("region", { name: "Machine selector" }).getByRole("option", { name: new RegExp(label) }).click();
}

function clientOption(page, label) {
  return page.getByRole("button", { name: `Model: ${label}` });
}

function transcript(page, text) {
  return page.getByRole("region", { name: "Transcript" }).getByText(text, { exact: true });
}

async function sendMessage(page, text) {
  await page.getByRole("textbox", { name: "Message", exact: true }).fill(text);
  await Promise.all([
    page.waitForResponse(response => response.url().endsWith("/messages") && response.ok()),
    page.getByRole("button", { name: "Send", exact: true }).click(),
  ]);
}

test("keyboard users can read a live transcript, answer permissions and manage a default chat", async t => {
  const { url, chat } = await startFixture(t, machineChatFixture());
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 320, height: 640 } });
  page.setDefaultTimeout(5_000);
  const bookmark = url + "/#chat/default/" + sharedId;
  await page.goto(bookmark);
  await signIn(page);
  await transcript(page, "Transcript from Legacy worktree").waitFor();
  await page.getByRole("button", { name: "Chat sessions" }).click();
  const navigation = page.getByRole("navigation", { name: "Chat sessions" });
  const selected = navigation.getByRole("button", { name: /gemini · same/ });
  assert.equal(await selected.getAttribute("aria-current"), "page");
  await selected.press("Enter");
  const region = page.getByRole("region", { name: "Transcript" });
  await region.focus();
  await assertFocus(region);
  const composer = page.getByLabel("Message", { exact: true });
  await composer.focus();
  await assertFocus(composer);
  await composer.fill("Keep my draft");
  chat.legacy.append("tool_call", { toolId: "read", toolName: "Read", input: "README" });
  const activity = region.locator("summary");
  await activity.press("Enter");
  chat.legacy.append("tool_result", { toolId: "read", text: "read complete" });
  await region.getByText("read complete", { exact: true }).waitFor();
  assert.equal(await composer.inputValue(), "Keep my draft");
  chat.legacy.append("input_request", { requestId: "decision", requestKind: "permission", text: "Read the file?" });
  await region.getByRole("button", { name: "Allow" }).press("Enter");
  await transcript(page, "Allowed").waitFor();
  assert.deepEqual(chat.legacy.answers, [{ allow: true }]);

  await chooseChatAction(page, "Archive");
  await page.getByText("Chat archived.").waitFor();
  await verifyArchiveRestoreStop(page, navigation, selected, composer);
  assert.equal(chat.legacy.agent.state, "stopped");
  assert.equal(chat.beta.agent.state, "idle");
  assert.equal(chat.beta.metadata.archived, undefined);
  assert.equal(page.url(), bookmark);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
  await page.getByRole("button", { name: "Sign out" }).press("Enter");
  await page.getByLabel("Chat service token").waitFor();
  assert.equal(await region.count(), 0);
});

async function verifyArchiveRestoreStop(page, navigation, selected, composer) {
  await page.getByRole("button", { name: "Chat sessions" }).click();
  assert.equal(await selected.count(), 0);
  await navigation.getByRole("button", { name: "Show archived" }).press("Enter");
  await selected.waitFor();
  await page.getByRole("button", { name: "Close sidebar" }).click();
  await chooseChatAction(page, "Restore");
  await page.getByText("Chat restored.").waitFor();
  await chooseChatAction(page, "Stop");
  await page.getByText("Stop requested.").waitFor();
  assert.ok(await composer.isDisabled());
}

async function assertFocus(control) {
  assert.ok(await control.evaluate(el => el === document.activeElement && el.matches(":focus-visible")
    && getComputedStyle(el).outlineStyle !== "none"));
}

async function chooseChatAction(page, label) {
  const trigger = page.getByRole("button", { name: "Chat actions" });
  await trigger.press("ArrowDown");
  const menu = page.getByRole("menu", { name: "Chat actions" });
  await menu.getByRole("menuitem", { name: label, exact: true }).press("Enter");
  await trigger.and(page.locator(":focus-visible")).waitFor();
}
