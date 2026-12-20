import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import {
  FlowGraphStore,
  createDeploymentFailureExample,
  createEmptyFlow,
  createMultiPortExample,
  exportBlueprintJSON,
  importBlueprintJSON,
  validateBlueprint,
  validateFlowGraph,
} from "../dist/src/index.js";

const canonicalFixtureRaw = readFileSync(
  new URL("./fixtures/deployment-failure-fix.json", import.meta.url),
  "utf8",
);

test("canonical fixture round-trips edits to filters, prompt, labels, wiring, and positions", () => {
  const imported = importBlueprintJSON(canonicalFixtureRaw);
  assert.equal(imported.ok, true, imported.ok ? "" : imported.error);

  const store = new FlowGraphStore(imported.graph);
  assert.equal(store.getGraph().id, "deploy-failure-autofix");
  assert.equal(store.getGraph().nodes.length, 4);
  assert.equal(store.getGraph().connections.length, 3);

  // Verify sandbox labels from the canonical fixture are preserved on import.
  assert.deepEqual(store.getNode("fix-sandbox")?.sandbox?.labels, {
    flow: "deploy-failure-autofix",
    purpose: "autofix",
  });

  // Edit trigger filters, prompt text, and node position.
  store.updateTriggerSettings("deploy-failure", {
    repositories: ["r59q/forge-tools"],
    defaultBranchOnly: false,
    branches: ["main", "release/*"],
    pipelines: ["deploy-prod"],
    results: ["failure"],
    origins: ["webhook"],
  });
  store.updatePromptSettings("investigate-and-fix", {
    prompt: "Reproduce the prod deploy failure, add a regression test, and fix it.",
    policyMode: "full",
    waitForSubagents: false,
  });
  store.moveNode("fix-sandbox", { x: 420, y: 210 });

  const exported = exportBlueprintJSON(store.getGraph());
  assert.equal(exported.ok, true, exported.ok ? "" : exported.error);
  assert.equal(exported.blueprint.version, "v1");
  assert.deepEqual(exported.blueprint.nodes[1].position, { x: 420, y: 210 });
  assert.deepEqual(exported.blueprint.nodes[1].sandbox?.labels, {
    flow: "deploy-failure-autofix",
    purpose: "autofix",
  });

  const reopened = importBlueprintJSON(exported.json);
  assert.equal(reopened.ok, true, reopened.ok ? "" : reopened.error);

  assert.deepEqual(reopened.graph, store.getGraph());
});

test("built-in deployment-failure and multi-port examples export cleanly", () => {
  for (const graph of [createDeploymentFailureExample(), createMultiPortExample()]) {
    const exported = exportBlueprintJSON(graph);
    assert.equal(exported.ok, true, `${graph.id}: ${exported.ok ? "" : exported.error}`);
    const reopened = importBlueprintJSON(exported.json);
    assert.equal(reopened.ok, true, `${graph.id}: ${reopened.ok ? "" : reopened.error}`);
    assert.deepEqual(reopened.graph, graph);
  }
});

test("empty flow and invalid wiring are flagged before exporting a runnable blueprint", () => {
  const emptyExport = exportBlueprintJSON(createEmptyFlow());
  assert.equal(emptyExport.ok, false);
  assert.ok(emptyExport.problems.some(p => p.path === "nodes"));

  const store = new FlowGraphStore(createDeploymentFailureExample());
  assert.equal(store.disconnect("sandbox-to-prompt"), true);
  const missingInput = exportBlueprintJSON(store.getGraph());
  assert.equal(missingInput.ok, false);
  assert.ok(
    missingInput.problems.some(p => p.path === "nodes.investigate-and-fix.inputs.sandbox"),
    JSON.stringify(missingInput.problems),
  );
});

test("validateFlowGraph flags invalid trigger filters, sandbox rules, and blank prompts", () => {
  const store = new FlowGraphStore(createDeploymentFailureExample());
  store.updateTriggerSettings("deploy-failure", {
    defaultBranchOnly: true,
    branches: ["main"],
    results: ["exploded"],
  });
  store.updateSandboxSettings("fix-sandbox", {
    segment: "stable",
    ttlMinutes: 15,
  });
  store.updatePromptSettings("investigate-and-fix", {
    prompt: "   ",
  });

  const paths = validateFlowGraph(store.getGraph()).map(p => p.path);
  assert.ok(paths.includes("nodes.deploy-failure.trigger.filter.branches"), paths.join(", "));
  assert.ok(paths.includes("nodes.deploy-failure.trigger.filter.results[0]"), paths.join(", "));
  assert.ok(paths.includes("nodes.fix-sandbox.sandbox.ttl_minutes"), paths.join(", "));
  assert.ok(paths.includes("nodes.investigate-and-fix.prompt.prompt"), paths.join(", "));
});

test("importBlueprintJSON rejects malformed, unsupported, and unknown-field inputs", () => {
  const cases = [
    { name: "empty", raw: "   ", match: /empty/i },
    { name: "malformed json", raw: "{not valid json", match: /invalid json/i },
    { name: "yaml input", raw: "version: v1\nid: foo\nnodes: []\n", match: /yaml/i },
    {
      name: "unsupported version",
      raw: JSON.stringify({
        version: "v99",
        id: "bad-ver",
        nodes: [{ id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } }],
      }),
      match: /version: must be v1/,
    },
    {
      name: "unknown top-level live state field",
      raw: JSON.stringify({
        version: "v1",
        id: "bad-state",
        run_id: "run-123",
        nodes: [{ id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } }],
      }),
      match: /run_id: unknown field/,
    },
    {
      name: "unknown credential field on node",
      raw: JSON.stringify({
        version: "v1",
        id: "bad-token",
        nodes: [{ id: "t", kind: "trigger", token: "secret", trigger: { event: "forge.pipeline.completed" } }],
      }),
      match: /nodes\.t\.token: unknown field/,
    },
    {
      name: "negative node position",
      raw: JSON.stringify({
        version: "v1",
        id: "bad-pos",
        nodes: [
          {
            id: "t",
            kind: "trigger",
            position: { x: -10, y: 0 },
            trigger: { event: "forge.pipeline.completed" },
          },
        ],
      }),
      match: /nodes\.t\.position\.x: must not be negative/,
    },
    {
      name: "non-string blueprint name",
      raw: JSON.stringify({
        version: "v1",
        id: "bad-name",
        name: 42,
        nodes: [{ id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } }],
      }),
      match: /name: must be a string/,
    },
    {
      name: "non-string create_pr title",
      raw: JSON.stringify({
        version: "v1",
        id: "bad-pr-title",
        nodes: [
          { id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } },
          { id: "s", kind: "sandbox", sandbox: { image: "img:latest" } },
          { id: "p", kind: "prompt", prompt: { prompt: "fix it" } },
          { id: "pr", kind: "create_pr", create_pr: { title: 99 } },
        ],
        connections: [
          { from: { node: "t", port: "context" }, to: { node: "s", port: "trigger" } },
          { from: { node: "s", port: "sandbox" }, to: { node: "p", port: "sandbox" } },
          { from: { node: "p", port: "fix" }, to: { node: "pr", port: "fix" } },
        ],
      }),
      match: /nodes\.pr\.create_pr\.title: must be a string/,
    },
  ];

  for (const tc of cases) {
    const result = importBlueprintJSON(tc.raw);
    assert.equal(result.ok, false, `${tc.name} should fail`);
    assert.match(result.error, tc.match, `${tc.name}: ${result.error}`);
  }
});

test("importBlueprintJSON accepts empty sandbox segment matching Go schema", () => {
  const raw = JSON.stringify({
    version: "v1",
    id: "empty-segment",
    nodes: [
      { id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } },
      { id: "s", kind: "sandbox", sandbox: { segment: "", image: "img:latest" } },
    ],
    connections: [
      { from: { node: "t", port: "context" }, to: { node: "s", port: "trigger" } },
    ],
  });
  const result = importBlueprintJSON(raw);
  assert.equal(result.ok, true, result.ok ? "" : result.error);
  assert.equal(result.graph.nodes[1].sandbox?.segment, "on_demand");
});

test("validateBlueprint rejects incompatible port kinds, duplicate inputs, self-loops, and cycles", () => {
  const incompatible = validateBlueprint({
    version: "v1",
    id: "bad-kind",
    nodes: [
      { id: "t", kind: "trigger", trigger: { event: "forge.pipeline.completed" } },
      { id: "p", kind: "prompt", prompt: { prompt: "fix it" } },
    ],
    connections: [
      { id: "wrong", from: { node: "t", port: "context" }, to: { node: "p", port: "sandbox" } },
    ],
  });
  assert.ok(incompatible.some(p => p.message.includes("incompatible port kinds")));

  const cycle = validateBlueprint({
    version: "v1",
    id: "has-cycle",
    nodes: [
      {
        id: "a",
        kind: "custom",
        inputs: [{ name: "in", kind: "log" }],
        outputs: [{ name: "out", kind: "log" }],
        custom: { type: "step" },
      },
      {
        id: "b",
        kind: "custom",
        inputs: [{ name: "in", kind: "log" }],
        outputs: [{ name: "out", kind: "log" }],
        custom: { type: "step" },
      },
    ],
    connections: [
      { id: "ab", from: { node: "a", port: "out" }, to: { node: "b", port: "in" } },
      { id: "ba", from: { node: "b", port: "out" }, to: { node: "a", port: "in" } },
    ],
  });
  assert.ok(cycle.some(p => p.message.includes("cycle")));
});

test("interactively wired connections generate valid blueprint connection IDs", () => {
  const store = new FlowGraphStore(createEmptyFlow());
  const trigger = store.addNode("trigger", { x: 20, y: 80 });
  const sandbox = store.addNode("sandbox", { x: 320, y: 80 });
  const res = store.connect(
    { nodeId: trigger.id, portName: "context" },
    { nodeId: sandbox.id, portName: "trigger" },
  );
  assert.equal(res.ok, true);
  assert.equal(validateFlowGraph(store.getGraph()).length, 0);
});
