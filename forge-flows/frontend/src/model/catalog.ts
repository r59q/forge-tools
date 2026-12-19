import type {
  CreatePRSettings,
  CustomSettings,
  FlowNode,
  NodeKind,
  NodeOverrides,
  Point,
  PortSpec,
  PromptSettings,
  SandboxSettings,
  TriggerSettings,
} from "./types.js";

/** Display labels for each built-in stage kind. */
export const NODE_KIND_LABELS: Record<NodeKind, string> = {
  trigger: "Trigger",
  sandbox: "Sandbox",
  prompt: "Prompt",
  create_pr: "Create PR",
  custom: "Custom",
};

/** Default display names for newly added nodes. */
const DEFAULT_NODE_NAMES: Record<NodeKind, string> = {
  trigger: "Event trigger",
  sandbox: "Provision sandbox",
  prompt: "Agent prompt",
  create_pr: "Create pull request",
  custom: "Custom stage",
};

/** Canonical input ports for a built-in node kind. */
export function canonicalInputs(kind: NodeKind): PortSpec[] {
  switch (kind) {
    case "trigger":
      return [];
    case "sandbox":
      return [{ name: "trigger", kind: "trigger", required: true, description: "Filtered event context" }];
    case "prompt":
      return [
        { name: "sandbox", kind: "sandbox", required: true, description: "Provisioned workspace sandbox" },
        { name: "trigger", kind: "trigger", description: "Optional upstream trigger context" },
      ];
    case "create_pr":
      return [
        { name: "fix", kind: "fix", required: true, description: "Completed fix from prompt stage" },
        { name: "trigger", kind: "trigger", description: "Optional upstream trigger context" },
      ];
    case "custom":
      return [];
  }
}

/** Canonical output ports for a built-in node kind. */
export function canonicalOutputs(kind: NodeKind): PortSpec[] {
  switch (kind) {
    case "trigger":
      return [{ name: "context", kind: "trigger", description: "Normalized event and collected context" }];
    case "sandbox":
      return [{ name: "sandbox", kind: "sandbox", description: "Provisioned sandbox handle" }];
    case "prompt":
      return [{ name: "fix", kind: "fix", description: "Fix changeset and verification summary" }];
    case "create_pr":
      return [{ name: "proposal", kind: "proposal", description: "Created pull request reference" }];
    case "custom":
      return [];
  }
}

/** Default settings for a trigger node. */
export function defaultTriggerSettings(): TriggerSettings {
  return {
    event: "forge.pipeline.completed",
    repositories: [],
    branches: [],
    defaultBranchOnly: true,
    pipelines: ["deploy"],
    results: ["failure"],
    origins: ["webhook", "poll"],
    collectPipelineLogs: true,
    collectJobsOverview: true,
  };
}

/** Default settings for a sandbox node. */
export function defaultSandboxSettings(): SandboxSettings {
  return {
    vendor: "daytona",
    segment: "on_demand",
    image: "ghcr.io/r59q/forge-sandbox:latest",
    profile: "standard",
    region: "",
    checkout: true,
    ttlMinutes: 60,
  };
}

/** Default settings for a prompt node. */
export function defaultPromptSettings(): PromptSettings {
  return {
    prompt: "Inspect the failed pipeline logs, reproduce the failure in the sandbox, implement a focused fix with tests, and verify checks pass.",
    client: "codex",
    model: "gpt-5-codex",
    effort: "high",
    policyMode: "edit",
    inheritTriggerContext: true,
    waitForSubagents: true,
    timeoutMinutes: 30,
    maxSubagents: 3,
  };
}

/** Default settings for a create-PR node. */
export function defaultCreatePRSettings(): CreatePRSettings {
  return {
    title: "fix: resolve default-branch deployment failure",
    description: "Automated fix generated after a failed deployment pipeline on the default branch.",
    branchPrefix: "flow/deploy-fix/",
    targetBranch: "",
    draft: true,
    includeEvidence: true,
  };
}

/** Default settings for a custom node. */
export function defaultCustomSettings(): CustomSettings {
  return {
    type: "script",
    capability: "",
  };
}

/** Build a new FlowNode with canonical ports and default stage settings. */
export function createNode(
  kind: NodeKind,
  id: string,
  position: Point,
  overrides: NodeOverrides = {},
): FlowNode {
  const base: FlowNode = {
    id: overrides.id ?? id,
    name: overrides.name ?? DEFAULT_NODE_NAMES[kind],
    kind,
    position: { x: position.x, y: position.y },
    inputs: (overrides.inputs ?? canonicalInputs(kind)).map(port => ({ ...port })),
    outputs: (overrides.outputs ?? canonicalOutputs(kind)).map(port => ({ ...port })),
  };

  if (kind === "trigger") {
    base.trigger = { ...defaultTriggerSettings(), ...overrides.trigger };
  } else if (kind === "sandbox") {
    base.sandbox = { ...defaultSandboxSettings(), ...overrides.sandbox };
  } else if (kind === "prompt") {
    base.prompt = { ...defaultPromptSettings(), ...overrides.prompt };
  } else if (kind === "create_pr") {
    base.createPR = { ...defaultCreatePRSettings(), ...overrides.createPR };
  } else {
    base.custom = { ...defaultCustomSettings(), ...overrides.custom };
  }

  return base;
}
