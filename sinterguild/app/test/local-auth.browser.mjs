import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import {
  chatGatewayToken,
  managementGatewayToken,
  startAuthBrowserFixture,
  usersServiceToken,
} from "./auth-browser-fixture.mjs";
import { forgeToken, reply, target } from "./fixture.mjs";
import { assertCopied, assertPhoneLayout, observeURLs, openClientMethod, openEntry } from "./journey-enrollment.mjs";

const phone = {
  viewport: { width: 320, height: 640 },
  isMobile: true,
  hasTouch: true,
  executablePath: process.env.CHROMIUM_EXECUTABLE,
};
const clipboardPhone = { ...phone, permissions: ["clipboard-read", "clipboard-write"] };

test("Step 1 local admin creation flows straight into forge, machine, AI setup, and token-free chat", { timeout: 40_000 }, async t => {
  const { url, chat, management, users } = await startAuthBrowserFixture(t, {
    providers: [],
    bootstrapCodeRequired: false,
    localAuthEnabled: true,
  });
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(clipboardPhone), url);
  const urls = observeURLs(page);

  await completeOpenLocalAdminSetup(page, chat, management, users);
  await verifyAccountSignOutAndLocalSignIn(page, urls, users);
  const inviteCode = await createMemberInvite(page, users);
  await redeemLocalInviteAsMember(browser, url, inviteCode, chat, users);
});

async function completeOpenLocalAdminSetup(page, chat, management, users) {
  await page.getByRole("heading", { name: "SinterGuild setup" }).waitFor();
  await page.getByRole("heading", { name: "Create administrator account" }).waitFor();
  assert.equal(await page.getByLabel("Bootstrap code").count(), 0);
  assert.equal(await page.getByRole("button", { name: "1. Admin account" }).getAttribute("aria-current"), "step");
  assert.ok(await page.getByRole("button", { name: "2. Forge connections" }).isDisabled());

  const submitBtn = page.getByRole("button", { name: "Create admin account" });
  await assertPhoneLayout(page, page.getByLabel("Username"), submitBtn);

  // Mismatched confirmation is caught before submitting.
  await page.getByLabel("Username").fill("founder");
  await page.getByLabel("Display name (optional)").fill("Founder Admin");
  await page.getByLabel("Password", { exact: true }).fill("strong-pass-1");
  await page.getByLabel("Confirm password").fill("different-pass");
  await submitBtn.tap();
  await page.getByRole("alert").getByText(/Passwords do not match/i).waitFor();

  await page.getByLabel("Password", { exact: true }).fill("strong-pass-1");
  await page.getByLabel("Confirm password").fill("strong-pass-1");
  await submitBtn.tap();

  // Transitions seamlessly to Step 2 Forge connections with Step 1 marked done and zero token prompts.
  await page.getByRole("heading", { name: "Connect your forges" }).waitFor();
  assert.equal(await page.getByLabel("Management operator token").count(), 0);
  assert.equal(await page.getByRole("button", { name: "1. Admin account" }).getAttribute("data-state"), "done");
  assert.equal(await page.getByRole("button", { name: "2. Forge connections" }).getAttribute("aria-current"), "step");

  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: Machines" }).tap();
  await page.getByRole("button", { name: "Add built-in server" }).tap();
  await page.getByText("Built-in server", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: AI providers" }).tap();

  await openClientMethod(page, "Codex", "Use subscription");
  await page.getByRole("button", { name: "Start provider sign-in" }).tap();
  chat.setup.nextPhase = "completed";
  await page.getByRole("button", { name: "Check sign-in" }).tap();
  await page.getByText("Account · Ready · Provider account").waitFor();

  await page.getByRole("button", { name: "Open SinterGuild" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  assert.equal(await page.getByLabel("Chat service token").count(), 0);

  await page.getByRole("button", { name: "Model: Codex" }).waitFor();
  await page.getByRole("button", { name: "Select repository" }).tap();
  await page.getByText(target.path).waitFor();
  await page.getByText(target.path).tap();
  await page.getByRole("button", { name: "Create chat", exact: true }).tap();
  await page.getByLabel("Message").fill("Hello local admin");
  await page.getByRole("button", { name: "Send" }).tap();
  await page.getByText(reply).waitFor();

  const adminUser = [...users.users.values()][0];
  assert.equal(adminUser.login, "founder");
  assert.equal(chat.creates[0].userId, adminUser.id);
  assert.ok(management.requests.every(req => !req.headers.cookie));
}

async function verifyAccountSignOutAndLocalSignIn(page, urls, users) {
  await page.getByRole("button", { name: "Settings", exact: true }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Account" }).tap();
  await page.getByText("Local password").waitFor();
  await page.getByRole("button", { name: "Back to chats" }).tap();

  await page.getByRole("button", { name: "Sign out" }).tap();
  await page.getByRole("heading", { name: "Sign in to SinterGuild" }).waitFor();

  // Wrong password shows safe error.
  await page.getByLabel("Username").fill("founder");
  await page.getByLabel("Password").fill("wrong-password-1");
  await page.getByRole("button", { name: "Sign in" }).tap();
  await page.getByRole("alert").getByText("Invalid username or password.").waitFor();

  // Valid password signs right back in and persists across reload.
  await page.getByLabel("Password").fill("strong-pass-1");
  await page.getByRole("button", { name: "Sign in" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();

  await page.reload();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  await assertNoSecrets(page, urls, "strong-pass-1", usersServiceToken, managementGatewayToken, chatGatewayToken, ...users.sessions.keys());
}

async function createMemberInvite(page, users) {
  await page.getByRole("button", { name: "Settings", exact: true }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Users & access" }).tap();
  await page.getByRole("heading", { name: "Users & access" }).waitFor();
  await page.getByText("Sign-in: Password").waitFor();
  await page.getByLabel("Invite note (optional)").fill("Alice local");
  await page.getByRole("button", { name: "Create invite" }).tap();
  await page.getByText("Alice local").waitFor();
  const created = [...users.invites.values()][0];
  return assertCopied(page, "Invite code", "Copy invite code", created.token);
}

async function redeemLocalInviteAsMember(browser, url, inviteCode, chat, users) {
  const memberPage = await openEntry(await browser.newContext(phone), url);
  await memberPage.getByRole("heading", { name: "Sign in to SinterGuild" }).waitFor();
  await memberPage.getByRole("button", { name: "Have an invite code?" }).tap();
  await memberPage.getByLabel("Invite code").fill(inviteCode);
  await memberPage.getByLabel("Username").fill("alice");
  await memberPage.getByLabel("Display name (optional)").fill("Alice Member");
  await memberPage.getByLabel("Password", { exact: true }).fill("member-pass-9");
  await memberPage.getByLabel("Confirm password").fill("member-pass-9");
  await memberPage.getByRole("button", { name: "Create account" }).tap();

  await memberPage.getByRole("heading", { name: "Chat workspace" }).waitFor();
  assert.equal(await memberPage.getByRole("button", { name: "Setup" }).count(), 0);
  assert.equal(await memberPage.getByRole("button", { name: "Users & access" }).count(), 0);

  const alice = [...users.users.values()].find(user => user.login === "alice");
  chat.setup.readySubscribers.add(alice.id);
  await memberPage.getByRole("button", { name: "Refresh machine readiness" }).tap();
  await memberPage.getByRole("button", { name: "Model: Codex" }).waitFor();
  await memberPage.getByRole("button", { name: "Select repository" }).tap();
  await memberPage.getByText(target.path).waitFor();
  await memberPage.getByText(target.path).tap();
  await memberPage.getByRole("button", { name: "Create chat", exact: true }).tap();
  await memberPage.getByLabel("Message").fill("Hello from Alice");
  await memberPage.getByRole("button", { name: "Send" }).tap();
  await memberPage.getByText(reply).waitFor();
  assert.equal(chat.creates.at(-1).userId, alice.id);
}

async function assertNoSecrets(page, urls, ...secrets) {
  const local = await page.evaluate(() => JSON.stringify(Object.entries(localStorage)));
  const session = await page.evaluate(() => JSON.stringify(Object.entries(sessionStorage)));
  const alerts = await page.getByRole("alert").allTextContents();
  for (const secret of secrets) {
    assert.ok([...urls, page.url(), local, session, ...alerts].every(value => !value.includes(secret)),
      "secret leaked into browser state");
  }
}
