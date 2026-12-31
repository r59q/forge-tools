import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { chatToken, personal, startFixture, subscriberToken, target } from "./fixture.mjs";
import { alphaId, betaId, machineChatFixture } from "./machine-chat-fixture.mjs";
import { action, openApp, routePairings } from "./machine-setup-fixture.mjs";

test("Add a machine warns when checkout proxy is unconfigured and displays machine checkout scopes", { timeout: 25_000 }, async t => {
  const { page } = await openApp(t);
  await page.route("**/api/management/v1/connections", route => route.fulfill({
    json: {
      configured: true,
      machineCheckoutProxyConfigured: false,
      connections: [{ id: target.sourceId, name: "Work", status: "ok" }],
    },
  }));
  await routePairings(page, route => route.fulfill({
    json: {
      machines: [
        { machineId: alphaId, name: "No Checkouts", state: "connected", connectionIds: [] },
        { machineId: betaId, name: "Work Machine", state: "connected", connectionIds: [target.sourceId] },
      ],
    },
  }));

  await action(page, "Next: Machines").click();
  await page.getByRole("alert").getByText(/Machine checkout proxy is not configured/).waitFor();
  assert.equal(await page.getByRole("checkbox").count(), 0);
  const noCheckouts = page.getByRole("region", { name: "No Checkouts", exact: true });
  await noCheckouts.getByText("Checkout access: None (cannot check out repositories)").waitFor();
  const workMachine = page.getByRole("region", { name: "Work Machine", exact: true });
  await workMachine.getByText(`Checkout access: ${target.sourceId}`).waitFor();
});

test("New chat indicates missing machine checkout access and surfaces safe checkout errors", { timeout: 25_000 }, async t => {
  const fixture = machineChatFixture();
  fixture.alpha.connectionIds = [];
  fixture.beta.connectionIds = [target.sourceId];
  const { url } = await startFixture(t, fixture);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(5_000);
  await page.goto(url);
  await page.getByRole("button", { name: "Sign in to chat" }).click();
  await page.getByLabel("Chat service token").fill(chatToken);
  await page.getByRole("button", { name: "Open chats" }).click();
  await page.getByRole("button", { name: "Connect Forge subscriber" }).click();
  await page.getByLabel("Forge subscriber token").fill(subscriberToken);
  await page.getByRole("button", { name: "Connect subscriber" }).click();
  await page.getByRole("button", { name: "Disconnect Forge subscriber" }).waitFor();

  const create = page.getByRole("button", { name: "Create chat", exact: true });
  const selectMachine = async name => {
    await page.getByRole("button", { name: /^Machine/ }).click();
    await page.getByRole("region", { name: "Machine selector" }).getByRole("option", { name: new RegExp(name) }).click();
  };

  await selectMachine("Alpha");
  await page.getByRole("button", { name: "Select repository" }).click();
  await page.getByRole("radio", { name: new RegExp(target.sourceId) }).waitFor();
  await page.getByRole("alert").getByText(/This machine has no checkout access configured/).waitFor();
  await page.getByRole("radio", { name: new RegExp(target.sourceId) }).click();
  assert.ok(await create.isDisabled());

  await selectMachine("Beta");
  await page.getByRole("button", { name: target.path }).click();
  await page.getByRole("radio", { name: new RegExp(personal.sourceId) }).click();
  await page.getByRole("alert").getByText(new RegExp(`does not have checkout access to connection ${personal.sourceId}`)).waitFor();
  assert.ok(await create.isDisabled());

  await page.getByRole("button", { name: personal.path }).click();
  await page.getByRole("radio", { name: new RegExp(target.sourceId) }).click();
  assert.ok(!await create.isDisabled());
});
