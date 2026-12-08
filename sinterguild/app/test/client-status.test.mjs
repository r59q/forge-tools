import assert from "node:assert/strict";
import { test } from "node:test";
import { clientStatuses, readinessLabel, readyClients } from "../src/client-status.ts";

function status(client, source, state = "ready", extra = {}) {
  return { client, source, state, deploymentKey: false, canSaveKey: true, canSignIn: false, ...extra };
}

test("only ready sources in the matching credential scope become chat choices", () => {
  const shared = [
    status("codex", "saved"), status("claude", "environment", "needs_attention"), status("gemini", "account"),
  ];
  const account = [status("codex", "account"), status("claude", "saved"), status("gemini", "")];
  assert.deepEqual(readyClients(shared, account), [
    { client: "codex", label: "Codex", credentialSource: "saved" },
    { client: "codex", label: "Codex", credentialSource: "account" },
  ]);
  assert.deepEqual(readyClients([], []), []);
});

test("status parsing drops private fields and rejects ambiguous or invalid status", () => {
  const ready = status("gemini", "environment", "ready", { deploymentKey: true });
  assert.deepEqual(clientStatuses({ clients: [{ ...ready, key: "ignored", instruction: "ignored" }] }), [ready]);
  for (const clients of [
    [ready, ready],
    [status("unrecognized", "saved")],
    [status("codex", "unknown")],
    [status("codex", "saved", "ready", { canSignIn: "true" })],
    [null],
  ]) {
    assert.throws(() => clientStatuses({ clients }));
  }
});

test("readiness labels describe the effective billing method in both scopes", () => {
  assert.equal(readinessLabel(status("gemini", "environment")), "Ready · Deployment API key");
  assert.equal(readinessLabel(status("claude", "saved", "needs_attention")), "Needs attention · Saved API key");
  assert.equal(readinessLabel(status("codex", "account", "needs_setup")), "Needs setup · Provider account");
  assert.equal(readinessLabel(status("codex", "", "needs_setup")), "Needs setup · No credential method selected");
  assert.equal(readinessLabel(), "Unavailable");
});
