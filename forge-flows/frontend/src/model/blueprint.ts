import { BLUEPRINT_VERSION } from "./blueprint-types.js";
import type {
  BlueprintConnection,
  BlueprintCreatePRConfig,
  BlueprintCustomConfig,
  BlueprintDoc,
  BlueprintEventFilter,
  BlueprintNode,
  BlueprintPort,
  BlueprintPromptConfig,
  BlueprintSandboxConfig,
  BlueprintTriggerCollect,
  BlueprintTriggerConfig,
  ValidationProblem,
} from "./blueprint-types.js";
import { canonicalInputs, canonicalOutputs } from "./catalog.js";
import type {
  CreatePRSettings,
  CustomSettings,
  FlowConnection,
  FlowGraph,
  FlowNode,
  PortSpec,
  PromptSettings,
  SandboxSettings,
  TriggerSettings,
} from "./types.js";
import { formatProblems } from "./validate-helpers.js";
import { validateBlueprint } from "./validate.js";

/** Result of exporting a FlowGraph to a runnable JSON blueprint. */
export type ExportBlueprintResult =
  | { ok: true; json: string; blueprint: BlueprintDoc }
  | { ok: false; error: string; problems: ValidationProblem[] };

/** Result of parsing and validating a JSON blueprint file. */
export type ImportBlueprintResult =
  | { ok: true; graph: FlowGraph; blueprint: BlueprintDoc }
  | { ok: false; error: string; problems: ValidationProblem[] };

function portsMatchCanonical(ports: PortSpec[], canonical: PortSpec[]): boolean {
  if (ports.length !== canonical.length) return false;
  return ports.every((port, idx) => {
    const ref = canonical[idx];
    if (!ref) return false;
    return port.name === ref.name && port.kind === ref.kind && Boolean(port.required) === Boolean(ref.required);
  });
}

function toBlueprintPorts(ports: PortSpec[]): BlueprintPort[] {
  return ports.map(port => {
    const out: BlueprintPort = { name: port.name, kind: port.kind };
    if (port.required) out.required = true;
    if (port.description) out.description = port.description;
    return out;
  });
}

function toBlueprintTrigger(cfg: TriggerSettings): BlueprintTriggerConfig {
  const filter: BlueprintEventFilter = {};
  if (cfg.repositories.length > 0) filter.repositories = [...cfg.repositories];
  if (cfg.branches.length > 0) filter.branches = [...cfg.branches];
  if (cfg.defaultBranchOnly) filter.default_branch_only = true;
  if (cfg.pipelines.length > 0) filter.pipelines = [...cfg.pipelines];
  if (cfg.results.length > 0) filter.results = [...cfg.results];
  if (cfg.origins.length > 0) filter.origins = [...cfg.origins];

  const collect: BlueprintTriggerCollect = {};
  if (cfg.collectPipelineLogs) collect.pipeline_logs = true;
  if (cfg.collectJobsOverview) collect.jobs_overview = true;

  const out: BlueprintTriggerConfig = { event: cfg.event };
  if (Object.keys(filter).length > 0) out.filter = filter;
  if (Object.keys(collect).length > 0) out.collect = collect;
  return out;
}

function toBlueprintSandbox(cfg: SandboxSettings): BlueprintSandboxConfig {
  const out: BlueprintSandboxConfig = {};
  if (cfg.vendor) out.vendor = cfg.vendor;
  if (cfg.segment) out.segment = cfg.segment;
  if (cfg.image) out.image = cfg.image;
  if (cfg.profile) out.profile = cfg.profile;
  if (cfg.region) out.region = cfg.region;
  if (cfg.checkout) out.checkout = true;
  if (cfg.ttlMinutes > 0) out.ttl_minutes = cfg.ttlMinutes;
  if (cfg.labels && Object.keys(cfg.labels).length > 0) out.labels = { ...cfg.labels };
  return out;
}

function toBlueprintPrompt(cfg: PromptSettings): BlueprintPromptConfig {
  const out: BlueprintPromptConfig = { prompt: cfg.prompt };
  if (cfg.client) out.client = cfg.client;
  if (cfg.model) out.model = cfg.model;
  if (cfg.effort) out.effort = cfg.effort;
  if (cfg.policyMode) out.policy_mode = cfg.policyMode;
  out.inherit_trigger_context = cfg.inheritTriggerContext;
  out.wait_for_subagents = cfg.waitForSubagents;
  if (cfg.timeoutMinutes > 0) out.timeout_minutes = cfg.timeoutMinutes;
  if (cfg.maxSubagents > 0) out.max_subagents = cfg.maxSubagents;
  return out;
}

function toBlueprintCreatePR(cfg: CreatePRSettings): BlueprintCreatePRConfig {
  const out: BlueprintCreatePRConfig = {};
  if (cfg.title) out.title = cfg.title;
  if (cfg.description) out.description = cfg.description;
  if (cfg.branchPrefix) out.branch_prefix = cfg.branchPrefix;
  if (cfg.targetBranch) out.target_branch = cfg.targetBranch;
  if (cfg.draft) out.draft = true;
  if (cfg.includeEvidence) out.include_evidence = true;
  return out;
}

function toBlueprintCustom(cfg: CustomSettings): BlueprintCustomConfig {
  const out: BlueprintCustomConfig = { type: cfg.type };
  if (cfg.capability) out.capability = cfg.capability;
  return out;
}

function attachBlueprintConfig(node: FlowNode, out: BlueprintNode): void {
  if (node.kind === "trigger" && node.trigger) out.trigger = toBlueprintTrigger(node.trigger);
  else if (node.kind === "sandbox" && node.sandbox) out.sandbox = toBlueprintSandbox(node.sandbox);
  else if (node.kind === "prompt" && node.prompt) out.prompt = toBlueprintPrompt(node.prompt);
  else if (node.kind === "create_pr" && node.createPR) out.create_pr = toBlueprintCreatePR(node.createPR);
  else if (node.kind === "custom" && node.custom) out.custom = toBlueprintCustom(node.custom);
}

function nodeToBlueprint(node: FlowNode): BlueprintNode {
  const out: BlueprintNode = {
    id: node.id,
    kind: node.kind,
    position: { x: Math.round(node.position.x), y: Math.round(node.position.y) },
  };
  if (node.name) out.name = node.name;

  const customInputs = node.kind === "custom" || !portsMatchCanonical(node.inputs, canonicalInputs(node.kind));
  if (customInputs && node.inputs.length > 0) out.inputs = toBlueprintPorts(node.inputs);

  const customOutputs = node.kind === "custom" || !portsMatchCanonical(node.outputs, canonicalOutputs(node.kind));
  if (customOutputs && node.outputs.length > 0) out.outputs = toBlueprintPorts(node.outputs);

  attachBlueprintConfig(node, out);
  return out;
}

/** Convert an in-memory FlowGraph into a v1 BlueprintDoc matching the Go schema. */
export function graphToBlueprint(graph: FlowGraph): BlueprintDoc {
  const doc: BlueprintDoc = {
    version: BLUEPRINT_VERSION,
    id: graph.id,
    nodes: graph.nodes.map(nodeToBlueprint),
  };
  if (graph.name) doc.name = graph.name;
  if (graph.description) doc.description = graph.description;
  if (graph.connections.length > 0) {
    doc.connections = graph.connections.map(conn => {
      const out: BlueprintConnection = {
        from: { node: conn.from.nodeId, port: conn.from.portName },
        to: { node: conn.to.nodeId, port: conn.to.portName },
      };
      if (conn.id) out.id = conn.id;
      return out;
    });
  }
  return doc;
}

function fromBlueprintPorts(ports: BlueprintPort[] | undefined, fallback: PortSpec[]): PortSpec[] {
  if (!ports || ports.length === 0) return fallback.map(port => ({ ...port }));
  return ports.map(port => ({
    name: port.name,
    kind: port.kind,
    ...(port.required ? { required: true } : {}),
    ...(port.description ? { description: port.description } : {}),
  }));
}

function fromBlueprintTrigger(cfg: BlueprintTriggerConfig): TriggerSettings {
  return {
    event: cfg.event,
    repositories: [...(cfg.filter?.repositories ?? [])],
    branches: [...(cfg.filter?.branches ?? [])],
    defaultBranchOnly: Boolean(cfg.filter?.default_branch_only),
    pipelines: [...(cfg.filter?.pipelines ?? [])],
    results: [...(cfg.filter?.results ?? [])],
    origins: [...(cfg.filter?.origins ?? [])],
    collectPipelineLogs: Boolean(cfg.collect?.pipeline_logs),
    collectJobsOverview: Boolean(cfg.collect?.jobs_overview),
  };
}

function fromBlueprintSandbox(cfg: BlueprintSandboxConfig): SandboxSettings {
  return {
    vendor: cfg.vendor ?? "",
    segment: cfg.segment === "stable" ? "stable" : "on_demand",
    image: cfg.image ?? "",
    profile: cfg.profile ?? "",
    region: cfg.region ?? "",
    checkout: Boolean(cfg.checkout),
    ttlMinutes: cfg.ttl_minutes ?? 0,
    ...(cfg.labels ? { labels: { ...cfg.labels } } : {}),
  };
}

function fromBlueprintPrompt(cfg: BlueprintPromptConfig): PromptSettings {
  let policyMode: PromptSettings["policyMode"] = "edit";
  if (cfg.policy_mode === "read_only" || cfg.policy_mode === "edit" || cfg.policy_mode === "full") {
    policyMode = cfg.policy_mode;
  }
  return {
    prompt: cfg.prompt,
    client: cfg.client ?? "",
    model: cfg.model ?? "",
    effort: cfg.effort ?? "",
    policyMode,
    inheritTriggerContext: cfg.inherit_trigger_context ?? true,
    waitForSubagents: cfg.wait_for_subagents ?? true,
    timeoutMinutes: cfg.timeout_minutes ?? 0,
    maxSubagents: cfg.max_subagents ?? 0,
  };
}

function fromBlueprintCreatePR(cfg: BlueprintCreatePRConfig): CreatePRSettings {
  return {
    title: cfg.title ?? "",
    description: cfg.description ?? "",
    branchPrefix: cfg.branch_prefix ?? "",
    targetBranch: cfg.target_branch ?? "",
    draft: Boolean(cfg.draft),
    includeEvidence: Boolean(cfg.include_evidence),
  };
}

function fromBlueprintCustom(cfg: BlueprintCustomConfig): CustomSettings {
  return {
    type: cfg.type,
    capability: cfg.capability ?? "",
  };
}

function nodeFromBlueprint(node: BlueprintNode, index: number): FlowNode {
  const column = index % 4;
  const row = Math.floor(index / 4);
  const position = node.position
    ? { x: node.position.x, y: node.position.y }
    : { x: 40 + column * 310, y: 120 + row * 220 };

  const out: FlowNode = {
    id: node.id,
    name: node.name ?? node.id,
    kind: node.kind,
    position,
    inputs: fromBlueprintPorts(node.inputs, canonicalInputs(node.kind)),
    outputs: fromBlueprintPorts(node.outputs, canonicalOutputs(node.kind)),
  };

  if (node.kind === "trigger" && node.trigger) out.trigger = fromBlueprintTrigger(node.trigger);
  else if (node.kind === "sandbox" && node.sandbox) out.sandbox = fromBlueprintSandbox(node.sandbox);
  else if (node.kind === "prompt" && node.prompt) out.prompt = fromBlueprintPrompt(node.prompt);
  else if (node.kind === "create_pr" && node.create_pr) out.createPR = fromBlueprintCreatePR(node.create_pr);
  else if (node.kind === "custom" && node.custom) out.custom = fromBlueprintCustom(node.custom);
  return out;
}

function fallbackConnectionId(conn: BlueprintConnection, used: Set<string>): string {
  const raw = `${conn.from.node}-${conn.from.port}-to-${conn.to.node}-${conn.to.port}`
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .slice(0, 56);
  const base = raw || "conn";
  let candidate = base;
  let suffix = 2;
  while (used.has(candidate)) {
    candidate = `${base}-${suffix}`;
    suffix += 1;
  }
  used.add(candidate);
  return candidate;
}

/** Convert a validated BlueprintDoc into an editor FlowGraph. */
export function blueprintToGraph(doc: BlueprintDoc): FlowGraph {
  const usedConnIDs = new Set<string>();
  const connections: FlowConnection[] = (doc.connections ?? []).map(conn => {
    let id = conn.id;
    if (!id || usedConnIDs.has(id)) id = fallbackConnectionId(conn, usedConnIDs);
    else usedConnIDs.add(id);
    return {
      id,
      from: { nodeId: conn.from.node, portName: conn.from.port },
      to: { nodeId: conn.to.node, portName: conn.to.port },
    };
  });

  return {
    id: doc.id,
    name: doc.name ?? doc.id,
    description: doc.description ?? "",
    nodes: doc.nodes.map(nodeFromBlueprint),
    connections,
  };
}

/** Validate an in-memory FlowGraph using the Go blueprint schema rules. */
export function validateFlowGraph(graph: FlowGraph): ValidationProblem[] {
  return validateBlueprint(graphToBlueprint(graph));
}

/** Validate and serialize a FlowGraph as a runnable v1 JSON blueprint. */
export function exportBlueprintJSON(graph: FlowGraph): ExportBlueprintResult {
  const blueprint = graphToBlueprint(graph);
  const problems = validateBlueprint(blueprint);
  if (problems.length > 0) {
    return { ok: false, error: formatProblems(problems), problems };
  }
  return {
    ok: true,
    json: `${JSON.stringify(blueprint, null, 2)}\n`,
    blueprint,
  };
}

/** Parse and validate a JSON blueprint file without throwing on bad input. */
export function importBlueprintJSON(raw: string): ImportBlueprintResult {
  const trimmed = raw.trim();
  if (!trimmed) {
    const problems = [{ path: "", message: "blueprint file is empty" }];
    return { ok: false, error: formatProblems(problems), problems };
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch (err) {
    const looksLikeYAML = /^version\s*:/m.test(trimmed);
    const message = looksLikeYAML
      ? "YAML blueprints are not supported in the browser editor; import a JSON blueprint file (.blueprint.json)"
      : `invalid JSON: ${err instanceof Error ? err.message : String(err)}`;
    const problems = [{ path: "", message }];
    return { ok: false, error: message, problems };
  }

  const problems = validateBlueprint(parsed);
  if (problems.length > 0) {
    return { ok: false, error: formatProblems(problems), problems };
  }

  const blueprint = parsed as BlueprintDoc;
  return {
    ok: true,
    graph: blueprintToGraph(blueprint),
    blueprint,
  };
}
