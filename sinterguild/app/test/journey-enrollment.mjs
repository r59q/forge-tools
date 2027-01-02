import assert from "node:assert/strict";
import { chatToken, invitesPath, operatorToken, redeemPath } from "./fixture.mjs";

export async function selectSubscriberMenu(page, name) {
  await action(page, "Subscriber access").tap();
  await page.getByRole("menuitem", { name, exact: true }).tap();
}

export async function createInvite(page, subscriberId) {
  await selectSubscriberMenu(page, "Create subscriber invite");
  await page.getByLabel("Stable subscriber ID").fill(subscriberId);
  const { inviteCode } = await submitEnrollment(page, "Create invite", `/api/setup${invitesPath}`);
  const code = await assertCopied(page, "Invite code", "Copy invite code", inviteCode);
  await Promise.all([
    page.waitForResponse(reply => new URL(reply.url()).pathname === "/api/setup/v1/clients" && reply.ok()),
    action(page, "Back to client setup").tap(),
  ]);
  return code;
}

export async function redeemInvite(page, inviteCode, origin) {
  await enterCode(page, inviteCode, origin);
  const { subscriberToken } = await submitEnrollment(page, "Redeem invite", `/api/${origin}${redeemPath}`);
  const saved = await assertCopied(page, "Forge subscriber token", "Copy subscriber token", subscriberToken);
  await action(page, origin === "chat" ? "Continue to chats" : "Continue to client setup").tap();
  if (origin === "chat") {
    await action(page, "Disconnect Forge subscriber").waitFor();
  } else {
    await action(page, "Subscriber access").waitFor();
  }
  assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
  return saved;
}

export async function rejectUsedInvite(page, inviteCode, token) {
  await enterCode(page, inviteCode, "chat");
  const [response] = await Promise.all([
    page.waitForResponse(reply => new URL(reply.url()).pathname === `/api/chat${redeemPath}`),
    action(page, "Redeem invite").tap(),
  ]);
  assert.equal(response.status(), 400);
  const error = page.getByRole("alert").getByText(/Could not redeem the invite/);
  await error.waitFor();
  assert.ok(!(await error.innerText()).includes(inviteCode));
  assert.ok(!(await error.innerText()).includes(token));
  assert.equal(await page.getByLabel("Invite code").inputValue(), "");
  await action(page, "Back to subscriber connection").tap();
}

export function assertEnrollment(chat, subscriberId, inviteCode, origin, reuses = 0) {
  const create = enrollmentRequest(invitesPath, operatorToken, { subscriberId });
  const redeem = enrollmentRequest(redeemPath, origin === "chat" ? chatToken : operatorToken, { inviteCode });
  assert.deepEqual(chat.enrollment.requests, [create, ...Array(1 + reuses).fill(redeem)]);
}

export function observeURLs(page) {
  const urls = [];
  page.on("request", request => urls.push(request.url()));
  page.on("framenavigated", frame => urls.push(frame.url()));
  return urls;
}

export async function assertPrivate(page, urls, ...secrets) {
  const persisted = await page.context().storageState({ indexedDB: true });
  const session = await page.evaluate(() => JSON.stringify(Object.entries(sessionStorage)));
  const alerts = await page.getByRole("alert").allTextContents();
  for (const secret of [operatorToken, chatToken, ...secrets]) {
    assert.ok([...urls, page.url(), JSON.stringify(persisted), session, ...alerts].every(value => !value.includes(secret)));
  }
}

async function enterCode(page, inviteCode, origin) {
  if (origin === "setup") await selectSubscriberMenu(page, "Connect Forge subscriber");
  else await action(page, "Connect Forge subscriber").tap();
  await action(page, "Redeem invite").tap();
  await page.getByLabel("Invite code").fill(inviteCode);
}

async function submitEnrollment(page, actionName, path) {
  const [response] = await Promise.all([
    page.waitForResponse(reply => new URL(reply.url()).pathname === path),
    action(page, actionName).tap(),
  ]);
  assert.equal(response.status(), 200);
  assert.equal(response.headers()["cache-control"], "no-store");
  assert.match(response.headers()["content-type"], /^application\/json\b/);
  return response.json();
}

export async function assertCopied(page, label, name, expected) {
  const value = page.getByLabel(label);
  await value.waitFor();
  assert.equal(await value.inputValue(), expected);
  const copy = action(page, name);
  await copy.tap();
  await copy.locator("..").getByRole("status").getByText("Copied to clipboard.").waitFor();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  assert.equal(copied, expected);
  return copied;
}

export async function assertPhoneLayout(page, ...controls) {
  assert.deepEqual(await page.evaluate(() => [
    document.documentElement.clientWidth,
    document.documentElement.scrollWidth,
  ]), [320, 320]);
  for (const control of controls) {
    const box = await settledBoundingBox(page, control);
    assert.ok(
      fitsPhoneControl(box),
      `Control box out of 320px phone bounds or <44px tall: ${JSON.stringify(box)}`,
    );
  }
}

function fitsPhoneControl(box) {
  return Boolean(box && box.height >= 44 && box.x >= 0 && box.x + box.width <= 320);
}

async function settledBoundingBox(page, control) {
  const deadline = Date.now() + 1_000;
  let box = await control.boundingBox();
  while (Date.now() < deadline && !fitsPhoneControl(box)) {
    await page.waitForTimeout(25);
    box = await control.boundingBox();
  }
  return box;
}

export async function openClientMethod(page, clientName, methodAction) {
  await action(page, `Set up ${clientName}`).tap();
  await action(page, methodAction).tap();
}

export async function openEntry(context, url) {
  const page = context.pages()[0] ?? await context.newPage();
  page.setDefaultTimeout(5_000);
  await page.goto(url);
  return page;
}

export async function signIn(page, label, actionName, token) {
  const field = page.getByLabel(label);
  const button = action(page, actionName);
  await field.fill(token);
  await assertPhoneLayout(page, field, button);
  await button.tap();
}

export async function assertChatCannotOpenSetup(page) {
  await action(page, "Setup").tap();
  await signIn(page, "Management operator token", "Open setup", chatToken);
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
}

export async function reopenSetup(page) {
  await assertChatCannotOpenSetup(page);
  await signIn(page, "Management operator token", "Open setup", operatorToken);
  await page.getByRole("heading", { name: /^AI providers for / }).waitFor();
}

export async function reloadChats(page) {
  await page.reload();
  await signIn(page, "Chat service token", "Open chats", chatToken);
  await page.getByText("Chat access expired.").waitFor();
  await action(page, "Connect Forge subscriber").waitFor();
}

function enrollmentRequest(url, bearer, body) {
  return { url, bearer: `Bearer ${bearer}`, body, proof: undefined };
}

function action(page, name) {
  return page.getByRole("button", { name, exact: true });
}
