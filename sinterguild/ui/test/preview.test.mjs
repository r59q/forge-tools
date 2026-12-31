import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createServer } from "vite";

let server;
let browser;
let url;

before(async () => {
  server = await createServer({
    configFile: fileURLToPath(new URL("../preview/vite.config.mjs", import.meta.url)),
    server: { port: 0 },
  });
  await server.listen();
  url = server.resolvedUrls.local[0];
  browser = await chromium.launch({ executablePath: process.env.SINTERGUILD_CHROMIUM });
});

after(async () => {
  await browser?.close();
  await server?.close();
});

for (const width of [320, 1280]) {
  test(`preview works without service APIs at ${width}px`, { timeout: 30_000 }, async t => {
    const viewport = { width, height: width === 320 ? 480 : 800 };
    const context = await browser.newContext({ viewport, permissions: ["clipboard-read", "clipboard-write"] });
    t.after(() => context.close());
    const page = await context.newPage();
    const unexpected = [];
    const errors = [];
    await page.route("**/*", route => {
      const request = route.request();
      const target = new URL(request.url());
      const asset = ["document", "script", "stylesheet", "image"].includes(request.resourceType());
      if (target.origin === new URL(url).origin && !target.pathname.startsWith("/api/") && asset) {
        return route.continue();
      }
      unexpected.push(request.url());
      return route.abort();
    });
    page.on("pageerror", error => errors.push(error.message));

    await page.goto(url);
    await page.getByRole("heading", { name: "SinterGuild controls preview" }).waitFor();
    await checkLayout(page, width);
    await checkSignIn(page);
    await checkRepositoryPicker(page);
    await checkInstructions(page, viewport);
    await checkChatMenu(page);
    assert.deepEqual(unexpected, []);
    assert.deepEqual(errors, []);
  });
}

async function checkLayout(page, width) {
  const signIn = await page.getByRole("region", { name: "Sign in" }).boundingBox();
  const picker = await page.getByRole("region", { name: "Repository picker" }).boundingBox();
  if (width === 320) {
    assert.equal(signIn.x, picker.x);
    assert.ok(picker.y >= signIn.y + signIn.height);
  } else {
    assert.equal(signIn.y, picker.y);
    assert.ok(picker.x >= signIn.x + signIn.width);
  }
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
}

async function checkSignIn(page) {
  const token = page.getByLabel("Chat service token");
  await page.keyboard.press("Tab");
  await expectFocused(page, token);
  const focus = await token.evaluate(input => {
    const style = getComputedStyle(input);
    return { color: style.outlineColor, style: style.outlineStyle, width: style.outlineWidth };
  });
  assert.deepEqual(focus, { color: "rgb(65, 98, 124)", style: "solid", width: "2px" });
  await page.keyboard.type("wrong-fixture");
  await page.keyboard.press("Enter");
  await page.getByRole("alert").filter({ hasText: "The sample token was rejected." }).waitFor();
  assert.equal(await token.getAttribute("aria-invalid"), "true");
  await token.fill("fixture-chat-token");
  await page.keyboard.press("Enter");
  await page.getByRole("status").filter({ hasText: "Signed in" }).waitFor();
}

async function checkRepositoryPicker(page) {
  const forge = page.getByLabel("Forge connection");
  const confirm = page.getByRole("button", { name: "Confirm repository" });
  assert.ok(await confirm.isDisabled());
  await forge.selectOption({ label: "Slow Forge" });
  assert.equal(await page.getByRole("button", { name: "Loading repositories…" }).getAttribute("aria-busy"), "true");
  await forge.selectOption({ label: "Empty Forge" });
  const repository = page.getByLabel("Repository", { exact: true });
  assert.ok(await repository.isDisabled());
  await page.getByRole("status").filter({ hasText: "No repositories found" }).waitFor();
  await forge.selectOption({ label: "Example Forge" });
  await repository.selectOption("acme/workshop");
  await confirm.press("Enter");
  await page.getByRole("status").filter({ hasText: "Repository selected" }).waitFor();
}

async function checkInstructions(page, viewport) {
  const trigger = page.getByRole("button", { name: "View setup instructions" });
  await trigger.press("Enter");
  const dialog = page.getByRole("dialog", { name: "Workshop runner setup" });
  const code = dialog.getByLabel("Setup commands");
  await expectFocused(page, code);
  const bounds = await dialog.boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= viewport.width);
  assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= viewport.height);
  await page.keyboard.press("Shift+Tab");
  await expectFocused(page, dialog.getByRole("button", { name: "Close" }));
  await page.keyboard.press("Tab");
  await expectFocused(page, code);
  await page.keyboard.press("Tab");
  await expectFocused(page, dialog.getByRole("button", { name: "Copy Setup commands" }));
  await page.keyboard.press("Enter");
  await dialog.getByRole("status").filter({ hasText: "Copied to clipboard." }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), await code.inputValue());
  const enrollment = dialog.getByLabel("Enrollment code");
  assert.equal(await enrollment.getAttribute("readonly"), "");
  await dialog.getByRole("button", { name: "Copy enrollment code" }).press("Enter");
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "preview-enrollment");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await expectFocused(page, trigger);
}

async function checkChatMenu(page) {
  const trigger = page.getByRole("button", { name: "Chat actions" });
  await trigger.press("ArrowDown");
  const menu = page.getByRole("menu", { name: "Chat actions" });
  await expectFocused(page, menu.getByRole("menuitem", { name: "Show worktree" }));
  assert.ok(await menu.getByRole("menuitem", { name: "Resume chat" }).isDisabled());
  await page.keyboard.press("ArrowDown");
  await expectFocused(page, menu.getByRole("menuitem", { name: "Close chat" }));
  await page.keyboard.press("Enter");
  await page.getByRole("status").filter({ hasText: "No chat open" }).waitFor();
  await expectFocused(page, trigger);
}

async function expectFocused(page, locator) {
  await locator.and(page.locator(":focus")).waitFor();
}
