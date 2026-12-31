import assert from "node:assert/strict";
import { test } from "node:test";
import {
  buildModelOptions,
  filterAndGroupModels,
  formatEffortLabel,
  resolveAgentModelAndEffort,
  resolveSelectedModel,
} from "../src/model-selector-state.ts";

test("buildModelOptions merges providers and automatically prefers account over key without a subscription selector", () => {
  const options = buildModelOptions([
    {
      client: "agy",
      label: "Antigravity",
      credentialSource: "environment",
      models: [
        { id: "gemini-4-neon-high", displayName: "Gemini 4 Neon (High)" },
        { id: "gemini-4-carbon", displayName: "Gemini 4 Carbon" },
      ],
    },
    {
      client: "codex",
      label: "Codex",
      credentialSource: "saved",
      models: [
        { id: "gpt-6-astra", displayName: "GPT-6-Astra", efforts: ["low", "high"], defaultEffort: "low" },
        { id: "gpt-5.6-api-only", displayName: "GPT-5.6 API", efforts: ["low", "medium"] },
      ],
    },
    {
      client: "agy",
      label: "Antigravity",
      credentialSource: "account",
      models: [
        { id: "gemini-4-neon-high", displayName: "Gemini 4 Neon (High)" },
        { id: "gemini-4-helium-high", displayName: "Gemini 4 Helium (High)" },
      ],
    },
    {
      client: "codex",
      label: "Codex",
      credentialSource: "account",
      models: [
        {
          id: "gpt-6-astra",
          displayName: "GPT-6-Astra",
          description: "Frontier coding model.",
          efforts: ["low", "medium", "high", "max", "ultra"],
          defaultEffort: "medium",
        },
        {
          id: "gpt-6.1-terra",
          displayName: "GPT-6.1 Terra",
          efforts: ["low", "medium", "high"],
          defaultEffort: "medium",
        },
      ],
    },
  ]);

  assert.deepEqual(options.map(({ key, client, credentialSource, model, efforts, defaultEffort }) => ({
    key, client, credentialSource, model, efforts, defaultEffort,
  })), [
    { key: "agy:gemini-4-neon-high", client: "agy", credentialSource: "account", model: "gemini-4-neon-high", efforts: [], defaultEffort: "" },
    { key: "agy:gemini-4-helium-high", client: "agy", credentialSource: "account", model: "gemini-4-helium-high", efforts: [], defaultEffort: "" },
    {
      key: "agy:gemini-4-carbon", client: "agy", credentialSource: "environment", model: "gemini-4-carbon",
      efforts: ["none", "low", "medium", "high", "xhigh", "max"], defaultEffort: "",
    },
    {
      key: "codex:gpt-6-astra", client: "codex", credentialSource: "account", model: "gpt-6-astra",
      efforts: ["low", "medium", "high", "max", "ultra"], defaultEffort: "medium",
    },
    {
      key: "codex:gpt-6.1-terra", client: "codex", credentialSource: "account", model: "gpt-6.1-terra",
      efforts: ["low", "medium", "high"], defaultEffort: "medium",
    },
    {
      key: "codex:gpt-5.6-api-only", client: "codex", credentialSource: "saved", model: "gpt-5.6-api-only",
      efforts: ["low", "medium"], defaultEffort: "",
    },
  ]);
});

test("buildModelOptions falls back cleanly when ready clients omit model catalogs", () => {
  const options = buildModelOptions([
    { client: "codex", label: "Codex", credentialSource: "environment" },
    { client: "codex", label: "Codex", credentialSource: "account" },
    { client: "gemini", label: "Gemini CLI", credentialSource: "saved" },
  ]);

  assert.deepEqual(options.map(({ key, client, credentialSource, model, displayName, isFallback, efforts }) => ({
    key, client, credentialSource, model, displayName, isFallback, effortsCount: efforts.length,
  })), [
    { key: "codex:", client: "codex", credentialSource: "account", model: "", displayName: "Codex", isFallback: true, effortsCount: 8 },
    { key: "gemini:", client: "gemini", credentialSource: "saved", model: "", displayName: "Gemini CLI", isFallback: true, effortsCount: 0 },
  ]);
});

test("filterAndGroupModels, resolveSelectedModel and formatEffortLabel support multi-token search and grouping", () => {
  const options = buildModelOptions([
    {
      client: "agy",
      label: "Antigravity",
      credentialSource: "account",
      models: [
        { id: "gemini-4-neon-high", displayName: "Gemini 4 Neon (High)" },
        { id: "gemini-4-helium-xhigh", displayName: "Gemini 4 Helium (XHigh)" },
      ],
    },
    {
      client: "codex",
      label: "Codex",
      credentialSource: "account",
      models: [
        { id: "gpt-6-astra", displayName: "GPT-6-Astra", description: "Frontier reasoning model" },
        { id: "gpt-6.1-terra", displayName: "GPT-6.1 Terra", description: "Fast coding agent" },
      ],
    },
  ]);

  const all = filterAndGroupModels(options, "");
  assert.deepEqual(all.map(g => [g.label, g.models.length]), [["Antigravity", 2], ["Codex", 2]]);

  const terra = filterAndGroupModels(options, "codex terra");
  assert.deepEqual(terra.map(g => [g.label, g.models.map(m => m.model)]), [["Codex", ["gpt-6.1-terra"]]]);

  const neon = filterAndGroupModels(options, "neon high");
  assert.deepEqual(neon.map(g => [g.label, g.models.map(m => m.model)]), [["Antigravity", ["gemini-4-neon-high"]]]);

  assert.deepEqual(filterAndGroupModels(options, "nonexistent"), []);
  assert.equal(resolveSelectedModel(options, "codex:gpt-6.1-terra")?.model, "gpt-6.1-terra");
  assert.equal(resolveSelectedModel(options, "stale:key")?.model, "gemini-4-neon-high");
  assert.equal(resolveSelectedModel([], ""), undefined);
  assert.equal(formatEffortLabel("xhigh"), "XHigh");
  assert.equal(formatEffortLabel("ultra"), "Ultra");
});

test("buildModelOptions collapses multi-effort Antigravity variants into one model with effort resolution", () => {
  const options = buildModelOptions([
    {
      client: "agy",
      label: "Antigravity",
      credentialSource: "account",
      models: [
        { id: "gemini-4-neon-high", displayName: "Gemini Neon (High)" },
        { id: "gemini-4-neon-xhigh", displayName: "Gemini Neon (XHigh)" },
        { id: "gemini-4-neon-medium", displayName: "Gemini Neon (Medium)" },
        { id: "gemini-4-neon-low", displayName: "Gemini Neon (Low)" },
        { id: "orchestrator-neon", displayName: "Orchestrator (Neon)" },
      ],
    },
  ]);

  assert.equal(options.length, 2);
  const [neon, orchestrator] = options;
  assert.equal(neon.displayName, "Gemini Neon");
  assert.equal(neon.displayId, "gemini-4-neon");
  assert.deepEqual(neon.efforts, ["low", "medium", "high", "xhigh"]);
  assert.equal(neon.defaultEffort, "high");
  assert.deepEqual(resolveAgentModelAndEffort(neon, ""), { model: "gemini-4-neon-high", effort: "" });
  assert.deepEqual(resolveAgentModelAndEffort(neon, "xhigh"), { model: "gemini-4-neon-xhigh", effort: "" });
  assert.deepEqual(resolveAgentModelAndEffort(neon, "low"), { model: "gemini-4-neon-low", effort: "" });

  assert.equal(orchestrator.displayName, "Orchestrator (Neon)");
  assert.equal(orchestrator.effortModels, undefined);
});
