import assert from "node:assert/strict";
import { test } from "node:test";
import {
  eligibleMachineCandidates,
  formatByteSize,
  formatPrePromptMachineSummary,
  machineSpecBadges,
  machineSpecCompact,
  mergeMachineReadiness,
  parseMachineSpecs,
} from "../src/machine-specs.ts";

const gib = 1024 ** 3;

test("parseMachineSpecs decodes protojson int64 strings, bounds invalid input, and omits empty specs", () => {
  assert.equal(parseMachineSpecs(undefined), undefined);
  assert.equal(parseMachineSpecs({}), undefined);
  assert.equal(parseMachineSpecs({ cpuCores: -4, gpuAvailable: false }), undefined);

  assert.deepEqual(parseMachineSpecs({
    cpuCores: 32,
    ramBytes: String(64 * gib),
    ramAvailableBytes: String(48 * gib),
    gpuAvailable: true,
    gpuName: "  NVIDIA RTX 4090  ",
  }), {
    cpuCores: 32,
    ramBytes: 64 * gib,
    ramAvailableBytes: 48 * gib,
    gpuAvailable: true,
    gpuName: "NVIDIA RTX 4090",
  });

  // GPU name is dropped when gpuAvailable is false.
  assert.deepEqual(parseMachineSpecs({
    cpuCores: 8,
    ramBytes: 16 * gib,
    gpuAvailable: false,
    gpuName: "ignored",
  }), {
    cpuCores: 8,
    ramBytes: 16 * gib,
    gpuAvailable: false,
  });
});

test("spec formatting helpers render cores, available RAM, and GPU status concisely", () => {
  assert.equal(formatByteSize(512 * 1024 ** 2), "512 MiB");
  assert.equal(formatByteSize(24.5 * gib), "24.5 GiB");

  const gpuSpecs = {
    cpuCores: 32, ramBytes: 64 * gib, ramAvailableBytes: 48 * gib, gpuAvailable: true, gpuName: "RTX 4090",
  };
  assert.deepEqual(machineSpecBadges(gpuSpecs), ["32 cores", "48.0 GiB / 64.0 GiB RAM free", "GPU: RTX 4090"]);
  assert.equal(machineSpecCompact(gpuSpecs), "32c · 48.0 GiB · GPU");

  const cpuOnly = { cpuCores: 1, ramAvailableBytes: 8 * gib, gpuAvailable: false };
  assert.deepEqual(machineSpecBadges(cpuOnly), ["1 core", "8.0 GiB RAM free", "No GPU"]);
  assert.equal(machineSpecCompact(cpuOnly), "1c · 8.0 GiB");

  assert.deepEqual(formatPrePromptMachineSummary([
    { id: "a", label: "GPU Box", specs: gpuSpecs },
    { id: "b", label: "Worker", specs: undefined },
  ]), [
    "GPU Box: 32 cores, 48.0 GiB / 64.0 GiB RAM free, GPU: RTX 4090",
    "Worker: specs unavailable",
  ]);
});

test("mergeMachineReadiness and eligibleMachineCandidates strictly prefer subscriptions over API keys", () => {
  const machines = [
    { id: "default", label: "Built-in", builtIn: true, specs: { cpuCores: 8, ramBytes: 16 * gib, gpuAvailable: false } },
    {
      id: "gpu-host",
      label: "GPU Box",
      connectionIds: ["work"],
      specs: { cpuCores: 32, ramBytes: 64 * gib, ramAvailableBytes: 50 * gib, gpuAvailable: true, gpuName: "RTX 4090" },
    },
    { id: "restricted", label: "No Access", connectionIds: ["other"] },
  ];
  const byMachine = new Map([
    ["default", {
      message: "Ready",
      clients: [
        { client: "codex", label: "Codex", credentialSource: "environment", models: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra" }] },
        { client: "codex", label: "Codex", credentialSource: "account", models: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra" }] },
      ],
    }],
    ["gpu-host", {
      message: "Ready",
      clients: [
        { client: "codex", label: "Codex", credentialSource: "environment", models: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra" }] },
        { client: "codex", label: "Codex", credentialSource: "saved", models: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra" }] },
      ],
    }],
    ["restricted", {
      message: "Ready",
      clients: [
        { client: "codex", label: "Codex", credentialSource: "account", models: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra" }] },
      ],
    }],
  ]);

  const merged = mergeMachineReadiness(machines, byMachine);
  assert.equal(merged.message, "Auto-select ready across 3 machines");
  assert.equal(merged.clients.length, 5);

  const selectedModel = {
    key: "codex:gpt-6-astra",
    client: "codex",
    clientLabel: "Codex",
    model: "gpt-6-astra",
    displayName: "GPT-6 Astra",
    description: "",
    credentialSource: "account",
    efforts: [],
    defaultEffort: "",
  };
  const candidates = eligibleMachineCandidates(machines, byMachine, selectedModel, "work");
  assert.deepEqual(candidates.map(c => [c.machineId, c.credentialSource, c.model]), [
    ["default", "account", "gpt-6-astra"],
    ["gpu-host", "saved", "gpt-6-astra"],
  ]);
  assert.equal(candidates[1].specs?.gpuName, "RTX 4090");
});
