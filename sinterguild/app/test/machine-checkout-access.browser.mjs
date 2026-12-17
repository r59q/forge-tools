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

  await action(page, "Add a machine").click();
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
  await page.addInitScript(repositories => {
    localStorage.setItem("sinterguild.repository-selection:sinterguild", JSON.stringify(repositories));
  }, [target, personal]);
  await page.goto(url);
  await page.getByLabel("Chat service token").fill(chatToken);
  await page.getByRole("button", { name: "Open chats" }).click();
  await page.getByRole("button", { name: "Connect Forge subscriber" }).click();
  await page.getByLabel("Forge subscriber token").fill(subscriberToken);
  await page.getByRole("button", { name: "Connect subscriber" }).click();
  await page.getByRole("button", { name: "Disconnect Forge subscriber" }).waitFor();

  await page.getByText("New chat", { exact: true }).click();
  const machine = page.getByLabel("Machine", { exact: true });
  const create = page.getByRole("button", { name: "Create chat", exact: true });

  await machine.selectOption(alphaId);
  await page.getByRole("alert").getByText(/This machine has no checkout access configured/).waitFor();
  await page.getByRole("radio", { name: new RegExp(target.sourceId) }).check();
  assert.ok(await create.isDisabled());

  await machine.selectOption(betaId);
  await page.getByRole("radio", { name: new RegExp(personal.sourceId) }).check();
  await page.getByRole("alert").getByText(new RegExp(`does not have checkout access to connection ${personal.sourceId}`)).waitFor();
  assert.ok(await create.isDisabled());

  await page.getByRole("radio", { name: new RegExp(target.sourceId) }).check();
  assert.ok(!await create.isDisabled());
});
