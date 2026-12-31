import assert from "node:assert/strict";
import { test } from "node:test";
import {
  initialWizardStep,
  nextWizardStep,
  previousWizardStep,
  setupBarSteps,
  setupBarStepState,
  wizardSteps,
  wizardStepState,
} from "../src/setup-wizard-state.ts";

test("wizard steps follow forges -> machines -> providers in strict linear order", () => {
  assert.deepEqual(wizardSteps.map(step => step.id), ["forges", "machines", "providers"]);
  assert.equal(initialWizardStep(false, false), "forges");
  assert.equal(initialWizardStep(true, false), "machines");
  assert.equal(initialWizardStep(true, true), "providers");

  assert.equal(nextWizardStep("forges"), "machines");
  assert.equal(nextWizardStep("machines"), "providers");
  assert.equal(nextWizardStep("providers"), undefined);

  assert.equal(previousWizardStep("forges"), undefined);
  assert.equal(previousWizardStep("machines"), "forges");
  assert.equal(previousWizardStep("providers"), "machines");
});

test("wizardStepState reflects active step, progress, and step order", () => {
  const empty = { forgesConnected: 0, machinesReady: 0, providersReady: 0 };
  assert.equal(wizardStepState("forges", "forges", empty), "active");
  assert.equal(wizardStepState("machines", "forges", empty), "upcoming");
  assert.equal(wizardStepState("providers", "forges", empty), "upcoming");

  const withForge = { forgesConnected: 1, machinesReady: 0, providersReady: 0 };
  assert.equal(wizardStepState("forges", "machines", withForge), "done");
  assert.equal(wizardStepState("machines", "machines", withForge), "active");
  assert.equal(wizardStepState("providers", "machines", withForge), "upcoming");

  const allReady = { forgesConnected: 1, machinesReady: 1, providersReady: 2 };
  assert.equal(wizardStepState("forges", "providers", allReady), "done");
  assert.equal(wizardStepState("machines", "providers", allReady), "done");
  assert.equal(wizardStepState("providers", "forges", allReady), "done");
});

test("setupBarSteps includes Step 1 Admin account only in browser-auth mode", () => {
  assert.deepEqual(setupBarSteps(false).map(step => step.label), [
    "1. Forge connections",
    "2. Machines",
    "3. AI providers",
  ]);
  assert.deepEqual(setupBarSteps(true).map(step => step.label), [
    "1. Admin account",
    "2. Forge connections",
    "3. Machines",
    "4. AI providers",
  ]);

  const empty = { forgesConnected: 0, machinesReady: 0, providersReady: 0 };
  assert.equal(setupBarStepState("admin", "admin", empty), "active");
  assert.equal(setupBarStepState("forges", "admin", empty), "upcoming");
  assert.equal(setupBarStepState("machines", "admin", empty), "upcoming");
  assert.equal(setupBarStepState("providers", "admin", empty), "upcoming");

  assert.equal(setupBarStepState("admin", "forges", empty), "done");
  assert.equal(setupBarStepState("forges", "forges", empty), "active");
});
