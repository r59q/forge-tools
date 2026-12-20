import { createNode } from "./catalog.js";
import { createDeploymentFailureExample } from "./examples.js";
import type {
  ConnectResult,
  CreatePRSettings,
  CustomSettings,
  FlowConnection,
  FlowGraph,
  FlowNode,
  GraphMetadataPatch,
  NodeKind,
  NodeOverrides,
  Point,
  PortEndpoint,
  PortSpec,
  PromptSettings,
  SandboxSettings,
  SelectedPort,
  Selection,
  TriggerSettings,
} from "./types.js";

/** Listener invoked whenever graph state, selection, or pending connection changes. */
export type StoreListener = () => void;

function cloneGraph(graph: FlowGraph): FlowGraph {
  return structuredClone(graph);
}

function findPort(node: FlowNode, portName: string, direction: "input" | "output"): PortSpec | undefined {
  const list = direction === "input" ? node.inputs : node.outputs;
  return list.find(port => port.name === portName);
}

function hasPath(connections: FlowConnection[], startId: string, targetId: string): boolean {
  const visited = new Set<string>();
  const queue = [startId];
  while (queue.length > 0) {
    const current = queue.shift();
    if (!current || visited.has(current)) continue;
    if (current === targetId) return true;
    visited.add(current);
    for (const conn of connections) {
      if (conn.from.nodeId === current) queue.push(conn.to.nodeId);
    }
  }
  return false;
}

/**
 * Framework-independent state store for the workflow graph editor.
 * Exposes getGraph() and replaceGraph() for external inspection and import/export.
 */
export class FlowGraphStore {
  private graph: FlowGraph;
  private graphRevision = 0;
  private selection: Selection = { kind: "none" };
  private pendingPort: SelectedPort | null = null;
  private readonly listeners = new Set<StoreListener>();

  constructor(initial: FlowGraph = createDeploymentFailureExample()) {
    this.graph = this.sanitizeGraph(initial);
  }

  /** Subscribe to store updates. Returns an unsubscribe callback. */
  subscribe(listener: StoreListener): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  /** Return a deep copy of the current graph for inspection or export. */
  getGraph(): FlowGraph {
    return cloneGraph(this.graph);
  }

  /** Replace the entire graph, dropping any dangling connections and clearing selection. */
  replaceGraph(next: FlowGraph): void {
    this.graph = this.sanitizeGraph(next);
    this.graphRevision += 1;
    this.selection = { kind: "none" };
    this.pendingPort = null;
    this.notify();
  }

  /** Monotonic counter incremented whenever replaceGraph swaps the entire graph. */
  getGraphRevision(): number {
    return this.graphRevision;
  }

  /** Return a copy of the current selection. */
  getSelection(): Selection {
    return structuredClone(this.selection);
  }

  /** Return a copy of the currently armed port for interactive wiring, if any. */
  getPendingPort(): SelectedPort | null {
    return this.pendingPort ? { ...this.pendingPort } : null;
  }

  /** Return a copy of a single node by ID, if present. */
  getNode(nodeId: string): FlowNode | undefined {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    return node ? structuredClone(node) : undefined;
  }

  /** Return copies of all connections touching a node. */
  getConnectionsForNode(nodeId: string): FlowConnection[] {
    return this.graph.connections
      .filter(conn => conn.from.nodeId === nodeId || conn.to.nodeId === nodeId)
      .map(conn => structuredClone(conn));
  }

  /** Return copies of all connections attached to a specific named port. */
  getConnectionsForPort(port: SelectedPort): FlowConnection[] {
    return this.graph.connections
      .filter(conn => {
        const endpoint = port.direction === "output" ? conn.from : conn.to;
        return endpoint.nodeId === port.nodeId && endpoint.portName === port.portName;
      })
      .map(conn => structuredClone(conn));
  }

  /** Update top-level flow metadata. */
  setMetadata(patch: GraphMetadataPatch): void {
    if (patch.id !== undefined) this.graph.id = patch.id;
    if (patch.name !== undefined) this.graph.name = patch.name;
    if (patch.description !== undefined) this.graph.description = patch.description;
    this.notify();
  }

  /** Add a new node of the given kind, select it, and return a copy. */
  addNode(kind: NodeKind, position?: Point, overrides: NodeOverrides = {}): FlowNode {
    const id = this.uniqueNodeId(overrides.id ?? kind);
    const pos = position ?? this.nextNodePosition();
    const node = createNode(kind, id, pos, { ...overrides, id });
    this.graph.nodes.push(node);
    this.selection = { kind: "node", nodeId: node.id };
    this.pendingPort = null;
    this.notify();
    return structuredClone(node);
  }

  /** Move a node to a new canvas position, keeping all connections attached. */
  moveNode(nodeId: string, position: Point): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node) return false;
    node.position = {
      x: Math.max(0, Math.round(position.x)),
      y: Math.max(0, Math.round(position.y)),
    };
    this.notify();
    return true;
  }

  /** Rename an existing node. */
  updateNodeName(nodeId: string, name: string): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node) return false;
    node.name = name;
    this.notify();
    return true;
  }

  /** Update trigger node settings. */
  updateTriggerSettings(nodeId: string, patch: Partial<TriggerSettings>): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node || !node.trigger) return false;
    node.trigger = {
      ...node.trigger,
      ...patch,
      repositories: patch.repositories ? [...patch.repositories] : node.trigger.repositories,
      branches: patch.branches ? [...patch.branches] : node.trigger.branches,
      pipelines: patch.pipelines ? [...patch.pipelines] : node.trigger.pipelines,
      results: patch.results ? [...patch.results] : node.trigger.results,
      origins: patch.origins ? [...patch.origins] : node.trigger.origins,
    };
    this.notify();
    return true;
  }

  /** Update sandbox node settings. */
  updateSandboxSettings(nodeId: string, patch: Partial<SandboxSettings>): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node || !node.sandbox) return false;
    const labels = patch.labels ? { ...patch.labels } : node.sandbox.labels;
    node.sandbox = {
      ...node.sandbox,
      ...patch,
      ...(labels ? { labels } : {}),
    };
    this.notify();
    return true;
  }

  /** Update prompt node settings. */
  updatePromptSettings(nodeId: string, patch: Partial<PromptSettings>): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node || !node.prompt) return false;
    node.prompt = { ...node.prompt, ...patch };
    this.notify();
    return true;
  }

  /** Update create-PR node settings. */
  updateCreatePRSettings(nodeId: string, patch: Partial<CreatePRSettings>): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node || !node.createPR) return false;
    node.createPR = { ...node.createPR, ...patch };
    this.notify();
    return true;
  }

  /** Update custom node settings. */
  updateCustomSettings(nodeId: string, patch: Partial<CustomSettings>): boolean {
    const node = this.graph.nodes.find(item => item.id === nodeId);
    if (!node || !node.custom) return false;
    node.custom = { ...node.custom, ...patch };
    this.notify();
    return true;
  }

  /** Remove a node and all connections referencing it, leaving no dangling links. */
  removeNode(nodeId: string): boolean {
    const index = this.graph.nodes.findIndex(item => item.id === nodeId);
    if (index === -1) return false;

    this.graph.nodes.splice(index, 1);
    const removedConnIds = new Set<string>();
    this.graph.connections = this.graph.connections.filter(conn => {
      const attached = conn.from.nodeId === nodeId || conn.to.nodeId === nodeId;
      if (attached) removedConnIds.add(conn.id);
      return !attached;
    });

    this.clearDeletedReferences(nodeId, removedConnIds);
    this.notify();
    return true;
  }

  /** Connect an output port to an input port if compatible and acyclic. */
  connect(from: PortEndpoint, to: PortEndpoint): ConnectResult {
    const validationError = this.validateConnection(from, to);
    if (validationError) return { ok: false, reason: validationError };

    const connection: FlowConnection = {
      id: this.uniqueConnectionId(from, to),
      from: { ...from },
      to: { ...to },
    };
    this.graph.connections.push(connection);
    this.selection = { kind: "connection", connectionId: connection.id };
    this.pendingPort = null;
    this.notify();
    return { ok: true, connection: structuredClone(connection) };
  }

  /** Connect two ports regardless of which endpoint was selected first. */
  connectPorts(first: SelectedPort, second: SelectedPort): ConnectResult {
    if (first.direction === second.direction) {
      return { ok: false, reason: "Connect an output port to an input port." };
    }
    const output = first.direction === "output" ? first : second;
    const input = first.direction === "input" ? first : second;
    return this.connect(
      { nodeId: output.nodeId, portName: output.portName },
      { nodeId: input.nodeId, portName: input.portName },
    );
  }

  /** Remove a connection by ID. */
  disconnect(connectionId: string): boolean {
    const index = this.graph.connections.findIndex(conn => conn.id === connectionId);
    if (index === -1) return false;
    this.graph.connections.splice(index, 1);
    if (this.selection.kind === "connection" && this.selection.connectionId === connectionId) {
      this.selection = { kind: "none" };
    }
    this.notify();
    return true;
  }

  /** Select a node or clear selection when null. */
  selectNode(nodeId: string | null): void {
    this.pendingPort = null;
    if (!nodeId || !this.graph.nodes.some(node => node.id === nodeId)) {
      this.selection = { kind: "none" };
    } else {
      this.selection = { kind: "node", nodeId };
    }
    this.notify();
  }

  /** Select a connection or clear selection when null. */
  selectConnection(connectionId: string | null): void {
    this.pendingPort = null;
    if (!connectionId || !this.graph.connections.some(conn => conn.id === connectionId)) {
      this.selection = { kind: "none" };
    } else {
      this.selection = { kind: "connection", connectionId };
    }
    this.notify();
  }

  /** Select a specific named port on a node. */
  selectPort(port: SelectedPort | null): void {
    if (!port || !this.portExists(port)) {
      this.selection = { kind: "none" };
      this.pendingPort = null;
    } else {
      this.selection = { kind: "port", port: { ...port } };
      this.pendingPort = { ...port };
    }
    this.notify();
  }

  /** Clear any active pending connection without changing selection. */
  cancelPendingConnection(): void {
    if (!this.pendingPort) return;
    this.pendingPort = null;
    this.notify();
  }

  /** Delete whichever node or connection is currently selected. */
  deleteSelection(): boolean {
    if (this.selection.kind === "node") return this.removeNode(this.selection.nodeId);
    if (this.selection.kind === "connection") return this.disconnect(this.selection.connectionId);
    return false;
  }

  private validateConnection(from: PortEndpoint, to: PortEndpoint): string | null {
    const source = this.graph.nodes.find(node => node.id === from.nodeId);
    const target = this.graph.nodes.find(node => node.id === to.nodeId);
    if (!source || !target) return "Both source and target nodes must exist.";
    if (source.id === target.id) return "Cannot connect a node to itself.";

    const outPort = findPort(source, from.portName, "output");
    const inPort = findPort(target, to.portName, "input");
    if (!outPort || !inPort) return "Both endpoints must reference valid output and input ports.";
    if (outPort.kind !== inPort.kind) {
      return `Port kinds do not match (${outPort.kind} -> ${inPort.kind}).`;
    }

    const duplicate = this.graph.connections.some(
      conn =>
        conn.from.nodeId === from.nodeId &&
        conn.from.portName === from.portName &&
        conn.to.nodeId === to.nodeId &&
        conn.to.portName === to.portName,
    );
    if (duplicate) return "Those ports are already connected.";
    const inputConnected = this.graph.connections.some(
      conn => conn.to.nodeId === to.nodeId && conn.to.portName === to.portName,
    );
    if (inputConnected) return `Input port ${to.nodeId}.${to.portName} is already connected.`;
    if (hasPath(this.graph.connections, target.id, source.id)) {
      return "Connection would create a cycle.";
    }
    return null;
  }

  private sanitizeGraph(input: FlowGraph): FlowGraph {
    const copy = cloneGraph(input);
    const nodesById = new Map(copy.nodes.map(node => [node.id, node]));
    copy.connections = copy.connections.filter(conn => {
      const source = nodesById.get(conn.from.nodeId);
      const target = nodesById.get(conn.to.nodeId);
      if (!source || !target) return false;
      return Boolean(findPort(source, conn.from.portName, "output") && findPort(target, conn.to.portName, "input"));
    });
    return copy;
  }

  private portExists(port: SelectedPort): boolean {
    const node = this.graph.nodes.find(item => item.id === port.nodeId);
    return Boolean(node && findPort(node, port.portName, port.direction));
  }

  private clearDeletedReferences(nodeId: string, removedConnIds: Set<string>): void {
    if (this.pendingPort?.nodeId === nodeId) this.pendingPort = null;
    if (this.selection.kind === "node" && this.selection.nodeId === nodeId) {
      this.selection = { kind: "none" };
    } else if (this.selection.kind === "port" && this.selection.port.nodeId === nodeId) {
      this.selection = { kind: "none" };
    } else if (this.selection.kind === "connection" && removedConnIds.has(this.selection.connectionId)) {
      this.selection = { kind: "none" };
    }
  }

  private uniqueNodeId(base: string): string {
    const taken = new Set(this.graph.nodes.map(node => node.id));
    if (!taken.has(base)) return base;
    let index = 2;
    while (taken.has(`${base}-${index}`)) index += 1;
    return `${base}-${index}`;
  }

  private uniqueConnectionId(from: PortEndpoint, to: PortEndpoint): string {
    const raw = `${from.nodeId}-${from.portName}-to-${to.nodeId}-${to.portName}`
      .toLowerCase()
      .replace(/[^a-z0-9_-]+/g, "-")
      .replace(/^-+|-+$/g, "");
    const base = (raw || "conn").slice(0, 56);
    const taken = new Set(this.graph.connections.map(conn => conn.id));
    if (!taken.has(base)) return base;
    let index = 2;
    while (taken.has(`${base}-${index}`)) index += 1;
    return `${base}-${index}`;
  }

  private nextNodePosition(): Point {
    const count = this.graph.nodes.length;
    const column = count % 4;
    const row = Math.floor(count / 4);
    return { x: 40 + column * 300, y: 100 + row * 220 };
  }

  private notify(): void {
    for (const listener of this.listeners) listener();
  }
}
