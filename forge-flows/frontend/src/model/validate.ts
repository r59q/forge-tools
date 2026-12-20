import { BLUEPRINT_VERSION } from "./blueprint-types.js";
import type { ValidationProblem } from "./blueprint-types.js";
import { canonicalInputs, canonicalOutputs } from "./catalog.js";
import type { NodeKind, PortKind, PortSpec } from "./types.js";
import {
  validateCreatePRConfig,
  validateCustomConfig,
  validatePromptConfig,
  validateSandboxConfig,
  validateTriggerConfig,
} from "./validate-configs.js";
import type { AddProblem } from "./validate-configs.js";
import { checkOptionalString, checkUnknownFields, isNodeKind, isPortKind, isRecord, isValidID } from "./validate-helpers.js";

const BLUEPRINT_FIELDS = new Set(["version", "id", "name", "description", "nodes", "connections"]);
const NODE_FIELDS = new Set([
  "id",
  "name",
  "kind",
  "position",
  "inputs",
  "outputs",
  "trigger",
  "sandbox",
  "prompt",
  "create_pr",
  "custom",
]);
const POSITION_FIELDS = new Set(["x", "y"]);
const PORT_FIELDS = new Set(["name", "kind", "required", "description"]);
const CONN_FIELDS = new Set(["id", "from", "to"]);
const ENDPOINT_FIELDS = new Set(["node", "port"]);

interface IndexedNode {
  id: string;
  kind: NodeKind;
  inputs: Map<string, PortSpec>;
  outputs: Map<string, PortSpec>;
}

/** Validate a decoded JSON blueprint against the v1 schema and graph rules. */
export function validateBlueprint(raw: unknown): ValidationProblem[] {
  const problems: ValidationProblem[] = [];
  const add: AddProblem = (path, message) => {
    problems.push({ path, message });
  };

  if (!isRecord(raw)) {
    add("", "blueprint must be a JSON object");
    return problems;
  }

  checkUnknownFields(raw, BLUEPRINT_FIELDS, "", add);
  checkOptionalString(raw, "name", "", add);
  checkOptionalString(raw, "description", "", add);
  if (raw.version !== BLUEPRINT_VERSION) {
    add("version", `must be ${BLUEPRINT_VERSION}`);
  }
  if (typeof raw.id !== "string" || !isValidID(raw.id)) {
    add("id", "must be a lowercase identifier (letters, digits, '-' or '_')");
  }
  if (!Array.isArray(raw.nodes) || raw.nodes.length === 0) {
    add("nodes", "must contain at least one node");
    return problems;
  }

  const index = validateNodes(raw.nodes, add);
  validateConnections(raw.connections, index, add);
  return problems;
}

function validateNodes(rawNodes: unknown[], add: AddProblem): Map<string, IndexedNode> {
  const index = new Map<string, IndexedNode>();
  for (let i = 0; i < rawNodes.length; i += 1) {
    const raw = rawNodes[i];
    if (!isRecord(raw)) {
      add(`nodes[${i}]`, "must be an object");
      continue;
    }
    const id = typeof raw.id === "string" ? raw.id : "";
    const path = id ? `nodes.${id}` : `nodes[${i}]`;
    checkUnknownFields(raw, NODE_FIELDS, path, add);
    checkOptionalString(raw, "name", path, add);
    validateNodeID(id, path, index, add);

    if (!isNodeKind(raw.kind)) {
      add(`${path}.kind`, `unknown node kind "${String(raw.kind ?? "")}"`);
      continue;
    }

    if (raw.position !== undefined) validatePosition(raw.position, `${path}.position`, add);
    validateNodeConfigs(raw, raw.kind, path, add);
    const ports = validateNodePorts(raw, raw.kind, path, add);

    if (id && isValidID(id) && !index.has(id)) {
      index.set(id, { id, kind: raw.kind, inputs: ports.inputs, outputs: ports.outputs });
    }
  }
  return index;
}

function validateNodeID(id: string, path: string, index: Map<string, IndexedNode>, add: AddProblem): void {
  if (!id) {
    add(`${path}.id`, "is required");
  } else if (!isValidID(id)) {
    add(`${path}.id`, `invalid node id "${id}"`);
  } else if (index.has(id)) {
    add(`${path}.id`, `duplicate node id "${id}"`);
  }
}

function validatePosition(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, POSITION_FIELDS, path, add);
  for (const axis of ["x", "y"] as const) {
    const val = raw[axis];
    if (typeof val !== "number" || !Number.isInteger(val)) {
      add(`${path}.${axis}`, "must be an integer");
    } else if (val < 0) {
      add(`${path}.${axis}`, "must not be negative");
    }
  }
}

function validateNodeConfigs(raw: Record<string, unknown>, kind: NodeKind, path: string, add: AddProblem): void {
  const blocks: ReadonlyArray<{ kind: NodeKind; key: string; fn: (v: unknown, p: string, a: AddProblem) => void }> = [
    { kind: "trigger", key: "trigger", fn: validateTriggerConfig },
    { kind: "sandbox", key: "sandbox", fn: validateSandboxConfig },
    { kind: "prompt", key: "prompt", fn: validatePromptConfig },
    { kind: "create_pr", key: "create_pr", fn: validateCreatePRConfig },
    { kind: "custom", key: "custom", fn: validateCustomConfig },
  ];

  for (const block of blocks) {
    const present = raw[block.key] !== undefined;
    if (present && block.kind !== kind) {
      add(`${path}.${block.key}`, `not allowed for kind "${kind}"`);
    } else if (block.kind === kind) {
      if (!present) {
        add(`${path}.${block.key}`, `is required for kind "${kind}"`);
      } else {
        block.fn(raw[block.key], `${path}.${block.key}`, add);
      }
    }
  }
}

function validateNodePorts(
  raw: Record<string, unknown>,
  kind: NodeKind,
  path: string,
  add: AddProblem,
): { inputs: Map<string, PortSpec>; outputs: Map<string, PortSpec> } {
  const hasInputs = Array.isArray(raw.inputs) && raw.inputs.length > 0;
  const hasOutputs = Array.isArray(raw.outputs) && raw.outputs.length > 0;
  if (kind === "trigger" && hasInputs) {
    add(`${path}.inputs`, "trigger nodes cannot declare input ports");
  }
  if (kind === "custom" && !hasInputs && !hasOutputs) {
    add(path, "custom nodes must declare at least one input or output port");
  }

  const declaredIn = validatePortList(raw.inputs, `${path}.inputs`, true, add);
  const declaredOut = validatePortList(raw.outputs, `${path}.outputs`, false, add);

  if (hasInputs) checkCanonicalPorts(`${path}.inputs`, canonicalInputs(kind), declaredIn, true, add);
  if (hasOutputs) checkCanonicalPorts(`${path}.outputs`, canonicalOutputs(kind), declaredOut, false, add);

  const effectiveIn = hasInputs ? declaredIn : toPortMap(canonicalInputs(kind));
  const effectiveOut = hasOutputs ? declaredOut : toPortMap(canonicalOutputs(kind));
  return { inputs: effectiveIn, outputs: effectiveOut };
}

function toPortMap(ports: PortSpec[]): Map<string, PortSpec> {
  const map = new Map<string, PortSpec>();
  for (const port of ports) map.set(port.name, port);
  return map;
}

function validatePortEntry(
  item: unknown,
  path: string,
  index: number,
  allowRequired: boolean,
  seen: Map<string, PortSpec>,
  add: AddProblem,
): void {
  if (!isRecord(item)) {
    add(`${path}[${index}]`, "must be an object");
    return;
  }
  const name = typeof item.name === "string" ? item.name : "";
  const pPath = name ? `${path}.${name}` : `${path}[${index}]`;
  checkUnknownFields(item, PORT_FIELDS, pPath, add);

  let validName = false;
  if (!name) add(`${pPath}.name`, "is required");
  else if (!isValidID(name)) add(`${pPath}.name`, `invalid port name "${name}"`);
  else if (seen.has(name)) add(`${pPath}.name`, `duplicate port name "${name}"`);
  else validName = true;

  const kind = item.kind;
  const validKind = isPortKind(kind);
  if (!validKind) add(`${pPath}.kind`, `unknown port kind "${String(kind ?? "")}"`);
  if (!allowRequired && item.required === true) {
    add(`${pPath}.required`, "output ports cannot be marked required");
  }
  if (validName && validKind) {
    seen.set(name, {
      name,
      kind: kind as PortKind,
      required: item.required === true,
      description: typeof item.description === "string" ? item.description : undefined,
    });
  }
}

function validatePortList(
  raw: unknown,
  path: string,
  allowRequired: boolean,
  add: AddProblem,
): Map<string, PortSpec> {
  const seen = new Map<string, PortSpec>();
  if (raw === undefined) return seen;
  if (!Array.isArray(raw)) {
    add(path, "must be an array of ports");
    return seen;
  }
  for (let i = 0; i < raw.length; i += 1) {
    validatePortEntry(raw[i], path, i, allowRequired, seen, add);
  }
  return seen;
}

function checkCanonicalPorts(
  path: string,
  canonical: PortSpec[],
  declared: Map<string, PortSpec>,
  isInput: boolean,
  add: AddProblem,
): void {
  for (const want of canonical) {
    const got = declared.get(want.name);
    if (!got) {
      if (!isInput || want.required) {
        add(path, `missing canonical port "${want.name}" of kind "${want.kind}"`);
      }
      continue;
    }
    if (got.kind !== want.kind) {
      add(`${path}.${want.name}.kind`, `canonical port "${want.name}" must have kind "${want.kind}", got "${got.kind}"`);
    }
  }
}

function validateConnections(raw: unknown, index: Map<string, IndexedNode>, add: AddProblem): void {
  const connIDs = new Set<string>();
  const connectedInputs = new Set<string>();
  const adj = new Map<string, string[]>();

  if (raw !== undefined && !Array.isArray(raw)) {
    add("connections", "must be an array of connections");
    return;
  }

  const list = Array.isArray(raw) ? raw : [];
  for (let i = 0; i < list.length; i += 1) {
    validateOneConnection(list[i], i, index, connIDs, connectedInputs, adj, add);
  }

  for (const node of index.values()) {
    for (const port of node.inputs.values()) {
      if (port.required && !connectedInputs.has(`${node.id}\0${port.name}`)) {
        add(`nodes.${node.id}.inputs.${port.name}`, "required input port is not connected");
      }
    }
  }

  const cycle = findCycle(index, adj);
  if (cycle.length > 0) {
    add("connections", `connections form a cycle: ${cycle.join(" -> ")}`);
  }
}

function validateOneConnection(
  raw: unknown,
  idx: number,
  index: Map<string, IndexedNode>,
  connIDs: Set<string>,
  connectedInputs: Set<string>,
  adj: Map<string, string[]>,
  add: AddProblem,
): void {
  if (!isRecord(raw)) {
    add(`connections[${idx}]`, "must be an object");
    return;
  }
  const id = typeof raw.id === "string" ? raw.id : "";
  const path = id ? `connections.${id}` : `connections[${idx}]`;
  checkUnknownFields(raw, CONN_FIELDS, path, add);
  if (id) {
    if (!isValidID(id)) add(`${path}.id`, `invalid connection id "${id}"`);
    else if (connIDs.has(id)) add(`${path}.id`, `duplicate connection id "${id}"`);
    else connIDs.add(id);
  }

  const from = resolveEndpoint(raw.from, `${path}.from`, index, true, add);
  const to = resolveEndpoint(raw.to, `${path}.to`, index, false, add);
  if (from.node && from.node === to.node) {
    add(path, `node "${from.node}" cannot connect to itself (cycle)`);
    return;
  }
  if (!from.port || !to.port) return;
  if (from.port.kind !== to.port.kind) {
    add(
      path,
      `incompatible port kinds: output ${from.node}.${from.port.name} (${from.port.kind}) cannot connect to input ${to.node}.${to.port.name} (${to.port.kind})`,
    );
    return;
  }

  const targetKey = `${to.node}\0${to.port.name}`;
  if (connectedInputs.has(targetKey)) {
    add(`${path}.to`, `input port ${to.node}.${to.port.name} is already connected`);
    return;
  }
  connectedInputs.add(targetKey);
  const edges = adj.get(from.node) ?? [];
  edges.push(to.node);
  adj.set(from.node, edges);
}

function resolveEndpoint(
  raw: unknown,
  path: string,
  index: Map<string, IndexedNode>,
  wantOutput: boolean,
  add: AddProblem,
): { node: string; port?: PortSpec } {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return { node: "" };
  }
  checkUnknownFields(raw, ENDPOINT_FIELDS, path, add);
  const nodeId = typeof raw.node === "string" ? raw.node : "";
  const portName = typeof raw.port === "string" ? raw.port : "";
  if (!nodeId) {
    add(`${path}.node`, "is required");
    return { node: "" };
  }
  const node = index.get(nodeId);
  if (!node) {
    add(`${path}.node`, `unknown node "${nodeId}"`);
    return { node: nodeId };
  }
  if (!portName) {
    add(`${path}.port`, "is required");
    return { node: nodeId };
  }

  const expected = wantOutput ? node.outputs : node.inputs;
  const opposite = wantOutput ? node.inputs : node.outputs;
  const expectedLabel = wantOutput ? "output" : "input";
  const oppositeLabel = wantOutput ? "input" : "output";

  const found = expected.get(portName);
  if (found) return { node: nodeId, port: found };
  if (opposite.has(portName)) {
    add(`${path}.port`, `port "${portName}" on node "${nodeId}" is an ${oppositeLabel} port, not an ${expectedLabel} port`);
  } else {
    add(`${path}.port`, `unknown ${expectedLabel} port "${portName}" on node "${nodeId}"`);
  }
  return { node: nodeId };
}

function findCycle(index: Map<string, IndexedNode>, adj: Map<string, string[]>): string[] {
  const state = new Map<string, number>();
  const stack: string[] = [];
  const stackPos = new Map<string, number>();

  const dfs = (id: string): string[] => {
    state.set(id, 1);
    stackPos.set(id, stack.length);
    stack.push(id);

    for (const next of adj.get(id) ?? []) {
      const nextState = state.get(next) ?? 0;
      if (nextState === 1) {
        const start = stackPos.get(next) ?? 0;
        return [...stack.slice(start), next];
      }
      if (nextState === 0) {
        const cycle = dfs(next);
        if (cycle.length > 0) return cycle;
      }
    }

    stack.pop();
    stackPos.delete(id);
    state.set(id, 2);
    return [];
  };

  for (const id of index.keys()) {
    if ((state.get(id) ?? 0) === 0) {
      const cycle = dfs(id);
      if (cycle.length > 0) return cycle;
    }
  }
  return [];
}
