import assert from "node:assert/strict";
import { test } from "node:test";
import { chatToken } from "./fixture.mjs";
import { action, openApp } from "./machine-setup-fixture.mjs";

test("built-in server starts disabled, gates AI providers and New chat, and can be added and removed", { timeout: 25_000 }, async t => {
  const { page } = await openApp(t);

  // Step 1 -> Step 2: no machines exist initially.
  await action(page, "Next: Machines").click();
  await page.getByRole("heading", { name: "Add machines" }).waitFor();
  await page.getByRole("status").getByText("No machines have been added.").waitFor();
  await page.getByRole("heading", { name: "Add built-in server", exact: true }).waitFor();

  // Step 2 -> Step 3 with 0 machines shows guidance and jumps back to Step 2.
  await action(page, "Next: AI providers").click();
  await page.getByText("Add a machine first to configure AI providers.", { exact: true }).waitFor();
  await action(page, "Go to Machines").click();
  await page.getByRole("heading", { name: "Add machines" }).waitFor();

  // Opening Chats with 0 machines loads cleanly and New chat explains why creation is blocked.
  await action(page, "3. AI providers").click();
  await action(page, "Open SinterGuild").click();
  await page.getByLabel("Chat service token").fill(chatToken);
  await action(page, "Open chats").click();
  await page.getByText("No active chats.", { exact: true }).waitFor();
  await page.getByText("No machines are configured yet. Open Setup to add a machine before creating a chat.", { exact: true }).waitFor();

  // Return to Setup -> Step 2 -> add built-in server with a custom display name.
  await action(page, "Setup").click();
  await action(page, "2. Machines").click();
  const builtInName = page.getByLabel("Built-in server name");
  await builtInName.fill("My server");
  await action(page, "Add built-in server").click();

  const row = page.locator(".machine-row").filter({ has: page.getByRole("heading", { name: "My server", exact: true }) });
  await row.getByText("Built-in", { exact: true }).waitFor();
  await row.getByText("Checkout access: All connected forges", { exact: true }).waitFor();
  assert.equal(await page.getByRole("heading", { name: "Add built-in server", exact: true }).count(), 0);

  // Open client setup for the built-in server -> Step 3 shows AI providers for My server.
  await action(row, "Open client setup").click();
  await page.getByRole("heading", { name: "AI providers for My server", exact: true }).waitFor();
  await page.getByRole("region", { name: "Gemini CLI", exact: true }).waitFor();

  // Return to Step 2 and remove the built-in server via the confirmation dialog.
  await action(page, "2. Machines").click();
  await action(row, "Remove machine").click();
  const dialog = page.getByRole("dialog", { name: "Remove My server?" });
  await dialog.waitFor();
  await action(dialog, "Remove machine").click();
  await page.getByRole("status").getByText("No machines have been added.").waitFor();
  await page.getByRole("heading", { name: "Add built-in server", exact: true }).waitFor();
});
