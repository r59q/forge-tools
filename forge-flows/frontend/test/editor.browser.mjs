import assert from "node:assert/strict";
import { test } from "node:test";
import { chromium } from "playwright";
import { startStaticServer } from "./static-server.mjs";

async function launchBrowser() {
  return chromium.launch({
    executablePath: process.env.CHROMIUM_EXECUTABLE || undefined,
  });
}

test("full editing sequence: add, arrange, connect, edit settings, disconnect, remove, multi-port, and replaceGraph", { timeout: 30_000 }, async t => {
  const server = await startStaticServer();
  t.after(() => server.close());
  const browser = await launchBrowser();
  t.after(() => browser.close());

  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(5_000);
  await page.goto(server.url);

  // Start from empty canvas and build the four-stage flow.
  await page.getByLabel("Example").selectOption("empty");
  assert.equal(await page.locator(".ff-node").count(), 0);

  await page.getByRole("button", { name: "+ Trigger" }).click();
  await page.getByRole("button", { name: "+ Sandbox" }).click();
  await page.getByRole("button", { name: "+ Prompt" }).click();
  await page.getByRole("button", { name: "+ Create PR" }).click();
  assert.equal(await page.locator(".ff-node").count(), 4);

  // Edit trigger filters and verify persistence after switching selection.
  await page.locator('.ff-node[data-node-id="trigger"] .ff-node-header').click();
  await page.getByLabel("Repositories (comma-separated)").fill("r59q/forge-tools");
  await page.getByLabel("Pipelines (comma-separated)").fill("deploy");
  await page.getByLabel("Results (comma-separated)").fill("failure");
  assert.equal(await page.getByLabel("Default branch only").isChecked(), true);

  // Edit prompt text and settings.
  await page.locator('.ff-node[data-node-id="prompt"] .ff-node-header').click();
  const promptText = "Reproduce the default-branch deploy failure and open a tested fix.";
  await page.getByLabel("Prompt", { exact: true }).fill(promptText);
  await page.getByLabel("Policy mode").selectOption("full");

  // Edit create-PR settings.
  await page.locator('.ff-node[data-node-id="create_pr"] .ff-node-header').click();
  await page.getByLabel("PR title").fill("fix: repair deployment pipeline");

  // Switch back to trigger and verify previous edits persisted.
  await page.locator('.ff-node[data-node-id="trigger"] .ff-node-header').click();
  assert.equal(await page.getByLabel("Repositories (comma-separated)").inputValue(), "r59q/forge-tools");
  await page.locator('.ff-node[data-node-id="prompt"] .ff-node-header').click();
  assert.equal(await page.getByLabel("Prompt", { exact: true }).inputValue(), promptText);

  // Connect Trigger -> Sandbox via click-to-connect.
  await page.locator('.ff-port[data-node-id="trigger"][data-port-name="context"]').click();
  await page.locator('.ff-port[data-node-id="sandbox"][data-port-name="trigger"]').click();

  // Connect Sandbox -> Prompt via click-to-connect.
  await page.locator('.ff-port[data-node-id="sandbox"][data-port-name="sandbox"]').click();
  await page.locator('.ff-port[data-node-id="prompt"][data-port-name="sandbox"]').click();

  // Connect Prompt -> Create PR via pointer drag between port sockets.
  const promptFixPort = page.locator('.ff-port[data-node-id="prompt"][data-port-name="fix"]');
  const prFixPort = page.locator('.ff-port[data-node-id="create_pr"][data-port-name="fix"]');
  const fromBox = await promptFixPort.boundingBox();
  const toBox = await prFixPort.boundingBox();
  assert.ok(fromBox && toBox);
  await page.mouse.move(fromBox.x + fromBox.width / 2, fromBox.y + fromBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(toBox.x + toBox.width / 2, toBox.y + toBox.height / 2, { steps: 6 });
  await page.mouse.up();

  assert.equal(await page.locator(".ff-wire-group").count(), 3);

  // Drag the sandbox node header and confirm its position and attached wire path update.
  const wireBefore = await page
    .locator('.ff-wire-group[data-from="trigger:context"][data-to="sandbox:trigger"] path.ff-wire')
    .getAttribute("d");
  const sandboxHeader = page.locator('.ff-node[data-node-id="sandbox"] .ff-node-header');
  const headerBox = await sandboxHeader.boundingBox();
  assert.ok(headerBox);
  await page.mouse.move(headerBox.x + headerBox.width / 2, headerBox.y + headerBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(headerBox.x + headerBox.width / 2 + 40, headerBox.y + headerBox.height / 2 + 90, { steps: 6 });
  await page.mouse.up();

  const wireAfter = await page
    .locator('.ff-wire-group[data-from="trigger:context"][data-to="sandbox:trigger"] path.ff-wire')
    .getAttribute("d");
  assert.notEqual(wireBefore, wireAfter);

  // Disconnect Prompt -> Create PR from the inspector.
  await page.locator('.ff-wire-group[data-from="prompt:fix"][data-to="create_pr:fix"] path.ff-wire-hit').click({ force: true });
  await page.getByRole("button", { name: "Disconnect" }).click();
  assert.equal(await page.locator(".ff-wire-group").count(), 2);

  // Remove the sandbox node and confirm both its attached links are cleaned up.
  await page.locator('.ff-node[data-node-id="sandbox"] .ff-node-header').click();
  await page.getByRole("button", { name: "Remove node" }).click();
  assert.equal(await page.locator(".ff-node").count(), 3);
  assert.equal(await page.locator(".ff-wire-group").count(), 0);

  // Verify multi-port selection distinguishes same-kind named inputs and multiple outputs.
  await page.getByLabel("Example").selectOption("multi-port");
  await page.locator('.ff-port[data-node-id="merge-signals"][data-port-name="deploy_logs"]').click();
  await page.getByRole("heading", { name: "Port: deploy_logs" }).waitFor();
  await page.locator('.ff-port[data-node-id="merge-signals"][data-port-name="test_logs"]').click();
  await page.getByRole("heading", { name: "Port: test_logs" }).waitFor();
  await page.locator('.ff-port[data-node-id="collect-diagnostics"][data-port-name="workspace"]').click();
  await page.getByRole("heading", { name: "Port: workspace" }).waitFor();

  // Verify programmatic getGraph() and replaceGraph() on the mounted editor.
  const exported = await page.evaluate(() => window.forgeFlowsEditor.getGraph());
  assert.equal(exported.id, "multi-port-diagnostics");
  await page.evaluate(graph => {
    window.forgeFlowsEditor.replaceGraph({
      ...graph,
      id: "replaced-from-test",
      name: "Replaced workflow",
      nodes: graph.nodes.slice(0, 1),
      connections: [],
    });
  }, exported);
  assert.equal(await page.locator(".ff-node").count(), 1);
  assert.equal(await page.locator(".ff-brand-title").textContent(), "Replaced workflow");
});

test("save, reopen, rejected import, and validation feedback in the editor UI", { timeout: 30_000 }, async t => {
  const server = await startStaticServer();
  t.after(() => server.close());
  const browser = await launchBrowser();
  t.after(() => browser.close());

  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(5_000);
  await page.goto(server.url);

  // Edit workflow ID in the overview inspector without losing input focus across keystrokes.
  const workflowIdInput = page.getByLabel("Workflow ID");
  await workflowIdInput.click();
  await workflowIdInput.fill("");
  await workflowIdInput.pressSequentially("custom-deploy-fix");
  assert.equal(await workflowIdInput.inputValue(), "custom-deploy-fix");
  const stillFocused = await workflowIdInput.evaluate(el => document.activeElement === el);
  assert.equal(stillFocused, true);

  // Edit trigger filters and prompt on the default canonical example.
  await page.locator('.ff-node[data-node-id="deploy-failure"] .ff-node-header').click();
  await page.getByLabel("Pipelines (comma-separated)").fill("deploy-prod");
  await page.locator('.ff-node[data-node-id="investigate-and-fix"] .ff-node-header').click();
  const updatedPrompt = "Fix the deploy-prod failure and verify with unit tests.";
  await page.getByLabel("Prompt", { exact: true }).fill(updatedPrompt);

  // Export runnable blueprint JSON via the editor API.
  const exported = await page.evaluate(() => window.forgeFlowsEditor.exportBlueprint());
  assert.equal(exported.ok, true);
  assert.equal(exported.blueprint.id, "custom-deploy-fix");

  // Switch away, then reopen the exported blueprint and verify edits persisted.
  await page.getByLabel("Example").selectOption("empty");
  assert.equal(await page.locator(".ff-node").count(), 0);
  const reopened = await page.evaluate(raw => window.forgeFlowsEditor.importBlueprint(raw), exported.json);
  assert.equal(reopened.ok, true);
  assert.equal(await page.locator(".ff-node").count(), 4);
  await page.locator('.ff-node[data-node-id="investigate-and-fix"] .ff-node-header').click();
  assert.equal(await page.getByLabel("Prompt", { exact: true }).inputValue(), updatedPrompt);

  // Malformed import shows an alert banner and preserves the current graph.
  const badImport = await page.evaluate(() => window.forgeFlowsEditor.importBlueprint("{not json"));
  assert.equal(badImport.ok, false);
  await page.getByRole("alert").waitFor();
  assert.match(await page.getByRole("alert").textContent(), /Import rejected/);
  assert.equal(await page.locator(".ff-node").count(), 4);

  // Disconnecting a required input flags invalid wiring and blocks export.
  await page.locator('.ff-wire-group[data-from="fix-sandbox:sandbox"][data-to="investigate-and-fix:sandbox"] path.ff-wire-hit').click({ force: true });
  await page.getByRole("button", { name: "Disconnect" }).click();
  await page.getByRole("button", { name: "Export JSON" }).click();
  await page.getByRole("alert").waitFor();
  assert.match(await page.getByRole("alert").textContent(), /required input port is not connected/);
});
