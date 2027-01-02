import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, resolve } from "node:path";
import { test } from "node:test";
import { chromium } from "playwright";

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
};

async function servePreview(rootDir = resolve("dist/web")) {
  const srv = createServer(async (req, res) => {
    const pathname = new URL(req.url ?? "/", "http://127.0.0.1").pathname;
    const target = resolve(rootDir, pathname === "/" ? "index.html" : pathname.slice(1));
    if (target !== rootDir && !target.startsWith(`${rootDir}/`)) {
      res.writeHead(404).end();
      return;
    }
    try {
      const body = await readFile(target);
      res.writeHead(200, { "Content-Type": MIME[extname(target)] ?? "application/octet-stream" });
      res.end(body);
    } catch {
      res.writeHead(404).end();
    }
  });
  await new Promise(done => srv.listen(0, "127.0.0.1", done));
  const addr = srv.address();
  const port = typeof addr === "object" && addr ? addr.port : 0;
  return {
    url: `http://127.0.0.1:${port}`,
    close: () => new Promise(done => srv.close(done)),
  };
}

async function launchChromium() {
  return chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE || undefined });
}

test("linked-text renderer: hover preview card, disambiguation popover, and callback resolution", { timeout: 30_000 }, async t => {
  const preview = await servePreview();
  t.after(() => preview.close());
  const browser = await launchChromium();
  t.after(() => browser.close());

  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  page.setDefaultTimeout(5_000);
  await page.goto(preview.url);

  // Verify linked text renders resolved mentions, inline code, ambiguous mention, and unresolved badge.
  const issue42 = page.locator('.fl-mention[data-uri="forge://issue/gh%2Fr59q%2Fforge-tools/42"]');
  await issue42.waitFor();
  assert.equal(await issue42.textContent(), "#42");
  assert.equal(await page.locator(".fl-mention-code").textContent(), "Engine.Link");
  assert.equal(await page.locator(".fl-unresolved-pill").textContent(), "[[UnknownNote]]");

  // Hover resolved mention #42 and verify hover preview card content.
  await issue42.hover();
  const card = page.locator(".fl-preview-card");
  await card.waitFor();
  assert.match(await card.textContent(), /Issue/);
  assert.match(await card.textContent(), /Forge-linker: Forge-wide auto-linking/);
  assert.match(await card.textContent(), /forge:\/\/issue\/gh%2Fr59q%2Fforge-tools\/42/);
  assert.match(await card.textContent(), /state: open/);

  // Click ambiguous mention #12 to open disambiguation popover and pick candidate 2.
  const ambiguous = page.locator('.fl-mention[data-status="ambiguous"]');
  await ambiguous.click();
  const popover = page.locator(".fl-disambiguation-popover");
  await popover.waitFor();
  assert.equal(await popover.locator(".fl-candidate-option").count(), 2);

  await popover.locator('.fl-candidate-option[data-uri="forge://issue/fj%2Fteam%2Fsinterguild/12"]').click();
  assert.equal(await page.locator(".fl-disambiguation-popover").count(), 0);
  assert.equal(await page.locator('.fl-mention[data-status="ambiguous"]').count(), 0);

  // Confirm span became resolved in place and host callback fired.
  const resolved12 = page.locator('.fl-mention[data-uri="forge://issue/fj%2Fteam%2Fsinterguild/12"]');
  await resolved12.waitFor();
  const recorded = await page.evaluate(() => window.forgeLinkerPreview?.resolutions ?? []);
  assert.deepEqual(recorded, [{ matchedText: "#12", uri: "forge://issue/fj%2Fteam%2Fsinterguild/12" }]);
});

test("Obsidian-style link web: focus switching, Direct/Expanded toggle, filters, pan/zoom, keyboard, and backlinks", { timeout: 30_000 }, async t => {
  const preview = await servePreview();
  t.after(() => preview.close());
  const browser = await launchChromium();
  t.after(() => browser.close());

  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  page.setDefaultTimeout(5_000);
  await page.goto(preview.url);

  // Initial focus is #42 with incoming backlinks and excerpts visible.
  const summary = page.locator(".fl-focus-summary");
  await summary.waitFor();
  assert.match(await summary.textContent(), /#42 Forge-linker epic/);
  const backlinksSection = page.locator('[data-section="backlinks"]');
  assert.match(await backlinksSection.textContent(), /Implements service API for #42 with SQLite catalogs\./);

  const directCount = await page.locator(".fl-web-node").count();
  assert.ok(directCount >= 3);

  // Switch to Expanded mode and verify additional multi-hop nodes appear.
  await page.getByRole("button", { name: "Expanded" }).click();
  const expandedCount = await page.locator(".fl-web-node").count();
  assert.ok(expandedCount > directCount, `expandedCount (${expandedCount}) should exceed directCount (${directCount})`);

  // Filter out "symbol" nodes and confirm symbol node disappears, then re-enable.
  const symbolFilter = page.locator('.fl-kind-chip[data-filter-kind="symbol"]');
  await symbolFilter.click();
  assert.equal(await page.locator('.fl-web-node[data-node-kind="symbol"]').count(), 0);
  await symbolFilter.click();
  assert.ok(await page.locator('.fl-web-node[data-node-kind="symbol"]').count() >= 1);

  // Click PR #348 node in the SVG web to shift focus and verify synced backlinks update.
  await page.locator('.fl-web-node[data-node-key="forge://change/gh%2Fr59q%2Fforge-tools/348"]').click();
  assert.match(await summary.textContent(), /PR #348 Linker service/);
  assert.match(await backlinksSection.textContent(), /Merge adapters and on-demand lookup after PR #348\./);

  // Click the backlink item to jump focus to the referring commit node.
  await backlinksSection.locator('.fl-backlink-target[data-node-key*="010b4ee5"]').click();
  assert.match(await summary.textContent(), /010b4ee5 adapters merge/);
  assert.match(await backlinksSection.textContent(), /CI pipeline #901 verified 010b4ee5 with -race\./);

  // Verify zoom button and pointer drag pan mutate the SVG world transform.
  const world = page.locator(".fl-web-world");
  const transformBefore = await world.getAttribute("transform");
  await page.getByRole("button", { name: "Zoom in" }).click();
  const transformAfterZoom = await world.getAttribute("transform");
  assert.notEqual(transformBefore, transformAfterZoom);

  const svgBox = await page.locator(".fl-web-svg").boundingBox();
  assert.ok(svgBox);
  await page.mouse.move(svgBox.x + 20, svgBox.y + 20);
  await page.mouse.down();
  await page.mouse.move(svgBox.x + 90, svgBox.y + 65, { steps: 5 });
  await page.mouse.up();
  const transformAfterPan = await world.getAttribute("transform");
  assert.notEqual(transformAfterZoom, transformAfterPan);

  // Verify keyboard navigation on SVG canvas moves selection and focuses on Enter.
  const svgCanvas = page.locator(".fl-web-svg");
  const focusBeforeKey = await summary.textContent();
  await svgCanvas.focus();
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("Enter");
  const focusAfterKey = await summary.textContent();
  assert.notEqual(focusBeforeKey, focusAfterKey);
});
