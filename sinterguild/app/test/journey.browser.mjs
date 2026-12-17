import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { chromium } from "playwright";
import {
  agentId, apiKey, chatToken, forgeToken, instruction, operatorToken, personal, replacementKey, reply, startFixture,
  subscribersPath, target,
} from "./fixture.mjs";
import {
  assertChatCannotOpenSetup, assertCopied, assertEnrollment, assertPhoneLayout, assertPrivate, createInvite, observeURLs,
  openClientMethod, openEntry, redeemInvite, rejectUsedInvite, reloadChats, reopenSetup, signIn,
} from "./journey-enrollment.mjs";

const phone = {
  viewport: { width: 320, height: 640 },
  isMobile: true,
  hasTouch: true,
  executablePath: process.env.CHROMIUM_EXECUTABLE,
};
const clipboard = { ...phone, permissions: ["clipboard-read", "clipboard-write"] };

test("touch onboarding reaches a repository chat and restores the selection after reopening", { timeout: 35_000 }, async t => {
  const { url, management, chat } = await startFixture(t);
  const profile = await mkdtemp(join(tmpdir(), "sinterguild-app-"));
  let context = await chromium.launchPersistentContext(profile, phone);
  t.after(async () => {
    await context.close();
    await rm(profile, { force: true, recursive: true });
  });

  const page = await openEntry(context, url);
  await signIn(page, "Management operator token", "Begin setup", operatorToken);
  await setUpRepositories(page);
  assert.deepEqual(management.attempts.map(({ name, credential }) => [name, credential]), [
    ["Work", "rejected-forge-token"], ["Work", forgeToken], ["Personal", forgeToken],
  ]);
  assert.ok(management.requests.every(({ headers }) => headers.authorization === `Bearer ${operatorToken}`));
  await configureGemini(page);

  const chatLabel = "Chat service token";
  await signIn(page, chatLabel, "Open chats", operatorToken);
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
  assert.equal(await page.getByText("New chat", { exact: true }).count(), 0);
  await signIn(page, chatLabel, "Open chats", chatToken);
  await startConversation(page, "Gemini CLI · Saved API key");
  assertCreated(chat, "gemini", "saved");
  assert.deepEqual(chat.messages, ["How do I run the tests?"]);
  assert.equal(chat.streams.size, 1, "the reply arrived while the stream was open");
  const stream = chat.requests.find(({ url }) => url === `/v1/agents/${agentId}/stream?after=0`);
  assert.equal(stream?.headers.authorization, `Bearer ${chatToken}`);
  await assertStorage(page);

  const previousManagementRequests = management.requests.length;
  await context.close();
  context = await chromium.launchPersistentContext(profile, phone);
  const reopened = await openEntry(context, url);
  await reopened.getByLabel(chatLabel).waitFor();
  assert.equal(await reopened.getByLabel("Management operator token").count(), 0);
  assert.equal(await reopened.getByText("New chat", { exact: true }).count(), 0);
  await signIn(reopened, chatLabel, "Open chats", chatToken);
  await rejectStaleChoice(reopened, chat);
  await switchGeminiKey(reopened, chat);
  await assertStorage(reopened);
  assert.deepEqual(management.requests.slice(previousManagementRequests).map(({ method, url }) => [method, url]),
    [["GET", "/v1/connections"], ["GET", "/v1/connections"]]);
  assert.equal(reopened.url(), `${url}/`);
});

async function switchGeminiKey(reopened, chat) {
  chat.setup.shared.gemini.deploymentKey = true;
  await reopenSetup(reopened);
  await clientCard(reopened, "Gemini CLI").getByText("Shared · Needs attention · Saved API key").waitFor();
  await openClientMethod(reopened, "Gemini CLI", "Use API key");
  await reopened.getByRole("button", { name: "Remove saved API key" }).tap();
  await reopened.getByText("Shared · Needs setup · Saved API key").waitFor();
  await reopened.getByRole("button", { name: "Back to chats" }).tap();
  await reopened.getByText("New chat", { exact: true }).tap();
  await assertConversationChoices(reopened);
  assert.ok(await reopened.getByRole("button", { name: "Create chat", exact: true }).isDisabled());
  await reopened.getByRole("button", { name: "Set up agent clients" }).tap();
  await openClientMethod(reopened, "Gemini CLI", "Use API key");
  await reopened.getByRole("button", { name: "Use deployment API key" }).tap();
  await reopened.getByText("Shared · Ready · Deployment API key").waitFor();
  await reopened.getByRole("button", { name: "Back to chats" }).tap();
  await reopened.getByText("New chat", { exact: true }).tap();
  assert.deepEqual(await reopened.getByLabel("Client and billing method").locator("option").allTextContents(),
    ["Gemini CLI · Deployment API key"]);
}

test("a saved connection survives an interrupted setup and repository listing can be retried", { timeout: 25_000 }, async t => {
  const { url, management } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(phone), url);
  await signIn(page, "Management operator token", "Begin setup", operatorToken);
  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
  await repositoryRow(page, target).waitFor();
  assert.equal(await page.evaluate(() => localStorage.length), 0);

  await page.route("**/api/management/v1/repositories", route => route.fulfill({ status: 503 }), { times: 1 });
  await page.reload();
  await signIn(page, "Management operator token", "Begin setup", operatorToken);
  await page.getByRole("alert").getByText("Could not load repositories.", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Access token").count(), 0);

  const retry = page.getByRole("button", { name: "Reload repositories" });
  await assertPhoneLayout(page, retry);
  await retry.tap();
  await repositoryRow(page, target).tap();
  await page.getByRole("button", { name: "Confirm selection" }).tap();
  await page.getByRole("heading", { name: "Set up agent clients" }).waitFor();
  assert.equal(management.attempts.length, 1);
});

test("subscription setup auto-provisions a subscriber for Codex sign-in and account billing", { timeout: 35_000 }, async t => {
  const { url, chat } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(clipboard), url);
  const urls = observeURLs(page);
  await signIn(page, "Management operator token", "Begin setup", operatorToken);
  await setUpRepositories(page);

  assert.equal(await page.getByRole("button", { name: "Create subscriber invite", exact: true }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "Connect Forge subscriber", exact: true }).count(), 0);
  await page.getByRole("button", { name: "Subscriber access", exact: true }).waitFor();
  assert.ok(chat.requests.every(({ url: reqUrl }) => !reqUrl.includes("source=account")));

  Object.assign(chat.setup.shared.codex, { source: "environment", state: "ready", deploymentKey: true });
  await page.getByRole("button", { name: "Refresh readiness" }).tap();
  await clientCard(page, "Codex").getByText("Shared · Ready · Deployment API key").waitFor();

  await openClientMethod(page, "Codex", "Use subscription");
  const expectedToken = "fixture-subscriber-auto-subscriber-1";
  const token = await assertCopied(page, "Forge subscriber token", "Copy subscriber token", expectedToken);
  await assertPhoneLayout(
    page,
    page.getByLabel("Forge subscriber token"),
    page.getByRole("button", { name: "Copy subscriber token", exact: true }),
  );
  await completeNativeSignIn(page, chat);
  await page.getByRole("button", { name: "Continue to chat sign-in" }).tap();
  assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
  await signIn(page, "Chat service token", "Open chats", chatToken);
  await startConversation(page, "Codex · Provider account", ["Codex · Deployment API key", "Codex · Provider account"]);
  assertCreated(chat, "codex", "account");
  await assertStorage(page);
  const native = chat.requests.filter(({ url }) => url.includes("/sign-in"));
  assert.ok(native.length >= 5);
  assert.ok(native.every(({ headers }) => headers.authorization === `Bearer ${operatorToken}`
    && headers["x-forge-subscriber-token"] === token));
  const agents = chat.requests.filter(({ url }) => url.startsWith("/v1/agents"));
  assert.ok(agents.every(({ headers }) => headers.authorization === `Bearer ${chatToken}`
    && headers["x-forge-subscriber-token"] === token));
  assert.ok(chat.requests.filter(({ url }) => url === "/v1/chat-metadata")
    .every(({ headers }) => headers["x-forge-subscriber-token"] === undefined));
  assert.ok(!(await page.locator(".transcript").innerText()).includes("FIXTURE-CODE"));
  await reloadChats(page);
  await page.getByRole("button", { name: "Connect Forge subscriber" }).tap();
  await reopenAccountChat(page, chat, token);
  assert.deepEqual(chat.enrollment.requests, [
    { url: subscribersPath, bearer: `Bearer ${operatorToken}`, body: {}, proof: undefined },
  ]);
  await assertPrivate(page, urls, token, forgeToken);
});

test("a chat recipient can redeem a copied invite and reconnect with the saved token", { timeout: 35_000 }, async t => {
  const { url, management, chat } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const operator = await openEntry(await browser.newContext(clipboard), url);
  const operatorURLs = observeURLs(operator);
  await signIn(operator, "Management operator token", "Begin setup", operatorToken);
  await setUpRepositories(operator);
  const { origins } = await operator.context().storageState();
  const page = await openEntry(await browser.newContext({ ...clipboard, storageState: { origins, cookies: [] } }), url);
  const urls = observeURLs(page);
  const subscriberId = "chat-recipient";
  const expectedToken = "fixture-subscriber-chat-recipient";
  // Give the chat recipient a ready provider account without running provider sign-in.
  chat.setup.readySubscribers.add(expectedToken);
  const inviteCode = await createInvite(operator, subscriberId);
  const recipientRequests = chat.requests.length;
  await signIn(page, "Chat service token", "Open chats", chatToken);
  const token = await redeemInvite(page, inviteCode, "chat");
  assert.equal(token, expectedToken);
  await startConversation(page, "Codex · Provider account");
  assertCreated(chat, "codex", "account");
  await assertChatCannotOpenSetup(page);
  const denied = management.requests.at(-1);
  assert.equal(denied?.url, "/v1/connections");
  assert.equal(denied?.headers.authorization, `Bearer ${chatToken}`);
  assert.equal(chat.setup.mutations.length, 0);
  const beforeReload = chat.requests.length;
  await reloadChats(page);
  assert.ok(chat.requests.slice(beforeReload).every(({ headers }) => headers["x-forge-subscriber-token"] === undefined));
  await rejectUsedInvite(page, inviteCode, token);
  assert.equal(await page.getByLabel("Forge subscriber token").inputValue(), "");
  await reopenAccountChat(page, chat, token);
  assertEnrollment(chat, subscriberId, inviteCode, "chat", 1);
  assert.ok(chat.requests.slice(recipientRequests).every(({ headers }) => headers.authorization === `Bearer ${chatToken}`));
  const create = chat.requests.find(({ method, url }) => method === "POST" && url === "/v1/agents");
  assert.equal(create?.headers["x-forge-subscriber-token"], token);
  await assertPrivate(operator, operatorURLs, inviteCode, token, forgeToken);
  await assertPrivate(page, urls, inviteCode, token, forgeToken);
});

async function reopenAccountChat(page, chat, token) {
  const requests = chat.requests.length;
  const mutations = chat.setup.mutations.length;
  await signIn(page, "Forge subscriber token", "Connect subscriber", "invalid-subscriber");
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
  await signIn(page, "Forge subscriber token", "Connect subscriber", token);
  await page.getByRole("button", { name: /codex · fixture-/ }).tap();
  await page.locator(".transcript").getByText(reply, { exact: true }).waitFor();
  const stream = chat.requests.slice(requests).find(({ url }) => url === `/v1/agents/${agentId}/stream?after=0`);
  assert.equal(stream?.headers["x-forge-subscriber-token"], token);
  await page.getByRole("button", { name: "Disconnect Forge subscriber" }).tap();
  await page.getByText("No active chats.").waitFor();
  assert.equal(await page.locator(".transcript").count(), 0);
  assert.equal(chat.setup.mutations.length, mutations);
  assert.ok(chat.requests.slice(requests).every(({ headers }) => headers.authorization === `Bearer ${chatToken}`));
  await assertStorage(page);
}

async function configureGemini(page) {
  const gemini = clientCard(page, "Gemini CLI");
  const claude = clientCard(page, "Claude Code");
  const next = page.getByRole("button", { name: "Continue to chat sign-in" });
  await gemini.getByText("Shared · Needs setup · Deployment API key").waitFor();
  await claude.getByText("Shared · Needs attention · Deployment API key").waitFor();
  await clientCard(page, "Antigravity").getByText("Unavailable", { exact: true }).waitFor();
  assert.ok(await next.isDisabled());

  await page.getByRole("button", { name: "Set up Claude Code", exact: true }).tap();
  await page.getByText("Deployment API key configured", { exact: true }).waitFor();
  await page.getByText(/private terminal running Claude Code.*Set up an API key/).waitFor();
  assert.ok(await page.getByRole("button", { name: "Use subscription", exact: true }).isDisabled());
  await page.getByRole("button", { name: "Back to clients", exact: true }).tap();

  await page.getByRole("button", { name: "Set up Codex", exact: true }).tap();
  await page.getByText("Deployment API key not configured", { exact: true }).waitFor();
  assert.ok(await page.getByRole("button", { name: "Use subscription", exact: true }).isEnabled());
  await page.getByRole("button", { name: "Back to clients", exact: true }).tap();

  const selectGemini = page.getByRole("button", { name: "Set up Gemini CLI", exact: true });
  await assertPhoneLayout(page, selectGemini, next);
  await selectGemini.tap();
  await page.getByText("This deployment has no private Google sign-in channel. Set up an API key instead.").waitFor();
  assert.ok(await page.getByRole("button", { name: "Use subscription", exact: true }).isDisabled());
  const useApiKey = page.getByRole("button", { name: "Use API key", exact: true });
  await assertPhoneLayout(page, useApiKey);
  await useApiKey.tap();

  const key = page.getByLabel("Gemini CLI API key");
  const verify = page.getByRole("button", { name: "Verify API key" });
  await assertPhoneLayout(page, key, verify, next);
  await key.fill("rejected-fixture-key");
  await verify.tap();
  await page.getByRole("alert").getByText(/The API key was not accepted/).waitFor();
  assert.equal(await key.inputValue(), "");
  assert.equal(await page.getByText("rejected-fixture-key", { exact: true }).count(), 0);
  await key.fill(apiKey);
  await verify.tap();
  await page.getByRole("status").getByText(/API key verified/).waitFor();
  for (const value of [apiKey, replacementKey]) {
    await key.fill(value);
    await page.getByRole("button", { name: "Save or replace API key" }).tap();
    await page.getByRole("status").getByText(/API key saved/).waitFor();
    assert.equal(await key.inputValue(), "");
  }
  await page.getByText("Shared · Ready · Saved API key").waitFor();
  await next.tap();
}

async function rejectStaleChoice(page, chat) {
  const create = await newConversation(page);
  chat.setup.shared.gemini.state = "needs_attention";
  await create.tap();
  await page.getByText(/billing method is no longer ready/).waitFor();
  assert.equal(chat.creates.length, 1);
}

async function completeNativeSignIn(page, chat) {
  const retry = page.getByRole("button", { name: "Retry provider sign-in" });
  const check = page.getByRole("button", { name: "Check sign-in", exact: true });
  await page.getByRole("button", { name: "Start provider sign-in" }).tap();
  await page.getByText(instruction, { exact: true }).waitFor();
  const codeField = page.getByLabel("One-time code", { exact: true });
  assert.equal(await codeField.inputValue(), "FIXTURE-CODE");
  const copyCode = page.getByRole("button", { name: "Copy one-time code", exact: true });
  await assertPhoneLayout(page, codeField, copyCode, check, page.getByRole("button", { name: "Cancel sign-in" }));
  await copyCode.tap();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "FIXTURE-CODE");
  await page.getByRole("status").getByText(/Provider sign-in is pending/).waitFor();
  assert.ok(await page.getByRole("button", { name: "Continue to chat sign-in" }).isEnabled());
  assert.equal(await page.locator(".native-instruction b").count(), 0);
  await page.route("**/api/setup/v1/clients/codex/sign-in", route => route.fulfill({ status: 501 }), { times: 1 });
  await check.tap();
  await page.getByRole("alert").getByText(/device code login.*use an API key/).waitFor();
  assert.equal(await page.getByText(instruction, { exact: true }).count(), 0);
  assert.equal(await codeField.count(), 0);
  await page.getByRole("button", { name: "Back to methods", exact: true }).tap();
  assert.ok(await page.getByRole("button", { name: "Use API key", exact: true }).isEnabled());
  await page.getByRole("button", { name: "Use subscription", exact: true }).tap();
  await page.getByRole("button", { name: "Start provider sign-in" }).tap();
  await page.getByRole("button", { name: "Cancel sign-in" }).tap();
  await page.getByRole("status").getByText(/sign-in was cancelled/).waitFor();
  assert.equal(await codeField.count(), 0);
  await retry.tap();
  chat.setup.nextPhase = "expired";
  await page.getByRole("alert").getByText(/sign-in expired/).waitFor();
  await retry.tap();
  chat.setup.nextPhase = "denied";
  await check.tap();
  await page.getByRole("alert").getByText(/provider denied sign-in/).waitFor();
  await retry.tap();
  chat.setup.nextPhase = "completed";
  await check.tap();
  await page.getByText("Account · Ready · Provider account").waitFor();
  assert.equal(await page.getByText(instruction, { exact: true }).count(), 0);
  assert.equal(await codeField.count(), 0);
}

function clientCard(page, name) {
  return page.getByRole("region", { name, exact: true });
}

async function assertStorage(page) {
  assert.deepEqual(await page.evaluate(() => [Object.values(localStorage).map(value => JSON.parse(value)), sessionStorage.length]),
    [[[personal, target]], 0]);
}

function assertCreated(chat, client, credentialSource) {
  assert.deepEqual(chat.creates.map(spec => [spec.client, spec.credentialSource, spec.workspace]), [
    [client, credentialSource, { kind: "checkout", repository: { source: target.sourceId, path: target.path } }],
  ]);
}

async function setUpRepositories(page) {
  const forge = page.getByRole("combobox", { name: "Forge", exact: true });
  const token = page.getByLabel("Access token");
  const name = page.getByLabel("Connection name (optional)");
  const connect = page.getByRole("button", { name: "Connect forge", exact: true });
  await name.fill("Work");
  await token.fill("rejected-forge-token");
  await assertPhoneLayout(page, forge, page.getByLabel("Host (optional)"), name, token, connect);
  await connect.tap();
  await page.getByRole("alert").getByText(/The forge rejected/).waitFor();
  assert.equal(await name.inputValue(), "Work");
  assert.equal(await token.inputValue(), "");
  await token.fill(forgeToken);
  await connect.tap();

  await addAnotherConnection(page);
  const confirm = page.getByRole("button", { name: "Confirm selection", exact: true });
  for (const repository of [personal, target]) {
    const row = repositoryRow(page, repository);
    await row.waitFor();
    await assertPhoneLayout(page, row);
    await row.tap();
    assert.ok(await row.getByRole("checkbox").isChecked());
  }
  await assertPhoneLayout(page, confirm);
  await confirm.tap();
}

async function addAnotherConnection(page) {
  const add = page.getByRole("button", { name: "Add a forge connection" });
  await add.waitFor();
  await assertPhoneLayout(page, add);
  await add.tap();
  const back = page.getByRole("button", { name: "Back to repositories" });
  await assertPhoneLayout(page, back);
  await back.tap();
  await repositoryRow(page, target).waitFor();
  await add.tap();
  await page.getByLabel("Connection name (optional)").fill("Personal");
  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
}

function repositoryRow(page, { path, sourceId }) {
  return page.locator("label").filter({ hasText: `Source ${sourceId}` }).filter({ hasText: path });
}

async function assertConversationChoices(page) {
  const repositories = page.getByRole("group", { name: "Repository", exact: true });
  await repositories.waitFor();
  assert.equal(await repositories.getByRole("radio").count(), 2);
  for (const { sourceId, path } of [personal, target]) {
    const radio = page.getByRole("radio", { name: `${path} Connection ${sourceId}`, exact: true });
    await assertPhoneLayout(page, repositories.locator("label").filter({ has: radio }));
  }
  assert.ok(await page.locator(".sidebar").evaluate(sidebar => sidebar.scrollWidth === sidebar.clientWidth));
  assert.equal(await page.getByLabel("Source", { exact: true }).count(), 0);
  return repositories;
}

async function newConversation(page) {
  const newChat = page.getByText("New chat", { exact: true });
  await newChat.waitFor();
  await assertPhoneLayout(page, newChat);
  await newChat.tap();
  const repositories = await assertConversationChoices(page);
  const create = page.getByRole("button", { name: "Create chat", exact: true });
  await assertPhoneLayout(page, create);
  await repositories.getByText(`Connection ${target.sourceId}`, { exact: true }).tap();
  assert.ok(await repositories.getByRole("radio", { name: `${target.path} Connection ${target.sourceId}` }).isChecked());
  return create;
}

async function startConversation(page, billingChoice, choices = [billingChoice]) {
  const create = await newConversation(page);
  const client = page.getByRole("combobox", { name: "Client and billing method" });
  assert.deepEqual(await client.locator("option").allTextContents(), choices);
  await client.selectOption({ label: billingChoice });
  assert.equal(await client.locator("option:checked").textContent(), billingChoice);
  await assertPhoneLayout(page, client);
  await create.tap();
  const message = page.getByRole("textbox", { name: "Message", exact: true });
  const send = page.getByRole("button", { name: "Send", exact: true });
  await message.waitFor();
  await assertPhoneLayout(page, message, send);
  await message.tap();
  await message.fill("How do I run the tests?");
  await send.tap();
  await page.locator(".transcript").getByText(reply, { exact: true }).waitFor();
  await assertPhoneLayout(page, message, send);
}
