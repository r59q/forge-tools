import assert from "node:assert/strict";
import { test } from "node:test";
import { defaultAutoSelectInstructions } from "../src/machine-specs.ts";
import {
  chatPreferencesKey,
  defaultChatPreferences,
  loadChatPreferences,
  resolveSettingsSection,
  sanitizeChatPreferences,
  saveChatPreferences,
  settingsNavGroups,
} from "../src/settings-state.ts";

function installMemoryStorage(t) {
  const store = new Map();
  const previous = globalThis.localStorage;
  globalThis.localStorage = {
    getItem: key => store.get(key) ?? null,
    setItem: (key, value) => { store.set(key, String(value)); },
    removeItem: key => { store.delete(key); },
    clear: () => { store.clear(); },
  };
  t.after(() => { globalThis.localStorage = previous; });
  return store;
}

test("settingsNavGroups exposes Personal to members and adds Workspace to admins", () => {
  const memberGroups = settingsNavGroups(false);
  assert.deepEqual(memberGroups.map(g => g.id), ["personal"]);
  assert.deepEqual(memberGroups[0].items.map(item => item.id), ["general", "account"]);

  const adminGroups = settingsNavGroups(true);
  assert.deepEqual(adminGroups.map(g => g.id), ["personal", "workspace"]);
  assert.deepEqual(adminGroups[1].items.map(item => item.id), ["forges", "machines", "providers", "users"]);
});

test("resolveSettingsSection clamps admin-only sections for members", () => {
  assert.equal(resolveSettingsSection(undefined, false), "general");
  assert.equal(resolveSettingsSection("account", false), "account");
  assert.equal(resolveSettingsSection("forges", false), "general");
  assert.equal(resolveSettingsSection("machines", false), "general");
  assert.equal(resolveSettingsSection("providers", false), "general");
  assert.equal(resolveSettingsSection("users", false), "general");

  assert.equal(resolveSettingsSection("forges", true), "forges");
  assert.equal(resolveSettingsSection("machines", true), "machines");
  assert.equal(resolveSettingsSection("providers", true), "providers");
  assert.equal(resolveSettingsSection("users", true), "users");
});

test("chat preferences persist, sanitize invalid values, and bound instruction length", t => {
  const store = installMemoryStorage(t);
  assert.deepEqual(loadChatPreferences("test-deploy"), defaultChatPreferences);

  const saved = saveChatPreferences({
    autoSelectMachine: true,
    autoSelectInstructions: "  Prefer GPU machines for ML jobs.  ",
  }, "test-deploy");
  assert.deepEqual(saved, {
    autoSelectMachine: true,
    autoSelectInstructions: "Prefer GPU machines for ML jobs.",
  });
  assert.deepEqual(loadChatPreferences("test-deploy"), saved);

  // Blank or malformed values fall back cleanly to defaults.
  assert.deepEqual(sanitizeChatPreferences({ autoSelectMachine: "yes", autoSelectInstructions: "   " }), {
    autoSelectMachine: false,
    autoSelectInstructions: defaultAutoSelectInstructions,
  });
  const longText = "x".repeat(2500);
  assert.equal(sanitizeChatPreferences({ autoSelectInstructions: longText }).autoSelectInstructions.length, 2000);

  store.set(chatPreferencesKey("test-deploy"), "{invalid-json");
  assert.deepEqual(loadChatPreferences("test-deploy"), defaultChatPreferences);
});
