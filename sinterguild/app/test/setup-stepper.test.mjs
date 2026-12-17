import assert from "node:assert/strict";
import { test } from "node:test";
import {
  clientMethods,
  clientSummaries,
  initialStepperState,
  reconcileStepperState,
  resetToClientSelection,
  scopeChanged,
  selectClient,
  selectMethod,
  stepBack,
} from "../src/setup-stepper.ts";

function status(client, extra = {}) {
  return {
    client,
    source: "",
    state: "needs_setup",
    deploymentKey: false,
    canSaveKey: false,
    canSignIn: false,
    ...extra,
  };
}

test("stepper transitions follow 1 -> 2 -> 3 and back cleanly with capability gating", () => {
  const shared = [
    status("gemini", { source: "environment", canSaveKey: true }),
    status("codex", { source: "saved", canSaveKey: true, canSignIn: true }),
  ];
  const account = [status("codex", { source: "account", canSignIn: true })];

  assert.deepEqual(initialStepperState(), { step: 1 });
  assert.deepEqual(selectClient("agy", shared, account), { step: 1 });

  const step2 = selectClient("codex", shared, account);
  assert.deepEqual(step2, { step: 2, client: "codex" });

  // Subscription is available without a connected subscriber (auto-provisions in step 3).
  const step3Sub = selectMethod(step2, "subscription", shared, account, "none");
  assert.deepEqual(step3Sub, { step: 3, client: "codex", method: "subscription" });
  assert.deepEqual(stepBack(step3Sub), { step: 2, client: "codex" });

  // A denied subscriber blocks subscription until reconnected or disconnected.
  assert.deepEqual(selectMethod(step2, "subscription", shared, account, "denied"), step2);
  assert.deepEqual(selectMethod(step2, "subscription", shared, account, "verified"), step3Sub);

  const step3Key = selectMethod(step2, "api_key", shared, account, "none");
  assert.deepEqual(step3Key, { step: 3, client: "codex", method: "api_key" });
  assert.deepEqual(resetToClientSelection(), { step: 1 });
  assert.deepEqual(stepBack(step2), { step: 1 });
  assert.deepEqual(stepBack({ step: 1 }), { step: 1 });
});

test("scope changes trigger stepper reset on operator, machine, or subscriber change", () => {
  const base = { operator: "op-1", machineId: "machine-a", subscriber: "sub-1" };
  assert.equal(scopeChanged(base, { ...base }), false);
  assert.equal(scopeChanged(base, { ...base, machineId: "machine-b" }), true);
  assert.equal(scopeChanged(base, { ...base, machineId: undefined }), true);
  assert.equal(scopeChanged(base, { ...base, operator: "op-2" }), true);
  assert.equal(scopeChanged(base, { ...base, subscriber: undefined }), true);
});

test("reconcileStepperState steps back when capabilities shrink or machine disconnects", () => {
  const agyBoth = status("agy", { canSaveKey: true, canSignIn: true });
  const agyAccount = status("agy", { source: "account", canSaveKey: true, canSignIn: true });
  const step3Sub = { step: 3, client: "agy", method: "subscription" };

  assert.deepEqual(reconcileStepperState(step3Sub, [agyBoth], [agyAccount], "verified"), step3Sub);
  // No subscriber yet -> stay in step 3 so automatic provisioning or retry can run.
  assert.deepEqual(reconcileStepperState(step3Sub, [agyBoth], [], "none"), step3Sub);
  // Connected subscriber denied -> fall back to step 2.
  assert.deepEqual(reconcileStepperState(step3Sub, [agyBoth], [], "denied"), { step: 2, client: "agy" });
  // Sign-in capability removed -> fall back to step 2.
  const agyNone = status("agy", { canSaveKey: false, canSignIn: false });
  assert.deepEqual(reconcileStepperState(step3Sub, [agyNone], [agyNone], "verified"), { step: 2, client: "agy" });
  // Client disappears (e.g. machine offline 503) -> fall back to step 1.
  assert.deepEqual(reconcileStepperState(step3Sub, [], [], "none"), { step: 1 });
  assert.deepEqual(reconcileStepperState({ step: 2, client: "agy" }, [], [], "none"), { step: 1 });
});

test("clientSummaries projects all four clients with concise shared and account readiness", () => {
  const shared = [
    status("gemini", { source: "environment", state: "ready", deploymentKey: true, canSaveKey: true }),
    status("claude", { source: "saved", state: "needs_attention", canSaveKey: true }),
    status("codex", { source: "environment", state: "needs_setup", canSaveKey: true, canSignIn: true }),
  ];
  const account = [status("codex", { source: "account", state: "ready", canSignIn: true })];

  const unverified = clientSummaries(shared, account, false);
  assert.deepEqual(
    unverified.map(({ client, available, badge, account: acc }) => [client, available, badge.label, Boolean(acc)]),
    [
      ["gemini", true, "Ready", false],
      ["claude", true, "Needs attention", false],
      ["codex", true, "Needs setup", false],
      ["agy", false, "Unavailable", false],
    ],
  );

  const verified = clientSummaries(shared, account, true);
  const codex = verified.find(entry => entry.client === "codex");
  assert.equal(codex?.badge.label, "Ready");
  assert.equal(codex?.badge.tone, "success");
  assert.equal(codex?.account?.state, "ready");
});

test("clientMethods enforces deployment-reported capabilities across gemini, claude, codex, and agy", () => {
  const gemini = clientMethods("gemini", status("gemini", { canSaveKey: true, canSignIn: false }));
  assert.equal(gemini.apiKey.available, true);
  assert.equal(gemini.subscription.supported, false);
  assert.equal(gemini.subscription.available, false);
  assert.match(gemini.subscription.reason ?? "", /private Google sign-in channel.*API key/i);

  const claude = clientMethods("claude", status("claude", { canSaveKey: true, canSignIn: false }));
  assert.equal(claude.apiKey.available, true);
  assert.match(claude.apiKey.description, /Anthropic API key.*explicit billing decision/i);
  assert.equal(claude.subscription.available, false);
  assert.match(claude.subscription.reason ?? "", /private terminal running Claude Code/i);

  const codexKeyOnly = clientMethods("codex", status("codex", { canSaveKey: true, canSignIn: false }));
  assert.equal(codexKeyOnly.subscription.available, false);
  assert.match(codexKeyOnly.subscription.reason ?? "", /ChatGPT device sign-in is unavailable.*OpenAI API key/i);

  const codexNoSub = clientMethods("codex", status("codex", { canSaveKey: true, canSignIn: true }), undefined, "none");
  assert.equal(codexNoSub.subscription.supported, true);
  assert.equal(codexNoSub.subscription.available, true);
  assert.equal(codexNoSub.subscription.badge.label, "Available");
  assert.equal(codexNoSub.subscription.reason, undefined);

  const codexDeniedSub = clientMethods("codex", status("codex", { canSaveKey: true, canSignIn: true }), undefined, "denied");
  assert.equal(codexDeniedSub.subscription.supported, true);
  assert.equal(codexDeniedSub.subscription.available, false);
  assert.equal(codexDeniedSub.subscription.badge.label, "Subscriber required");
  assert.match(codexDeniedSub.subscription.reason ?? "", /connected Forge subscriber was not accepted/);

  // Test all four agy capability combinations without fixed support or Google assumptions.
  const agyNone = clientMethods("agy", status("agy", { canSaveKey: false, canSignIn: false, deploymentKey: false }));
  assert.equal(agyNone.apiKey.available, false);
  assert.equal(agyNone.subscription.available, false);
  assert.equal(agyNone.subscription.reason, "Antigravity account sign-in is unavailable on this deployment.");
  assert.doesNotMatch(`${agyNone.apiKey.reason} ${agyNone.subscription.reason}`, /Google/i);

  const agyDeployOnly = clientMethods(
    "agy",
    status("agy", { source: "environment", state: "ready", deploymentKey: true, canSaveKey: false, canSignIn: true }),
    status("agy", { source: "account", state: "needs_setup", deploymentKey: true, canSaveKey: false, canSignIn: true }),
    "verified",
  );
  assert.equal(agyDeployOnly.apiKey.available, false);
  assert.equal(agyDeployOnly.apiKey.badge.label, "Ready");
  assert.match(agyDeployOnly.apiKey.reason ?? "", /deployment API key is already configured/i);
  assert.equal(agyDeployOnly.subscription.available, true);
  assert.doesNotMatch(`${agyDeployOnly.apiKey.reason} ${agyDeployOnly.subscription.description}`, /Google/i);

  const agyKeyOnly = clientMethods("agy", status("agy", { canSaveKey: true, canSignIn: false }));
  assert.equal(agyKeyOnly.apiKey.available, true);
  assert.equal(agyKeyOnly.subscription.available, false);
  assert.match(agyKeyOnly.subscription.reason ?? "", /Antigravity account sign-in is unavailable.*API key/i);
  assert.doesNotMatch(`${agyKeyOnly.apiKey.description} ${agyKeyOnly.subscription.reason}`, /Google/i);

  const agyBoth = clientMethods(
    "agy",
    status("agy", { canSaveKey: true, canSignIn: true }),
    status("agy", { source: "account", state: "ready", canSaveKey: true, canSignIn: true }),
    "verified",
  );
  assert.equal(agyBoth.apiKey.available, true);
  assert.equal(agyBoth.subscription.available, true);
  assert.equal(agyBoth.subscription.badge.label, "Ready");
});
