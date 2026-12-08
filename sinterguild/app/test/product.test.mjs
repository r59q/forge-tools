import assert from "node:assert/strict";
import { test } from "node:test";
import { startFixture } from "./fixture.mjs";

test("the exported shell serves its Next.js bundles and permits its hydration scripts", async t => {
  const url = process.env.SINTERGUILD_TEST_URL ?? (await startFixture(t)).url;
  const response = await fetch(url);
  assert.equal(response.status, 200);
  assert.match(response.headers.get("content-type"), /^text\/html/);
  const policy = response.headers.get("content-security-policy");
  assert.match(policy, /script-src 'self' 'sha256-/);
  assert.doesNotMatch(policy, /unsafe-inline|unsafe-eval/);
  const shell = await response.text();
  assert.match(shell, /<title>SinterGuild<\/title>/);
  const assets = [...shell.matchAll(/(?:src|href)="(\/_next\/static\/[^"]+)"/g)].map(([, path]) => path);
  assert.ok(assets.some(path => path.endsWith(".js")));
  assert.ok(assets.some(path => path.endsWith(".css")));
  for (const path of new Set(assets)) {
    const asset = await fetch(url + path);
    assert.equal(asset.status, 200, path);
    const bytes = await asset.arrayBuffer();
    assert.ok(bytes.byteLength > 0);
    assert.equal(bytes.byteLength, Number(asset.headers.get("content-length")));
    assert.match(asset.headers.get("content-type"), path.endsWith(".js") ? /^text\/javascript/ : /^text\/css/);
  }
  for (const [method, path] of [["POST", "/"], ["GET", "/server.mjs"], ["GET", "/_next/static/missing.js"]]) {
    const denied = await fetch(url + path, { method });
    assert.equal(denied.status, 404, path);
  }
});
