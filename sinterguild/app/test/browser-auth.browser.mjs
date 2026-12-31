import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import {
  bootstrapCode,
  chatGatewayToken,
  managementGatewayToken,
  startAuthBrowserFixture,
  usersServiceToken,
} from "./auth-browser-fixture.mjs";
import { forgeToken, reply, startFixture, target } from "./fixture.mjs";
import { assertCopied, assertPhoneLayout, observeURLs, openClientMethod, openEntry } from "./journey-enrollment.mjs";

const phone = {
  viewport: { width: 320, height: 640 },
  isMobile: true,
  hasTouch: true,
  executablePath: process.env.CHROMIUM_EXECUTABLE,
};
const clipboardPhone = { ...phone, permissions: ["clipboard-read", "clipboard-write"] };

test("first-admin bootstrap, user_id Codex setup, account chat, provider linking, reload persistence, and logout", { timeout: 35_000 }, async t => {
  const { url, management, chat, users } = await startAuthBrowserFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(clipboardPhone), url);
  const urls = observeURLs(page);

  await exerciseBootstrapAndForgeSetup(page);
  await completeUserCodexSetupAndChat(page, chat, management, users);
  await linkGithubAndVerifyReloadLogout(page, urls, users);
});

test("closed registration, admin Users & access management, invite/allowlist onboarding, and member chat isolation", { timeout: 35_000 }, async t => {
  const { url, chat, users } = await startAuthBrowserFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());

  const adminPage = await openEntry(await browser.newContext(clipboardPhone), url);
  const adminUrls = observeURLs(adminPage);
  await bootstrapAdmin(adminPage);

  const strangerPage = await openEntry(await browser.newContext(phone), url);
  await assertClosedRegistration(strangerPage, url, users);
  const inviteCode = await adminManageInvitesAndAllowlist(adminPage, users);
  await memberRedeemInviteAndChat(strangerPage, inviteCode, chat, users);
  await allowlistedUserSignIn(browser, url, users);
  await adminManageUsersAndRevoke(adminPage, strangerPage);
  await assertNoSecrets(adminPage, adminUrls, bootstrapCode, inviteCode, ...users.sessions.keys());
});

test("legacy token-only fallback renders when forge-users auth is disabled", { timeout: 20_000 }, async t => {
  const { url } = await startFixture(t);
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(phone), url);

  await page.getByLabel("Management operator token").waitFor();
  assert.equal(await page.getByRole("heading", { name: "Sign in to SinterGuild" }).count(), 0);
  assert.equal(await page.getByRole("heading", { name: "Create administrator account" }).count(), 0);
  assert.equal(await page.getByRole("heading", { name: "Claim administrator account" }).count(), 0);
});

async function exerciseBootstrapAndForgeSetup(page) {
  await page.getByRole("heading", { name: "Create administrator account" }).waitFor();
  await page.getByRole("button", { name: "1. Admin account" }).waitFor();
  const codeField = page.getByLabel("Bootstrap code");
  const bootstrapBtn = page.getByRole("button", { name: "Bootstrap with OIDC" });
  await assertPhoneLayout(page, codeField, bootstrapBtn);

  await codeField.fill("wrong-bootstrap-secret");
  await bootstrapBtn.tap();
  const alert = page.getByRole("alert").getByText(/bootstrap code was not accepted/i);
  await alert.waitFor();
  assert.equal(await codeField.inputValue(), "");
  assert.ok(!(await alert.innerText()).includes("wrong-bootstrap-secret"));

  await codeField.fill(bootstrapCode);
  await bootstrapBtn.tap();
  await page.getByRole("heading", { name: "Connect your forges" }).waitFor();
  assert.equal(await page.getByLabel("Management operator token").count(), 0);
  assert.ok(await page.getByText("Ada Admin").isVisible());

  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: Machines" }).tap();
  await page.getByRole("heading", { name: "Add machines" }).waitFor();
  await page.getByRole("button", { name: "Add built-in server" }).tap();
  await page.getByText("Built-in server", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: AI providers" }).tap();
  await page.getByRole("heading", { name: "AI providers for Built-in server" }).waitFor();
}

async function completeUserCodexSetupAndChat(page, chat, management, users) {
  assert.equal(await page.getByRole("button", { name: "Subscriber access" }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "Change operator token" }).count(), 0);
  await assertPhoneLayout(page, page.getByRole("button", { name: "Set up Codex" }));

  await openClientMethod(page, "Codex", "Use subscription");
  await page.getByRole("button", { name: "Start provider sign-in" }).tap();
  await page.getByText(/FIXTURE-CODE/).waitFor();
  chat.setup.nextPhase = "completed";
  await page.getByRole("button", { name: "Check sign-in" }).tap();
  await page.getByText("Account · Ready · Provider account").waitFor();

  await page.getByRole("button", { name: "Open SinterGuild" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  assert.equal(await page.getByLabel("Chat service token").count(), 0);
  await startAccountChat(page, "Check tests");
  await page.getByText(reply).waitFor();

  const adminUser = [...users.users.values()][0];
  assert.equal(chat.creates[0].credentialSource, "account");
  assert.equal(chat.creates[0].userId, adminUser.id);
  assert.ok(chat.requests.every(req => !req.headers["x-forge-subscriber-token"] && !req.headers.cookie));
  assert.ok(management.requests.every(req => !req.headers.cookie));
}

async function linkGithubAndVerifyReloadLogout(page, urls, users) {
  users.setPersona({ providerId: "github", subject: "gh-admin-99", displayName: "Ada Admin", login: "ada-gh", email: "ada@example.test" });
  await page.getByRole("button", { name: "Settings", exact: true }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Account" }).tap();
  await page.getByRole("button", { name: "Link GitHub" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  await page.getByRole("button", { name: "Settings", exact: true }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Account" }).tap();
  await page.getByText("ada-gh").waitFor();
  await page.getByRole("button", { name: "Back to chats" }).tap();

  await page.reload();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  await assertNoSecrets(page, urls, bootstrapCode, usersServiceToken, managementGatewayToken, chatGatewayToken, ...users.sessions.keys());

  await page.getByRole("button", { name: "Sign out" }).tap();
  await page.getByRole("heading", { name: "Sign in to SinterGuild" }).waitFor();
  await page.reload();
  await page.getByRole("heading", { name: "Sign in to SinterGuild" }).waitFor();
}

async function assertClosedRegistration(page, url, users) {
  users.setPersona({ providerId: "github", subject: "gh-member-7", displayName: "Bob Member", login: "bob", email: "bob@example.test" });
  await page.getByRole("button", { name: "Sign in with GitHub" }).tap();
  await page.getByRole("alert").getByText(/Registration is closed/i).waitFor();
  assert.equal(page.url(), `${url}/`);
  await assertPhoneLayout(page, page.getByRole("button", { name: "Sign in with GitHub" }));
}

async function adminManageInvitesAndAllowlist(adminPage, users) {
  await adminPage.getByRole("button", { name: "Settings", exact: true }).tap();
  await adminPage.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Users & access" }).tap();
  await adminPage.getByRole("heading", { name: "Users & access" }).waitFor();
  await adminPage.getByText("Last active admin cannot be demoted or disabled.").waitFor();
  assert.ok(await adminPage.getByRole("button", { name: "Make member" }).isDisabled());
  assert.ok(await adminPage.getByRole("button", { name: "Disable user" }).isDisabled());
  await assertPhoneLayout(adminPage, adminPage.getByRole("button", { name: "Create invite" }));

  await adminPage.getByLabel("Invite note (optional)").fill("Bob onboarding");
  await adminPage.getByRole("button", { name: "Create invite" }).tap();
  await adminPage.getByText("Bob onboarding").waitFor();
  const createdInvite = [...users.invites.values()][0];
  const inviteCode = await assertCopied(adminPage, "Invite code", "Copy invite code", createdInvite.token);
  await adminPage.getByRole("button", { name: "Dismiss code" }).tap();

  await adminPage.getByLabel("Invite note (optional)").fill("Temp invite");
  await adminPage.getByRole("button", { name: "Create invite" }).tap();
  await adminPage.getByText("Temp invite").waitFor();
  await adminPage.getByRole("button", { name: "Revoke invite" }).last().tap();
  await adminPage.getByText("Invite revoked.").waitFor();

  await adminPage.getByLabel("Provider subject").fill("oidc-cara-42");
  await adminPage.getByLabel("Allowlist note (optional)").fill("Cara");
  await adminPage.getByRole("button", { name: "Add to allowlist" }).tap();
  await adminPage.getByText("oidc · oidc-cara-42").waitFor();
  return inviteCode;
}

async function memberRedeemInviteAndChat(memberPage, inviteCode, chat, users) {
  await memberPage.getByRole("button", { name: "Have an invite code?" }).tap();
  await memberPage.getByLabel("Invite code").fill(inviteCode);
  await memberPage.getByRole("button", { name: "Sign in with GitHub" }).tap();
  await memberPage.getByRole("heading", { name: "Chat workspace" }).waitFor();
  assert.equal(await memberPage.getByRole("button", { name: "Users & access" }).count(), 0);
  assert.equal(await memberPage.getByRole("button", { name: "Setup" }).count(), 0);
  await assertPhoneLayout(memberPage, memberPage.getByRole("button", { name: "Sign out" }));

  const memberUser = [...users.users.values()].find(user => user.login === "bob");
  chat.setup.readySubscribers.add(memberUser.id);
  await memberPage.getByRole("button", { name: "Refresh machine readiness" }).tap();
  await memberPage.getByRole("button", { name: "Model: Codex" }).waitFor();
  await memberPage.getByRole("button", { name: "Select repository" }).tap();
  await memberPage.getByText(target.path).waitFor();
  await memberPage.getByText(target.path).tap();
  await memberPage.getByRole("button", { name: "Create chat", exact: true }).tap();
  await memberPage.getByLabel("Message").fill("Member prompt");
  await memberPage.getByRole("button", { name: "Send" }).tap();
  await memberPage.getByText(reply).waitFor();
  assert.equal(chat.creates.at(-1).userId, memberUser.id);
  assert.equal(chat.creates.at(-1).credentialSource, "account");
}

async function allowlistedUserSignIn(browser, url, users) {
  const allowPage = await openEntry(await browser.newContext(phone), url);
  users.setPersona({ providerId: "oidc", subject: "oidc-cara-42", displayName: "Cara Allow", login: "cara", email: "cara@example.test" });
  await allowPage.getByRole("button", { name: "Sign in with OIDC" }).tap();
  await allowPage.getByRole("heading", { name: "Chat workspace" }).waitFor();
}

async function adminManageUsersAndRevoke(adminPage, memberPage) {
  await adminPage.getByRole("button", { name: "Refresh" }).tap();
  const bobRow = adminPage.getByRole("article", { name: "Bob Member" });
  await bobRow.waitFor();
  await bobRow.getByRole("button", { name: "Make admin" }).tap();
  await adminPage.getByText("Updated role to admin.").waitFor();
  await bobRow.getByRole("button", { name: "Make member" }).tap();
  await adminPage.getByText("Updated role to member.").waitFor();
  await bobRow.getByRole("button", { name: "Revoke sessions" }).tap();
  await adminPage.getByText(/Revoked 1 active session/).waitFor();
  await bobRow.getByRole("button", { name: "Disable user" }).tap();
  await adminPage.getByText("User account disabled and sessions revoked.").waitFor();
  await bobRow.getByRole("button", { name: "Enable user" }).tap();
  await adminPage.getByText("User account enabled.").waitFor();
  await adminPage.getByRole("button", { name: "Remove entry" }).tap();
  await adminPage.getByText("Allowlist entry removed.").waitFor();

  await memberPage.reload();
  await memberPage.getByRole("heading", { name: "Sign in to SinterGuild" }).waitFor();
}

async function bootstrapAdmin(page) {
  await page.getByLabel("Bootstrap code").fill(bootstrapCode);
  await page.getByRole("button", { name: "Bootstrap with OIDC" }).tap();
  await page.getByRole("heading", { name: "Connect your forges" }).waitFor();
  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: Machines" }).tap();
  await page.getByRole("button", { name: "Add built-in server" }).tap();
  await page.getByText("Built-in server", { exact: true }).waitFor();
}

async function startAccountChat(page, message) {
  await page.getByRole("button", { name: "Model: Codex" }).waitFor();
  await page.getByRole("button", { name: "Select repository" }).tap();
  await page.getByText(target.path).waitFor();
  await page.getByText(target.path).tap();
  await page.getByRole("button", { name: "Create chat", exact: true }).tap();
  await page.getByLabel("Message").fill(message);
  await page.getByRole("button", { name: "Send" }).tap();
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
