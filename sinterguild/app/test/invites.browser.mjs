import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { setupCompleteKey } from "../src/main.ts";
import { chatToken, operatorToken, startFixture, subscriberToken } from "./fixture.mjs";
import { assertEnrollment, assertPrivate, observeURLs, redeemInvite } from "./journey-enrollment.mjs";

const subscriberId = "fixture-stable-id";
const inviteCode = "fixture-single-use-invite";
const usedCode = "fixture-used-invite";
const invites = "/v1/subscriber-invites";

test("the keyboard sign-in flow recovers from rejected access and a network failure", { timeout: 20_000 }, async t => {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(5_000);
  await page.goto(url);
  const operator = page.getByLabel("Management operator token");
  await operator.fill(chatToken);
  await operator.press("Enter");
  await page.getByRole("alert").getByText("The service did not accept this token.").waitFor();
  assert.equal(await operator.inputValue(), "");
  await page.keyboard.press("Tab");
  await assertKeyboardFocus(action(page, "Begin setup"));
  await page.keyboard.press("Tab");
  await assertKeyboardFocus(action(page, "Sign in to chat"));
  await page.keyboard.press("Enter");

  const release = Promise.withResolvers();
  t.after(() => release.resolve());
  await page.route("**/api/chat/v1/chat-metadata", async route => {
    await release.promise;
    await route.abort("failed");
  }, { times: 1 });
  const token = page.getByLabel("Chat service token");
  await token.fill(chatToken);
  await token.press("Enter");
  const pending = action(page, "Checking access…");
  await pending.waitFor();
  assert.equal(await pending.getAttribute("aria-busy"), "true");
  assert.ok(await action(page, "Setup").isDisabled());
  assert.equal(await token.inputValue(), "");
  release.resolve();
  await page.getByRole("alert").getByText("Could not reach the service. Try again.").waitFor();
  await assertKeyboardFocus(token);
  assert.equal(await action(page, "Sign out").count(), 0);
  await token.fill(chatToken);
  await token.press("Enter");
  await action(page, "Sign out").waitFor();
});

test("operators create and privately copy an invite in client setup", { timeout: 20_000 }, async t => {
  const { page, calls } = await openApp(t, [
    { status: 409, json: { message: `ID already reserved for ${inviteCode}` } },
    { json: { inviteCode } },
  ]);
  await openSetup(page);
  assert.equal(await action(page, "Create subscriber invite").count(), 0);
  assert.equal(await action(page, "Connect Forge subscriber").count(), 0);
  await selectSetupSubscriberAction(page, "Create subscriber invite");
  const id = page.getByLabel("Stable subscriber ID");
  await id.fill("invalid id");
  await id.press("Enter");
  assert.equal(await id.evaluate(field => field.validity.patternMismatch), true);
  await id.fill(subscriberId);
  await action(page, "Create invite").click();
  const error = page.getByRole("alert").getByText(/Could not create the invite/);
  await error.waitFor();
  assert.ok(!(await error.textContent()).includes(inviteCode));
  assert.equal(await page.getByLabel("Invite code").count(), 0);
  assert.equal(await id.inputValue(), subscriberId);
  await action(page, "Create invite").click();
  await assertCopy(page, "Invite code", "Copy invite code", inviteCode);
  await page.getByText(/expires in 10 minutes/).waitFor();
  await action(page, "Back to client setup").click();
  await action(page, "Subscriber access").waitFor();
  assert.equal(await page.getByLabel("Invite code").count(), 0);
  const request = enrollmentRequest("setup", operatorToken, invites, { subscriberId });
  assert.deepEqual(calls, [request, request]);
});

test("a fresh browser can redeem a chat invite before repository setup", { timeout: 20_000 }, async t => {
  const { url, management, chat } = await startFixture(t);
  chat.enableDefault();
  const issued = await fetch(`${url}/api/setup${invites}`, {
    method: "POST",
    headers: { Authorization: `Bearer ${operatorToken}`, "Content-Type": "application/json" },
    body: JSON.stringify({ subscriberId }),
  });
  assert.equal(issued.status, 200);
  const { inviteCode: code } = await issued.json();

  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage({ hasTouch: true, permissions: ["clipboard-read", "clipboard-write"] });
  page.setDefaultTimeout(5_000);
  const urls = observeURLs(page);
  await page.goto(url);
  await action(page, "Sign in to chat").click();
  await openChats(page);
  const token = await redeemInvite(page, code, "chat");
  assertEnrollment(chat, subscriberId, code, "chat");
  assert.ok(chat.requests.some(({ url, headers }) => url === "/v1/clients?source=account"
    && headers.authorization === `Bearer ${chatToken}` && headers["x-forge-subscriber-token"] === token));
  await assertPrivate(page, urls, code, token);
  assert.equal(await page.evaluate(() => localStorage.length), 0);
  await action(page, "Sign out").click();
  await action(page, "Setup").click();
  await page.getByLabel("Management operator token").waitFor();
  assert.equal(management.requests.length, 0);
});

for (const origin of ["chat", "setup"]) {
  test(`redeeming from ${origin} shows the token once and connects on return`, { timeout: 20_000 }, async t => {
    const { page, calls, chat } = await openApp(t, [{ json: { subscriberToken } }]);
    if (origin === "chat") await openChats(page);
    else await openSetup(page);
    await openRedemption(page, origin);
    await page.getByLabel("Invite code").fill(inviteCode);
    await action(page, "Redeem invite").click();
    await assertCopy(page, "Forge subscriber token", "Copy subscriber token", subscriberToken);
    const resume = origin === "chat" ? "Continue to chats" : "Continue to client setup";
    await action(page, resume).click();
    assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
    const bearer = origin === "chat" ? chatToken : operatorToken;
    assert.deepEqual(calls, [enrollmentRequest(origin, bearer, `${invites}/redeem`, { inviteCode })]);
    if (origin === "chat") {
      await action(page, "Disconnect Forge subscriber").waitFor();
      await assertDeviceSignIn(page, chat);
      await action(page, "Back to chats").click();
      await action(page, "Disconnect Forge subscriber").waitFor();
      await action(page, "Sign out").click();
      await openChats(page);
      await action(page, "Setup").click();
      await page.getByLabel("Management operator token").waitFor();
      await action(page, "Back").click();
    } else {
      await page.getByText("Account · Needs setup · Provider account").waitFor();
      await action(page, "Set up Codex").click();
      await action(page, "Use subscription").click();
      await action(page, "Start provider sign-in").waitFor();
      assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
      await selectSetupSubscriberAction(page, "Disconnect Forge subscriber");
      await page.getByRole("heading", { name: "Choose an AI provider to configure" }).waitFor();
      assert.equal(await page.getByText("Account · Needs setup · Provider account").count(), 0);
      await reconnectInSetup(page);
      await page.reload();
      await openChats(page);
    }
    await action(page, "Connect Forge subscriber").waitFor();
    assert.equal(await action(page, "Disconnect Forge subscriber").count(), 0);
    assert.ok(chat.enrollment.requests.every(({ url }) => url !== "/v1/subscribers"));
  });
}

test("subscription setup retries automatic subscriber provisioning after failure and clears the token on exit",
  { timeout: 20_000 }, async t => {
    const { page, chat } = await openApp(t, []);
    let attempts = 0;
    await page.route("**/api/setup/v1/subscribers", async route => {
      attempts += 1;
      if (attempts === 1) return route.fulfill({ status: 503, json: { message: `unavailable ${subscriberToken}` } });
      return route.fulfill({ json: { subscriberId, subscriberToken } });
    });
    await openChats(page);
    await openSetup(page);
    await action(page, "Set up Codex").click();
    await action(page, "Use subscription").click();
    const error = page.getByRole("alert").getByText(/Forge subscriber setup is unavailable/);
    await error.waitFor();
    assert.ok(!(await error.textContent()).includes(subscriberToken));
    assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
    await action(page, "Retry subscriber setup").click();
    await page.getByText("Save subscriber token for later sessions (optional)").click();
    await assertCopy(page, "Forge subscriber token", "Copy subscriber token", subscriberToken);
    await action(page, "Start provider sign-in").waitFor();
    assert.equal(attempts, 2);
    await action(page, "Back to chats").click();
    assert.equal(await page.getByLabel("Forge subscriber token").count(), 0);
    await action(page, "Disconnect Forge subscriber").waitFor();
    assert.ok(chat.requests.some(({ url, headers }) => url === "/v1/clients?source=account"
      && headers["x-forge-subscriber-token"] === subscriberToken));
  });

test("a failed redemption leaves the workspace disconnected", { timeout: 20_000 }, async t => {
  const { page, calls, chat } = await openApp(t, [{ status: 410, json: { message: `Rejected ${usedCode}` } }]);
  await openChats(page);
  await openRedemption(page, "chat");
  const code = page.getByLabel("Invite code");
  await code.fill(usedCode);
  await action(page, "Redeem invite").click();
  const error = page.getByRole("alert").getByText(/Could not redeem the invite/);
  await error.waitFor();
  assert.ok(!(await error.textContent()).includes(usedCode));
  assert.equal(await code.inputValue(), "");
  await action(page, "Back to subscriber connection").click();
  await page.getByLabel("Forge subscriber token").waitFor();
  await action(page, "Back to chats").click();
  await action(page, "Connect Forge subscriber").waitFor();
  assert.equal(await action(page, "Disconnect Forge subscriber").count(), 0);
  assert.ok(chat.requests.every(({ headers }) => !headers["x-forge-subscriber-token"]));
  assert.deepEqual(calls, [enrollmentRequest("chat", chatToken, `${invites}/redeem`, { inviteCode: usedCode })]);
});

async function assertKeyboardFocus(control) {
  assert.ok(await control.evaluate(element => element.matches(":focus-visible") && getComputedStyle(element).outlineWidth === "2px"));
}

async function reconnectInSetup(page) {
  await selectSetupSubscriberAction(page, "Connect Forge subscriber");
  await page.getByLabel("Forge subscriber token").fill(subscriberToken);
  await action(page, "Connect subscriber").click();
  await page.getByText("Account · Needs setup · Provider account").waitFor();
}

async function openApp(t, replies) {
  const { url, chat } = await startFixture(t);
  chat.enableDefault();
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  const context = await browser.newContext({ permissions: ["clipboard-read", "clipboard-write"] });
  const storage = [setupCompleteKey("sinterguild"), "1"];
  await context.addInitScript(([key, value]) => localStorage.setItem(key, value), storage);
  const page = await context.newPage();
  page.setDefaultTimeout(5_000);
  const calls = [];
  await page.route(/\/subscriber-invites(?:[/?]|$)/, async route => {
    const request = route.request();
    const path = new URL(request.url());
    const headers = await request.allHeaders();
    calls.push([path.pathname + path.search, request.method(), headers.authorization, request.postDataJSON()]);
    await route.fulfill(replies.shift() ?? { status: 500 });
  });
  const logs = [];
  const urls = [];
  page.on("console", message => logs.push(message.text()));
  page.on("pageerror", error => logs.push(error.message));
  page.on("request", request => urls.push(request.url()));
  t.after(async () => {
    try {
      assert.deepEqual(await page.evaluate(() => [Object.entries(localStorage), sessionStorage.length]), [[storage], 0]);
      for (const secret of [inviteCode, subscriberToken, usedCode, operatorToken, chatToken]) {
        assert.ok([...logs, ...urls, page.url()].every(value => !value.includes(secret)));
      }
    } finally {
      await browser.close();
    }
  });
  await page.goto(url);
  return { page, calls, chat };
}

function enrollmentRequest(origin, bearer, path, body) {
  return [`/api/${origin}${path}`, "POST", `Bearer ${bearer}`, body];
}

async function assertCopy(page, label, copy, secret) {
  const value = page.getByLabel(label);
  await value.waitFor();
  assert.equal(await value.inputValue(), secret);
  await action(page, copy).click();
  await page.getByRole("status").getByText("Copied to clipboard.").waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), secret);
}

async function assertDeviceSignIn(page, chat) {
  await openSetup(page);
  await action(page, "Set up Codex").click();
  await action(page, "Use subscription").click();
  await action(page, "Start provider sign-in").click();
  await page.getByRole("status").getByText(/Provider sign-in is pending/).waitFor();
  const proof = chat.requests.find(({ url }) => url === "/v1/clients?source=account");
  assert.equal(proof?.headers.authorization, `Bearer ${chatToken}`);
  assert.equal(proof?.headers["x-forge-subscriber-token"], subscriberToken);
  const device = chat.requests.find(({ url }) => url === "/v1/clients/codex/sign-in/start");
  assert.equal(device?.headers.authorization, `Bearer ${operatorToken}`);
  assert.equal(device?.headers["x-forge-subscriber-token"], subscriberToken);
}

async function openRedemption(page, origin) {
  if (origin === "setup") await selectSetupSubscriberAction(page, "Connect Forge subscriber");
  else await action(page, "Connect Forge subscriber").click();
  await page.getByLabel("Forge subscriber token").waitFor();
  await action(page, "Redeem invite").click();
}

async function selectSetupSubscriberAction(page, name) {
  await action(page, "Subscriber access").click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

async function openChats(page) {
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
}

async function openSetup(page) {
  await action(page, "Setup").click();
  await page.getByLabel("Management operator token").fill(operatorToken);
  await action(page, "Open setup").click();
  await action(page, "3. AI providers").click();
}

function action(page, name) {
  return page.getByRole("button", { name, exact: true });
}
