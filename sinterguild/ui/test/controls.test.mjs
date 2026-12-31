import assert from "node:assert/strict";
import { after, before, beforeEach, test } from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createServer } from "vite";

let browser;
let server;
let url;

before(async () => {
  server = await createServer({
    root: fileURLToPath(new URL(".", import.meta.url)),
    // The preview suite optimizes a different entry point in parallel.
    cacheDir: fileURLToPath(new URL("../node_modules/.vite-controls", import.meta.url)),
    optimizeDeps: { entries: ["index.html"] },
    server: { host: "127.0.0.1", port: 0 },
  });
  await server.listen();
  url = server.resolvedUrls.local[0];
  browser = await chromium.launch({
    headless: true,
    executablePath: process.env.SINTERGUILD_CHROMIUM,
  });
});

after(async () => {
  await browser?.close();
  await server?.close();
});

let page;
beforeEach(async context => {
  const session = await browser.newContext({ viewport: { width: 320, height: 480 } });
  context.after(() => session.close());
  page = await session.newPage();
});

async function assertFocused(locator) {
  await locator.and(page.locator(":focus")).waitFor();
}

test("fields, actions and feedback use accessible names and states", async () => {
  await page.goto(url, { waitUntil: "networkidle" });
  const field = page.getByRole("textbox", { name: "Worker name" });
  await field.waitFor();
  await page.keyboard.press("Tab");
  await assertFocused(field);
  assert.equal(await field.getAttribute("aria-invalid"), "true");
  assert.match(await field.ariaSnapshot(), /textbox "Worker name"/);
  const descriptionIds = (await field.getAttribute("aria-describedby")).split(" ");
  const descriptions = await page.locator("[id]").evaluateAll(
    (elements, ids) => ids.map(id => elements.find(element => element.id === id)?.textContent), descriptionIds,
  );
  assert.deepEqual(descriptions, ["Use a short name.", "Name is required."]);
  const focus = await field.evaluate(input => {
    const style = getComputedStyle(input);
    return { color: style.outlineColor, style: style.outlineStyle, width: style.outlineWidth };
  });
  assert.deepEqual(focus, { color: "rgb(65, 98, 124)", style: "solid", width: "2px" });
  assert.equal(await page.getByRole("textbox", { name: "Locked name" }).isDisabled(), true);

  const region = page.getByRole("combobox", { name: "Region" });
  await page.keyboard.press("Tab");
  await assertFocused(region);
  await page.keyboard.press("ArrowDown");
  assert.equal(await region.inputValue(), "south");
  const save = page.getByRole("button", { name: "Save" });
  await page.keyboard.press("Tab");
  await assertFocused(save);
  await page.keyboard.press("Enter");
  const pending = page.getByRole("button", { name: "Saving…" });
  await assertFocused(pending);
  assert.equal(await pending.getAttribute("aria-disabled"), "true");
  assert.equal(await pending.getAttribute("aria-busy"), "true");
  assert.equal(await page.getByRole("button", { name: "Unavailable" }).isDisabled(), true);
  await page.getByRole("alert").filter({ hasText: "Could not connect" }).waitFor();
  await page.getByRole("status").filter({ hasText: "Connection saved" }).waitFor();
  await page.locator('[data-slot="badge"]').getByText("Waiting").waitFor();
});

test("dialog traps keyboard focus, fits the mobile viewport and restores focus", async () => {
  await page.goto(url);
  const trigger = page.getByRole("button", { name: "Open settings" });
  await trigger.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "Worker settings" });
  await dialog.waitFor();
  const field = dialog.getByRole("textbox", { name: "Display name" });
  const close = dialog.getByRole("button", { name: "Close" });
  await assertFocused(field);
  assert.match(await dialog.ariaSnapshot(), /Edit the synthetic worker/);

  await page.keyboard.press("Shift+Tab");
  await assertFocused(close);
  await page.keyboard.press("Tab");
  await assertFocused(field);
  const bounds = await dialog.boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 320);
  assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= 480);
  assert.equal(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth), true);

  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await assertFocused(trigger);
});

test("menu skips disabled items, activates by keyboard and restores focus", async () => {
  await page.goto(url);
  const trigger = page.getByRole("button", { name: "Worker actions" });
  await trigger.focus();
  await page.keyboard.press("ArrowDown");
  const menu = page.getByRole("menu", { name: "Worker actions" });
  const inspect = menu.getByRole("menuitem", { name: "Inspect" });
  const archive = menu.getByRole("menuitem", { name: "Archive" });
  await assertFocused(inspect);
  const bounds = await menu.boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 320);
  assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= 480);
  assert.equal(await menu.getByRole("menuitem", { name: "Delete" }).isDisabled(), true);
  await page.keyboard.press("ArrowDown");
  await assertFocused(archive);
  await page.keyboard.press("Enter");
  await page.getByText("Archived", { exact: true }).waitFor();
  await assertFocused(trigger);

  await page.keyboard.press("Enter");
  await assertFocused(inspect);
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "hidden" });
  await assertFocused(trigger);
});

test("popover anchors to its trigger, fits the mobile viewport and restores focus on escape", async () => {
  await page.goto(url);
  const trigger = page.getByRole("button", { name: "Open popover" });
  await trigger.focus();
  await page.keyboard.press("Enter");
  const content = page.locator('[data-slot="popover-content"]');
  await content.waitFor();
  await content.getByText("Popover panel content", { exact: true }).waitFor();
  const bounds = await content.boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 320);
  assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= 480);

  await page.keyboard.press("Escape");
  await content.waitFor({ state: "hidden" });
  await assertFocused(trigger);
});

test("card, switch, checkbox, tabs, collapsible, avatar and command operate accessibly", async () => {
  await page.goto(url);
  await page.getByText("NA", { exact: true }).waitFor();
  const autoSwitch = page.getByLabel("Auto mode");
  await autoSwitch.check();
  assert.equal(await autoSwitch.isChecked(), true);

  const approveBox = page.getByRole("checkbox", { name: "Approve worker" });
  await approveBox.check();
  assert.equal(await approveBox.isChecked(), true);

  await page.getByRole("tab", { name: "Tab two" }).click();
  await page.getByText("Second tab body", { exact: true }).waitFor();

  await page.getByRole("button", { name: "Toggle details" }).click();
  await page.getByText("Expanded detail row", { exact: true }).waitFor();

  await page.getByRole("option", { name: "Gemini Neon" }).click();
  await page.getByText("Chosen: Neon", { exact: true }).waitFor();
});

const code = `name: synthetic\r\n  literal: <img src=x onerror=alert(1)>\n\t${"x".repeat(240)}  \n`;

test("code block preserves whitespace, wraps long lines and copies the original string", async () => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      value: {
        writeText: value => new Promise(resolve => {
          window.clipboardWrites ??= [];
          window.clipboardWrites.push(value);
          window.completeCopy = resolve;
        }),
      },
    });
  });
  await page.goto(url);
  const input = page.getByRole("textbox", { name: "Setup commands" });
  const copy = page.getByRole("button", { name: "Copy Setup commands" });
  assert.equal(await input.inputValue(), code.replaceAll("\r\n", "\n"));
  assert.equal(await input.getAttribute("readonly"), "");
  assert.equal(await page.locator("img").count(), 0);
  assert.equal(await input.evaluate(element => element.scrollWidth <= element.clientWidth), true);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);

  await copy.focus();
  await page.keyboard.press("Enter");
  const pending = page.getByRole("button", { name: "Copying…" });
  await assertFocused(pending);
  await page.keyboard.press("Space");
  assert.deepEqual(await page.evaluate(() => window.clipboardWrites), [code]);
  await page.evaluate(() => window.completeCopy());
  await page.getByRole("status").filter({ hasText: "Copied to clipboard." }).waitFor();
  await assertFocused(copy);
});

test("clipboard failure selects the visible text and announces manual copying", async () => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: () => Promise.reject(new Error("Clipboard denied")) },
    });
  });
  await page.goto(url);
  await page.getByRole("button", { name: "Copy Setup commands" }).click();
  await page.getByRole("status").filter({ hasText: "Copy the selected text manually." }).waitFor();
  const input = page.getByRole("textbox", { name: "Setup commands" });
  await assertFocused(input);
  const selected = await input.evaluate(element => element.value.slice(element.selectionStart, element.selectionEnd));
  assert.equal(selected, code.replaceAll("\r\n", "\n"));
});
