import assert from "node:assert/strict";
import { test } from "node:test";
import {
  FlowGraphStore,
  createDeploymentFailureExample,
  createEmptyFlow,
  createMultiPortExample,
} from "../dist/src/index.js";

test("builds, arranges, connects, disconnects, and removes nodes without dangling links", () => {
  const store = new FlowGraphStore(createEmptyFlow());
  assert.equal(store.getGraph().nodes.length, 0);

  const trigger = store.addNode("trigger", { x: 20, y: 80 });
  const sandbox = store.addNode("sandbox", { x: 320, y: 80 });
  const prompt = store.addNode("prompt", { x: 620, y: 80 });
  const createPR = store.addNode("create_pr", { x: 920, y: 80 });

  const c1 = store.connect(
    { nodeId: trigger.id, portName: "context" },
    { nodeId: sandbox.id, portName: "trigger" },
  );
  const c2 = store.connect(
    { nodeId: sandbox.id, portName: "sandbox" },
    { nodeId: prompt.id, portName: "sandbox" },
  );
  const c3 = store.connect(
    { nodeId: prompt.id, portName: "fix" },
    { nodeId: createPR.id, portName: "fix" },
  );

  assert.equal(c1.ok, true);
  assert.equal(c2.ok, true);
  assert.equal(c3.ok, true);
  assert.equal(store.getGraph().connections.length, 3);

  // Moving a node keeps all connections attached.
  assert.equal(store.moveNode(sandbox.id, { x: 360, y: 190 }), true);
  assert.deepEqual(store.getNode(sandbox.id)?.position, { x: 360, y: 190 });
  assert.equal(store.getConnectionsForNode(sandbox.id).length, 2);

  // Disconnecting removes only the targeted connection.
  assert.equal(store.disconnect(c3.connection.id), true);
  assert.equal(store.getGraph().connections.length, 2);

  // Removing a node removes all incident connections, leaving no dangling links.
  assert.equal(store.removeNode(sandbox.id), true);
  const afterRemove = store.getGraph();
  assert.equal(afterRemove.nodes.some(node => node.id === sandbox.id), false);
  assert.equal(afterRemove.connections.length, 0);
});

test("edits to trigger filters, prompt, and stage settings persist across selection changes", () => {
  const store = new FlowGraphStore(createDeploymentFailureExample());

  store.selectNode("deploy-failure");
  store.updateTriggerSettings("deploy-failure", {
    repositories: ["r59q/forge-tools", "r59q/forge-flows"],
    pipelines: ["deploy-prod", "release"],
    defaultBranchOnly: true,
    results: ["failure"],
  });

  store.selectNode("fix-sandbox");
  store.updateSandboxSettings("fix-sandbox", {
    vendor: "docker",
    profile: "large",
    ttlMinutes: 90,
  });

  store.selectNode("investigate-and-fix");
  store.updatePromptSettings("investigate-and-fix", {
    prompt: "Check the deploy logs, add a regression test, and fix the broken migration.",
    model: "gpt-6.2-sol",
    effort: "medium",
    policyMode: "full",
  });

  store.selectNode("open-fix-pr");
  store.updateCreatePRSettings("open-fix-pr", {
    title: "fix: repair default-branch deploy",
    branchPrefix: "autofix/deploy/",
    draft: false,
  });

  // Switch selection back and verify every edit persisted.
  store.selectNode("deploy-failure");
  const graph = store.getGraph();
  const trigger = graph.nodes.find(n => n.id === "deploy-failure");
  const sandbox = graph.nodes.find(n => n.id === "fix-sandbox");
  const prompt = graph.nodes.find(n => n.id === "investigate-and-fix");
  const createPR = graph.nodes.find(n => n.id === "open-fix-pr");

  assert.deepEqual(trigger?.trigger?.repositories, ["r59q/forge-tools", "r59q/forge-flows"]);
  assert.deepEqual(trigger?.trigger?.pipelines, ["deploy-prod", "release"]);
  assert.equal(trigger?.trigger?.defaultBranchOnly, true);
  assert.deepEqual(trigger?.trigger?.results, ["failure"]);
  assert.equal(sandbox?.sandbox?.vendor, "docker");
  assert.equal(sandbox?.sandbox?.profile, "large");
  assert.equal(sandbox?.sandbox?.ttlMinutes, 90);
  assert.equal(
    prompt?.prompt?.prompt,
    "Check the deploy logs, add a regression test, and fix the broken migration.",
  );
  assert.equal(prompt?.prompt?.policyMode, "full");
  assert.equal(createPR?.createPR?.title, "fix: repair default-branch deploy");
  assert.equal(createPR?.createPR?.draft, false);
});

test("named ports are individually selectable and distinguishable in multi-port flows", () => {
  const store = new FlowGraphStore(createMultiPortExample());

  // Two input ports with the same 'log' kind on merge-signals are distinct.
  store.selectPort({ nodeId: "merge-signals", portName: "deploy_logs", direction: "input" });
  assert.deepEqual(store.getSelection(), {
    kind: "port",
    port: { nodeId: "merge-signals", portName: "deploy_logs", direction: "input" },
  });
  const deployConns = store.getConnectionsForPort({
    nodeId: "merge-signals",
    portName: "deploy_logs",
    direction: "input",
  });
  assert.equal(deployConns.length, 1);
  assert.equal(deployConns[0].from.portName, "deploy_logs");

  store.selectPort({ nodeId: "merge-signals", portName: "test_logs", direction: "input" });
  const testConns = store.getConnectionsForPort({
    nodeId: "merge-signals",
    portName: "test_logs",
    direction: "input",
  });
  assert.equal(testConns.length, 1);
  assert.equal(testConns[0].from.portName, "test_logs");

  // Output ports on collect-diagnostics (deploy_logs, test_logs, workspace) are distinct.
  const workspaceConns = store.getConnectionsForPort({
    nodeId: "collect-diagnostics",
    portName: "workspace",
    direction: "output",
  });
  assert.equal(workspaceConns.length, 1);
  assert.equal(workspaceConns[0].to.portName, "evidence");

  // Incompatible port kinds are rejected.
  const mismatch = store.connectPorts(
    { nodeId: "collect-diagnostics", portName: "workspace", direction: "output" },
    { nodeId: "merge-signals", portName: "test_logs", direction: "input" },
  );
  assert.equal(mismatch.ok, false);

  // Connecting from input to output (reverse selection order) still orients properly.
  assert.equal(store.disconnect("test-logs-to-join"), true);
  const reconnected = store.connectPorts(
    { nodeId: "merge-signals", portName: "test_logs", direction: "input" },
    { nodeId: "collect-diagnostics", portName: "test_logs", direction: "output" },
  );
  assert.equal(reconnected.ok, true);
  assert.deepEqual(reconnected.connection.from, { nodeId: "collect-diagnostics", portName: "test_logs" });
  assert.deepEqual(reconnected.connection.to, { nodeId: "merge-signals", portName: "test_logs" });
});

test("rejects self-loops, duplicates, and cycles", () => {
  const store = new FlowGraphStore(createEmptyFlow());
  const a = store.addNode("custom", { x: 0, y: 0 }, {
    id: "a",
    inputs: [{ name: "in", kind: "log" }],
    outputs: [{ name: "out", kind: "log" }],
  });
  const b = store.addNode("custom", { x: 300, y: 0 }, {
    id: "b",
    inputs: [{ name: "in", kind: "log" }],
    outputs: [{ name: "out", kind: "log" }],
  });

  assert.equal(store.connect({ nodeId: a.id, portName: "out" }, { nodeId: a.id, portName: "in" }).ok, false);
  assert.equal(store.connect({ nodeId: a.id, portName: "out" }, { nodeId: b.id, portName: "in" }).ok, true);
  assert.equal(store.connect({ nodeId: a.id, portName: "out" }, { nodeId: b.id, portName: "in" }).ok, false);
  assert.equal(store.connect({ nodeId: b.id, portName: "out" }, { nodeId: a.id, portName: "in" }).ok, false);

  // Connecting a second output to an already-connected input port is rejected.
  const c = store.addNode("custom", { x: 0, y: 180 }, {
    id: "c",
    outputs: [{ name: "out", kind: "log" }],
  });
  const secondInput = store.connect({ nodeId: c.id, portName: "out" }, { nodeId: b.id, portName: "in" });
  assert.equal(secondInput.ok, false);
  assert.match(secondInput.reason, /already connected/i);
});

test("getGraph returns isolated copies and replaceGraph swaps and sanitizes the graph", () => {
  const store = new FlowGraphStore(createDeploymentFailureExample());
  let notifications = 0;
  const unsub = store.subscribe(() => {
    notifications += 1;
  });

  const snapshot = store.getGraph();
  snapshot.name = "Mutated externally";
  snapshot.nodes[0].name = "Mutated node";
  assert.notEqual(store.getGraph().name, "Mutated externally");
  assert.notEqual(store.getGraph().nodes[0].name, "Mutated node");

  const replacement = createEmptyFlow();
  replacement.id = "imported-flow";
  replacement.name = "Imported flow";
  replacement.nodes = [snapshot.nodes[0]];
  replacement.connections = [
    {
      id: "dangling",
      from: { nodeId: snapshot.nodes[0].id, portName: "context" },
      to: { nodeId: "missing-node", portName: "trigger" },
    },
  ];

  store.replaceGraph(replacement);
  const current = store.getGraph();
  assert.equal(current.id, "imported-flow");
  assert.equal(current.name, "Imported flow");
  assert.equal(current.nodes.length, 1);
  assert.equal(current.connections.length, 0);
  assert.deepEqual(store.getSelection(), { kind: "none" });
  assert.equal(notifications, 1);

  unsub();
});
