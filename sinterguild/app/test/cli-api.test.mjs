import assert from "node:assert/strict";
import { test } from "node:test";
import {
  cliDisplayName,
  cliVersionLabel,
  listMachineCLIs,
  parseClientCLI,
  parseClientCLIList,
  resetMachineCLI,
  updateMachineCLI,
} from "../src/cli-api.ts";

test("parseClientCLI validates supported providers and formats versions cleanly", () => {
  assert.equal(cliDisplayName("agy"), "Antigravity");
  assert.equal(cliDisplayName("claude"), "Claude Code");
  assert.equal(cliDisplayName("codex"), "Codex");
  assert.equal(cliDisplayName("gemini"), "Gemini CLI");
  assert.equal(cliVersionLabel("0.169.0"), "v0.169.0");
  assert.equal(cliVersionLabel("v1.5.31"), "v1.5.31");
  assert.equal(cliVersionLabel(""), "Version unknown");

  assert.equal(parseClientCLI({ client: "unknown", version: "1.0.0" }), undefined);
  assert.deepEqual(parseClientCLIList({
    clients: [
      { client: "codex", version: "0.169.0", bundledVersion: "0.169.0", managed: false, updating: false, canUpdate: true },
      { client: "invalid", version: "9.9.9" },
    ],
  }), [{
    client: "codex",
    version: "0.169.0",
    bundledVersion: "0.169.0",
    managed: false,
    updating: false,
    canUpdate: true,
  }]);
});

test("CLI API lists, updates, resets, and gracefully handles 404/501 on older workers", async t => {
  const calls = [];
  const replies = [
    new Response("", { status: 404 }),
    Response.json({
      clients: [{ client: "codex", version: "0.169.0", bundledVersion: "0.169.0", managed: false, updating: false, canUpdate: true }],
    }),
    Response.json({ client: "codex", version: "0.169.0", bundledVersion: "0.169.0", managed: false, updating: true, canUpdate: true }),
    Response.json({ client: "codex", version: "0.169.0", bundledVersion: "0.169.0", managed: false, updating: false, canUpdate: true }),
  ];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method ?? "GET", options.headers.get("authorization")]);
    return replies.shift();
  });

  const signal = new AbortController().signal;
  assert.equal(await listMachineCLIs("operator", "default", signal), undefined);
  const listed = await listMachineCLIs("operator", "default", signal);
  assert.equal(listed?.length, 1);
  assert.equal(listed?.[0].version, "0.169.0");

  const updating = await updateMachineCLI("operator", "default", "codex", signal);
  assert.equal(updating.updating, true);

  const reset = await resetMachineCLI("operator", "default", "codex", signal);
  assert.equal(reset.managed, false);

  assert.deepEqual(calls, [
    ["/api/setup/v1/chat-machines/default/cli", "GET", "Bearer operator"],
    ["/api/setup/v1/chat-machines/default/cli", "GET", "Bearer operator"],
    ["/api/setup/v1/chat-machines/default/cli/codex/update", "POST", "Bearer operator"],
    ["/api/setup/v1/chat-machines/default/cli/codex", "DELETE", "Bearer operator"],
  ]);
});
