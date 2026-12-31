import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { startAuthBrowserFixture } from "./auth-browser-fixture.mjs";
import { forgeToken } from "./fixture.mjs";
import { assertCopied, assertPhoneLayout, openEntry } from "./journey-enrollment.mjs";

const phone = {
  viewport: { width: 320, height: 640 },
  isMobile: true,
  hasTouch: true,
  executablePath: process.env.CHROMIUM_EXECUTABLE,
};
const clipboardPhone = { ...phone, permissions: ["clipboard-read", "clipboard-write"] };

test("Settings consolidates preferences, account, setup sections, and users & access with role-aware sub-menus", {
  timeout: 40_000,
}, async t => {
  const { url, users } = await startAuthBrowserFixture(t, {
    providers: [],
    bootstrapCodeRequired: false,
    localAuthEnabled: true,
  });
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(clipboardPhone), url);

  await finishInitialOnboarding(page);
  await verifyAdminSettingsNavigationAndDefaults(page);
  const inviteCode = await createInviteFromSettings(page, users);
  await verifyMemberSettingsIsolation(browser, url, inviteCode);
});

test("Settings -> Machines shows Providers on this machine card with versions, async Update, and Reset", {
  timeout: 35_000,
}, async t => {
  const { url } = await startAuthBrowserFixture(t, {
    providers: [],
    bootstrapCodeRequired: false,
    localAuthEnabled: true,
  });
  const browser = await chromium.launch({ executablePath: phone.executablePath });
  t.after(() => browser.close());
  const page = await openEntry(await browser.newContext(phone), url);

  const cliState = createCLIRouteState();
  await routeMachineCLI(page, cliState);

  await finishInitialOnboarding(page);
  await page.getByRole("button", { name: "Settings", exact: true }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Machines" }).tap();

  const card = page.getByRole("region", { name: "Providers on this machine" });
  await card.waitFor();
  const codexRow = card.getByRole("listitem", { name: "Codex" });
  await codexRow.getByText("v0.169.0", { exact: true }).waitFor();
  await card.getByRole("listitem", { name: "Claude Code" }).getByText("v2.1.326", { exact: true }).waitFor();
  await assertPhoneLayout(page, codexRow.getByRole("button", { name: "Update" }));

  await codexRow.getByRole("button", { name: "Update" }).tap();
  await card.getByRole("status").getByText("Updated Codex to v0.180.0.").waitFor();
  await codexRow.getByText("v0.180.0", { exact: true }).waitFor();
  await codexRow.getByText("Bundled: v0.169.0", { exact: true }).waitFor();

  await codexRow.getByRole("button", { name: "Reset" }).tap();
  await card.getByRole("status").getByText("Reset Codex to bundled v0.169.0.").waitFor();
  await codexRow.getByText("v0.169.0", { exact: true }).waitFor();
  assert.equal(cliState.updates, 1);
  assert.equal(cliState.resets, 1);
});

function createCLIRouteState() {
  return {
    updates: 0,
    resets: 0,
    pollsAfterUpdate: 0,
    codex: { client: "codex", version: "0.169.0", bundledVersion: "0.169.0", managed: false, updating: false, canUpdate: true },
    claude: { client: "claude", version: "2.1.326", bundledVersion: "2.1.326", managed: false, updating: false, canUpdate: true },
  };
}

async function routeMachineCLI(page, state) {
  await page.route(/\/api\/setup\/v1\/chat-machines\/default\/cli(?:\/.*)?$/, route => {
    const req = route.request();
    const { pathname } = new URL(req.url());
    if (req.method() === "GET" && pathname.endsWith("/cli")) {
      if (state.codex.updating) {
        state.pollsAfterUpdate += 1;
        if (state.pollsAfterUpdate >= 1) {
          state.codex = { ...state.codex, version: "0.180.0", managed: true, updating: false };
        }
      }
      return route.fulfill({ json: { clients: [state.claude, state.codex] } });
    }
    if (req.method() === "POST" && pathname.endsWith("/cli/codex/update")) {
      state.updates += 1;
      state.pollsAfterUpdate = 0;
      state.codex = { ...state.codex, updating: true };
      return route.fulfill({ json: state.codex });
    }
    if (req.method() === "DELETE" && pathname.endsWith("/cli/codex")) {
      state.resets += 1;
      state.codex = { ...state.codex, version: "0.169.0", managed: false, updating: false };
      return route.fulfill({ json: state.codex });
    }
    return route.fulfill({ status: 404 });
  });
}

async function finishInitialOnboarding(page) {
  await page.getByLabel("Username").fill("founder");
  await page.getByLabel("Display name (optional)").fill("Founder Admin");
  await page.getByLabel("Password", { exact: true }).fill("strong-pass-1");
  await page.getByLabel("Confirm password").fill("strong-pass-1");
  await page.getByRole("button", { name: "Create admin account" }).tap();

  await page.getByLabel("Access token").fill(forgeToken);
  await page.getByRole("button", { name: "Connect forge" }).tap();
  await page.getByRole("status").getByText("Forge connected", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: Machines" }).tap();
  await page.getByRole("button", { name: "Add built-in server" }).tap();
  await page.getByText("Built-in server", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Next: AI providers" }).tap();
  await page.getByRole("button", { name: "Open SinterGuild" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
}

async function verifyAdminSettingsNavigationAndDefaults(page) {
  const topNav = page.getByRole("navigation", { name: "SinterGuild navigation" });
  assert.equal(await topNav.getByRole("button", { name: "Chats" }).count(), 1);
  assert.equal(await topNav.getByRole("button", { name: "Settings" }).count(), 1);
  assert.equal(await topNav.getByRole("button", { name: "Setup" }).count(), 0);
  assert.equal(await topNav.getByRole("button", { name: "Users & access" }).count(), 0);
  assert.equal(await topNav.getByRole("button", { name: "Account" }).count(), 0);

  await topNav.getByRole("button", { name: "Settings" }).tap();
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  const settingsNav = page.getByRole("navigation", { name: "Settings sections" });
  await assertPhoneLayout(page, settingsNav.getByRole("button", { name: "General" }));

  // Configure default Auto-select machine and custom pre-prompt in Settings -> General.
  const customRule = "Always prefer machines with an NVIDIA GPU for PyTorch jobs.";
  await page.getByLabel(/Auto-select machine by default/).check();
  await page.getByLabel("Default machine selection pre-prompt").fill(customRule);
  await page.getByRole("button", { name: "Save preferences" }).tap();
  await page.getByRole("status").getByText("Preferences saved.").waitFor();

  // Visit each admin sub-menu directly inside Settings.
  await settingsNav.getByRole("button", { name: "Account" }).tap();
  await page.getByRole("heading", { name: "Account", exact: true }).waitFor();
  await page.getByText("Local password").waitFor();

  await settingsNav.getByRole("button", { name: "Forge connections" }).tap();
  await page.getByRole("heading", { name: "Connect your forges" }).waitFor();

  await settingsNav.getByRole("button", { name: "Machines" }).tap();
  await page.getByRole("heading", { name: "Add machines" }).waitFor();
  await page.getByRole("button", { name: "Open client setup" }).tap();
  await page.getByRole("heading", { name: "AI providers for Built-in server" }).waitFor();

  // Return to Chats and verify the saved General defaults pre-populate New Chat.
  await page.getByRole("button", { name: "Back to chats" }).tap();
  await page.getByRole("heading", { name: "Chat workspace" }).waitFor();
  await page.getByRole("button", { name: "Machine: Auto-select" }).waitFor();
  await page.getByRole("button", { name: "Machine: Auto-select" }).tap();
  const panel = page.getByRole("region", { name: "Machine selector" });
  await panel.getByRole("button", { name: "Customize pre-prompt (edited)" }).tap();
  assert.equal(await panel.getByLabel("Machine selection instructions").inputValue(), customRule);
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
}

async function createInviteFromSettings(page, users) {
  await page.getByRole("button", { name: "Settings" }).tap();
  await page.getByRole("navigation", { name: "Settings sections" }).getByRole("button", { name: "Users & access" }).tap();
  await page.getByRole("heading", { name: "Users & access" }).waitFor();
  await page.getByLabel("Invite note (optional)").fill("Settings member");
  await page.getByRole("button", { name: "Create invite" }).tap();
  await page.getByText("Settings member").waitFor();
  const created = [...users.invites.values()][0];
  return assertCopied(page, "Invite code", "Copy invite code", created.token);
}

async function verifyMemberSettingsIsolation(browser, url, inviteCode) {
  const memberPage = await openEntry(await browser.newContext(phone), url);
  await memberPage.getByRole("button", { name: "Have an invite code?" }).tap();
  await memberPage.getByLabel("Invite code").fill(inviteCode);
  await memberPage.getByLabel("Username").fill("dana");
  await memberPage.getByLabel("Display name (optional)").fill("Dana Member");
  await memberPage.getByLabel("Password", { exact: true }).fill("member-pass-9");
  await memberPage.getByLabel("Confirm password").fill("member-pass-9");
  await memberPage.getByRole("button", { name: "Create account" }).tap();

  await memberPage.getByRole("heading", { name: "Chat workspace" }).waitFor();
  await memberPage.getByRole("button", { name: "Settings" }).tap();
  await memberPage.getByRole("heading", { name: "Settings", exact: true }).waitFor();

  const settingsNav = memberPage.getByRole("navigation", { name: "Settings sections" });
  assert.equal(await settingsNav.getByRole("button", { name: "General" }).count(), 1);
  assert.equal(await settingsNav.getByRole("button", { name: "Account" }).count(), 1);
  for (const adminLabel of ["Forge connections", "Machines", "AI providers", "Users & access"]) {
    assert.equal(await settingsNav.getByRole("button", { name: adminLabel }).count(), 0);
  }
  await settingsNav.getByRole("button", { name: "Account" }).tap();
  await memberPage.getByText("Dana Member").first().waitFor();
  await memberPage.getByText("Local password").waitFor();
  await assertPhoneLayout(memberPage, memberPage.getByRole("button", { name: "Back to chats" }));
}
