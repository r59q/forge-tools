import { createNode } from "./catalog.js";
import type { FlowGraph } from "./types.js";

/** Named local example available in the editor. */
export interface FlowExample {
  id: string;
  label: string;
  create: () => FlowGraph;
}

/** Create an empty flow canvas ready for authoring from scratch. */
export function createEmptyFlow(): FlowGraph {
  return {
    id: "untitled-flow",
    name: "Untitled workflow",
    description: "Add nodes from the toolbar and connect their ports to build a flow.",
    nodes: [],
    connections: [],
  };
}

/** Create the four-stage default-branch deployment failure autofix example. */
export function createDeploymentFailureExample(): FlowGraph {
  const trigger = createNode("trigger", "deploy-failure", { x: 40, y: 120 }, {
    name: "Default-branch deployment failure",
    trigger: {
      repositories: ["r59q/forge-tools"],
      pipelines: ["deploy"],
      defaultBranchOnly: true,
      results: ["failure"],
    },
  });

  const sandbox = createNode("sandbox", "fix-sandbox", { x: 350, y: 120 }, {
    name: "Provision fix sandbox",
  });

  const prompt = createNode("prompt", "investigate-and-fix", { x: 660, y: 120 }, {
    name: "Investigate and fix failure",
  });

  const createPR = createNode("create_pr", "open-fix-pr", { x: 970, y: 120 }, {
    name: "Open pull request for fix",
  });

  return {
    id: "deploy-failure-autofix",
    name: "Default-branch deployment failure autofix",
    description: "Watch for failed deployment pipelines on the default branch, provision a sandbox, run an agent fix, and open a PR.",
    nodes: [trigger, sandbox, prompt, createPR],
    connections: [
      {
        id: "trigger-to-sandbox",
        from: { nodeId: trigger.id, portName: "context" },
        to: { nodeId: sandbox.id, portName: "trigger" },
      },
      {
        id: "sandbox-to-prompt",
        from: { nodeId: sandbox.id, portName: "sandbox" },
        to: { nodeId: prompt.id, portName: "sandbox" },
      },
      {
        id: "prompt-to-pr",
        from: { nodeId: prompt.id, portName: "fix" },
        to: { nodeId: createPR.id, portName: "fix" },
      },
    ],
  };
}

function multiPortConnections(ids: {
  trigger: string;
  collector: string;
  joiner: string;
  sandbox: string;
  prompt: string;
  createPR: string;
}): FlowGraph["connections"] {
  return [
    { id: "trigger-to-collector", from: { nodeId: ids.trigger, portName: "context" }, to: { nodeId: ids.collector, portName: "trigger" } },
    { id: "trigger-to-sandbox", from: { nodeId: ids.trigger, portName: "context" }, to: { nodeId: ids.sandbox, portName: "trigger" } },
    { id: "deploy-logs-to-join", from: { nodeId: ids.collector, portName: "deploy_logs" }, to: { nodeId: ids.joiner, portName: "deploy_logs" } },
    { id: "test-logs-to-join", from: { nodeId: ids.collector, portName: "test_logs" }, to: { nodeId: ids.joiner, portName: "test_logs" } },
    { id: "workspace-to-join", from: { nodeId: ids.collector, portName: "workspace" }, to: { nodeId: ids.joiner, portName: "evidence" } },
    { id: "sandbox-to-prompt", from: { nodeId: ids.sandbox, portName: "sandbox" }, to: { nodeId: ids.prompt, portName: "sandbox" } },
    { id: "bundle-to-prompt", from: { nodeId: ids.joiner, portName: "bundle" }, to: { nodeId: ids.prompt, portName: "diagnostics" } },
    { id: "prompt-to-pr", from: { nodeId: ids.prompt, portName: "fix" }, to: { nodeId: ids.createPR, portName: "fix" } },
  ];
}

/** Create a multi-port example with multiple named inputs and outputs. */
export function createMultiPortExample(): FlowGraph {
  const trigger = createNode("trigger", "deploy-failure", { x: 36, y: 140 }, {
    name: "Deployment failure",
    trigger: {
      repositories: ["r59q/forge-tools"],
      pipelines: ["deploy"],
      defaultBranchOnly: true,
      results: ["failure"],
    },
  });

  const collector = createNode("custom", "collect-diagnostics", { x: 330, y: 40 }, {
    name: "Collect diagnostics",
    inputs: [{ name: "trigger", kind: "trigger", required: true, description: "Failed pipeline event" }],
    outputs: [
      { name: "deploy_logs", kind: "log", description: "Deployment job logs" },
      { name: "test_logs", kind: "log", description: "Smoke test logs" },
      { name: "workspace", kind: "evidence", description: "Captured artifact bundle" },
    ],
    custom: { type: "script", capability: "forge-actions.pipeline-logs" },
  });

  const joiner = createNode("custom", "merge-signals", { x: 640, y: 40 }, {
    name: "Merge failure signals",
    inputs: [
      { name: "deploy_logs", kind: "log", required: true, description: "Primary deployment logs" },
      { name: "test_logs", kind: "log", description: "Secondary smoke test logs" },
      { name: "evidence", kind: "evidence", description: "Captured workspace evidence" },
    ],
    outputs: [{ name: "bundle", kind: "evidence", description: "Merged diagnostic bundle" }],
    custom: { type: "join", capability: "forge-evidence.entries" },
  });

  const sandbox = createNode("sandbox", "fix-sandbox", { x: 330, y: 270 }, {
    name: "Provision fix sandbox",
  });

  const prompt = createNode("prompt", "investigate-and-fix", { x: 640, y: 270 }, {
    name: "Investigate with diagnostics",
    inputs: [
      { name: "sandbox", kind: "sandbox", required: true, description: "Provisioned workspace sandbox" },
      { name: "trigger", kind: "trigger", description: "Original trigger context" },
      { name: "diagnostics", kind: "evidence", description: "Merged diagnostic bundle" },
    ],
  });

  const createPR = createNode("create_pr", "open-fix-pr", { x: 950, y: 270 }, {
    name: "Open pull request",
  });

  return {
    id: "multi-port-diagnostics",
    name: "Multi-port diagnostics and autofix",
    description: "Demonstrates nodes with multiple named inputs and outputs, including two distinct log ports.",
    nodes: [trigger, collector, joiner, sandbox, prompt, createPR],
    connections: multiPortConnections({
      trigger: trigger.id,
      collector: collector.id,
      joiner: joiner.id,
      sandbox: sandbox.id,
      prompt: prompt.id,
      createPR: createPR.id,
    }),
  };
}

/** Built-in local examples for the standalone editor. */
export const LOCAL_EXAMPLES: readonly FlowExample[] = [
  {
    id: "deploy-failure",
    label: "Deployment failure autofix",
    create: createDeploymentFailureExample,
  },
  {
    id: "multi-port",
    label: "Multi-port diagnostics",
    create: createMultiPortExample,
  },
  {
    id: "empty",
    label: "Empty canvas",
    create: createEmptyFlow,
  },
];
