import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { chatToken, forgeToken, operatorToken, startFixture, target } from "./fixture.mjs";
import { assertCopied, assertPrivate, observeURLs } from "./journey-enrollment.mjs";
import { alphaId, betaId, deviceCode, machineChatFixture, sharedId } from "./machine-chat-fixture.mjs";

test("two paired Codex machines keep separate chats through reopening and reconnect", { timeout: 45_000 }, async t => {
  const { url, chat } = await startFixture(t, machineChatFixture({ pairing: true }));
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const operator = await browser.newContext({ hasTouch: true, permissions: ["clipboard-read", "clipboard-write"] });
  const { page, urls } = await openPage(operator, url);
  await openMachineSetup(page);
  const provisionedToken = await pairMachine(page, chat, alphaId, "Build machine", { expectProvision: true });
  await pairMachine(page, chat, betaId, "Review machine", { retry: true });
  assert.equal(chat.provisions.length, 1);

  await action(page, "Next: AI providers").click();
  await action(page, "Open SinterGuild").click();
  await signIn(page, "Chat service token", "Open chats", chatToken);
  const build = { id: alphaId, machine: chat.machines.get(alphaId), message: "Run the build tests" };
  const review = { id: betaId, machine: chat.machines.get(betaId), message: "Review the release notes" };
  const buildAddress = await createChat(page, url, build);
  await answerQuestion(page, build.machine);
  const reviewAddress = await createChat(page, url, review);
  assert.notEqual(buildAddress, reviewAddress);

  const fresh = await browser.newContext();
  assert.deepEqual(await fresh.storageState(), { cookies: [], origins: [] });
  const reopenedBuild = await reopenChat(fresh, buildAddress, build, review, provisionedToken);
  const reopenedReview = await reopenChat(fresh, reviewAddress, review, build, provisionedToken);
  await reconnect(reopenedBuild.page, reopenedReview.page, chat, build, review, provisionedToken);
  assert.equal(reopenedBuild.page.url(), buildAddress);
  assert.equal(reopenedReview.page.url(), reviewAddress);
  assert.deepEqual(chat.legacy.creates, []);

  const deviceCodes = [deviceCode(build.machine), deviceCode(review.machine)];
  const secrets = [forgeToken, provisionedToken, ...chat.pairings.codes, ...deviceCodes];
  await assertPrivate(page, urls, ...secrets);
  await assertPrivate(reopenedBuild.page, reopenedBuild.urls, ...secrets);
  await assertPrivate(reopenedReview.page, reopenedReview.urls, ...secrets);
});

async function openMachineSetup(page) {
  await signIn(page, "Management operator token", "Begin setup", operatorToken);
  await signIn(page, "Access token", "Connect forge", forgeToken);
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await action(page, "Next: Machines").click();
}

async function pairMachine(page, chat, id, name, { retry = false, expectProvision = false } = {}) {
  await page.getByLabel("Machine name").fill(name);
  await page.getByRole("checkbox", { name: target.sourceId, exact: true }).check();
  await action(page, "Generate instructions").click();
  const row = page.locator(".machine-row").filter({ has: page.getByRole("heading", { name, exact: true }) });
  await row.getByText("Waiting for machine", { exact: true }).waitFor();
  assert.deepEqual(chat.machines.get(id).connectionIds, [target.sourceId]);
  assert.equal(await action(row, "Open client setup").count(), 0);
  const firstCode = await copySetup(page, chat, id);
  let code = firstCode;
  if (retry) {
    chat.pairings.expire(id);
    await row.getByText("Pairing expired", { exact: true }).waitFor();
    assert.equal(await page.getByLabel("Enrollment code").count(), 0);
    await action(row, "Retry pairing").click();
    await row.getByText("Waiting for machine", { exact: true }).waitFor();
    code = await copySetup(page, chat, id);
    assert.notEqual(code, firstCode);
  }
  chat.pairings.connect(id, code);
  await row.getByText("Connected", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Enrollment code").count(), 0);
  await action(row, "Open client setup").click();
  await page.getByRole("heading", { name: `AI providers for ${name}` }).waitFor();
  const token = await approveCodex(page, chat.machines.get(id), expectProvision);
  await action(page, "Back to machines").click();
  assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
  return token;
}

async function copySetup(page, chat, id) {
  const sinterGuildUrl = new URL("/", page.url()).href;
  await page.getByText(/Docker Engine with the Docker Compose v2 plugin/).waitFor();
  const compose = await page.getByLabel("Compose file").inputValue();
  const commands = await page.getByLabel("Commands").inputValue();
  assert.ok(compose.startsWith(`name: sinterguild-${id}\n`));
  assert.ok(commands.includes(`docker compose -p sinterguild-${id}`));
  await assertCopied(page, "Compose file", "Copy compose file", compose);
  await assertCopied(page, "Commands", "Copy commands", commands);
  await assertCopied(page, "SinterGuild URL", "Copy SinterGuild URL", sinterGuildUrl);
  const code = chat.pairings.codes.at(-1);
  assert.ok(code.includes(id));
  return assertCopied(page, "Enrollment code", "Copy enrollment code", code);
}

async function approveCodex(page, machine, expectProvision) {
  const codex = page.getByRole("region", { name: "Codex", exact: true });
  if (!expectProvision) await codex.getByText("Account · Needs setup · Provider account", { exact: true }).waitFor();
  await action(codex, "Set up Codex").click();
  await action(page, "Use subscription").click();
  let token;
  if (expectProvision) {
    await page.getByText("Save subscriber token for later sessions (optional)").click();
    token = await assertCopied(page, "Forge subscriber token", "Copy subscriber token", "fixture-subscriber-paired-subscriber-1");
  } else {
    await action(page, "Start provider sign-in").waitFor();
    assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
  }
  await action(page, "Start provider sign-in").click();
  await page.getByText(`Approve synthetic Codex device code ${deviceCode(machine)}.`, { exact: true }).waitFor();
  assert.equal(machine.signInStarted, true);
  machine.accountReady = true;
  await action(page, "Check sign-in").click();
  await page.getByText("Account · Ready · Provider account", { exact: true }).waitFor();
  return token;
}

async function createChat(page, url, { id, machine, message }) {
  const newChatButton = page.getByRole("button", { name: "New chat", exact: true });
  if (await page.getByRole("heading", { name: "Start a new chat" }).count() === 0) await newChatButton.click();
  await page.getByRole("button", { name: /^Machine/ }).click();
  await page.getByRole("region", { name: "Machine selector" }).getByRole("option", { name: new RegExp(machine.name) }).click();
  await page.getByRole("button", { name: `Machine: ${machine.name}` }).waitFor();
  await page.getByRole("button", { name: "Model: Codex" }).waitFor();
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: new RegExp(target.path) }).click();
  await action(page, "Create chat").click();
  await transcript(page, `Transcript from ${machine.worktree}`).waitFor();
  assert.equal(page.url(), `${url}/#chat/${id}/${sharedId}`);
  assert.equal(machine.streams.size, 1);
  await sendMessage(page, message);
  await transcript(page, message).waitFor();
  await transcript(page, `Reply from ${machine.worktree}`).waitFor();
  assert.deepEqual(machine.messages, [message]);
  assert.deepEqual(machine.creates.map(({ client, credentialSource, workspace }) => [client, credentialSource, workspace]), [
    ["codex", "account", { kind: "checkout", repository: { source: target.sourceId, path: target.path } }],
  ]);
  return page.url();
}

async function answerQuestion(page, machine) {
  machine.append("input_request", { requestId: "question", requestKind: "question", text: "Which test suite?" });
  await transcript(page, "Which test suite?").waitFor();
  await page.getByRole("textbox", { name: "Answer", exact: true }).fill("Unit tests");
  await action(page, "Answer").click();
  await transcript(page, "Unit tests").waitFor();
  assert.deepEqual(machine.answers, [{ text: "Unit tests" }]);
}

async function reopenChat(context, address, { machine, message }, other, token) {
  const opened = await openPage(context, address);
  const { page } = opened;
  await signIn(page, "Chat service token", "Open chats", chatToken);
  await page.getByText("This chat is no longer available.", { exact: true }).waitFor();
  assert.equal(page.url(), address);
  await connectSubscriber(page, token);
  await transcript(page, `Transcript from ${machine.worktree}`).waitFor();
  await transcript(page, message).waitFor();
  await transcript(page, `Reply from ${machine.worktree}`).waitFor();
  assert.equal(await transcript(page, other.message).count(), 0);
  assert.equal(await transcript(page, `Reply from ${other.machine.worktree}`).count(), 0);
  assert.equal(page.url(), address);
  return opened;
}

async function reconnect(buildPage, reviewPage, chat, build, review, token) {
  await transcript(buildPage, "Unit tests").waitFor();
  assert.equal(await transcript(reviewPage, "Unit tests").count(), 0);
  const cursor = build.machine.events.length;
  const requests = chat.requests.length;
  build.machine.setOnline(false);
  const offline = "This machine is offline. Reconnecting…";
  await buildPage.getByText(offline, { exact: true }).waitFor();
  const reviewFollowUp = "Keep reviewing while the build machine is offline";
  await sendMessage(reviewPage, reviewFollowUp);
  await transcript(reviewPage, reviewFollowUp).waitFor();
  await transcript(reviewPage, `Reply from ${review.machine.worktree}`).nth(1).waitFor();
  assert.equal(await reviewPage.getByText(offline, { exact: true }).count(), 0);

  const recovered = "Build machine resumed";
  build.machine.append("message", { role: "assistant", text: recovered });
  build.machine.setOnline(true);
  await transcript(buildPage, recovered).waitFor();
  assert.equal(await transcript(buildPage, build.message).count(), 1);
  assert.equal(await transcript(buildPage, reviewFollowUp).count(), 0);
  assert.equal(await transcript(reviewPage, recovered).count(), 0);
  assert.ok(chat.requests.slice(requests).some(({ url, headers }) =>
    url === `/v1/chat-machines/${build.id}/agents/${sharedId}/stream?after=${cursor}`
    && headers["x-forge-subscriber-token"] === token));
  const buildFollowUp = "Continue the build after reconnecting";
  await sendMessage(buildPage, buildFollowUp);
  await transcript(buildPage, buildFollowUp).waitFor();
  await transcript(buildPage, `Reply from ${build.machine.worktree}`).nth(1).waitFor();
  assert.deepEqual(build.machine.messages, [build.message, buildFollowUp]);
  assert.deepEqual(review.machine.messages, [review.message, reviewFollowUp]);
  assert.deepEqual(review.machine.answers, []);
  for (const { machine } of [build, review]) {
    assert.equal(machine.creates.length, 1, "reopening preserved the original session");
  }
}

async function openPage(context, address) {
  const page = await context.newPage();
  page.setDefaultTimeout(7_000);
  const urls = observeURLs(page);
  await page.goto(address);
  return { page, urls };
}

async function connectSubscriber(page, token) {
  await action(page, "Connect Forge subscriber").click();
  await signIn(page, "Forge subscriber token", "Connect subscriber", token);
  await action(page, "Disconnect Forge subscriber").waitFor();
}

async function signIn(page, label, name, token) {
  await page.getByLabel(label, { exact: true }).fill(token);
  await action(page, name).click();
}

async function sendMessage(page, text) {
  await page.getByRole("textbox", { name: "Message", exact: true }).fill(text);
  await action(page, "Send").click();
}

function action(container, name) {
  return container.getByRole("button", { name, exact: true });
}

function transcript(page, text) {
  return page.getByRole("region", { name: "Transcript" }).getByText(text, { exact: true });
}
