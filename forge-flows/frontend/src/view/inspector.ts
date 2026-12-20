import { NODE_KIND_LABELS } from "../model/catalog.js";
import type { FlowGraphStore } from "../model/store.js";
import type { FlowConnection, FlowGraph, FlowNode, PortSpec, SelectedPort } from "../model/types.js";
import { el } from "./dom.js";
import { buildStageSettingsForm } from "./node-forms.js";

function selectionSignature(graph: FlowGraph, store: FlowGraphStore): string {
  const sel = store.getSelection();
  const rev = store.getGraphRevision();
  const connSig = graph.connections.map(c => c.id).join(",");
  if (sel.kind === "none") return `none|${rev}|${graph.nodes.length}|${connSig}`;
  if (sel.kind === "node") return `node:${rev}:${sel.nodeId}|${connSig}`;
  if (sel.kind === "connection") return `conn:${rev}:${sel.connectionId}|${connSig}`;
  return `port:${rev}:${sel.port.nodeId}:${sel.port.direction}:${sel.port.portName}|${connSig}`;
}

function findNodePort(node: FlowNode, port: SelectedPort): PortSpec | undefined {
  const list = port.direction === "input" ? node.inputs : node.outputs;
  return list.find(item => item.name === port.portName);
}

/** Right-hand inspector panel for editing the selected node, port, connection, or flow metadata. */
export class InspectorView {
  readonly root: HTMLElement;
  private lastSignature = "";

  constructor(private readonly store: FlowGraphStore) {
    this.root = el("aside", { class: "ff-inspector", "aria-label": "Inspector" });
  }

  /** Re-render the inspector when selection or graph structure changes. */
  render(force = false): void {
    const graph = this.store.getGraph();
    const sig = selectionSignature(graph, this.store);
    if (!force && sig === this.lastSignature) return;
    this.lastSignature = sig;

    const sel = this.store.getSelection();
    this.root.replaceChildren();

    if (sel.kind === "node") {
      const node = this.store.getNode(sel.nodeId);
      if (node) {
        this.renderNodeInspector(node);
        return;
      }
    } else if (sel.kind === "port") {
      const node = this.store.getNode(sel.port.nodeId);
      if (node) {
        this.renderPortInspector(node, sel.port);
        return;
      }
    } else if (sel.kind === "connection") {
      const conn = graph.connections.find(item => item.id === sel.connectionId);
      if (conn) {
        this.renderConnectionInspector(graph, conn);
        return;
      }
    }

    this.renderGraphOverview(graph);
  }

  private renderGraphOverview(graph: FlowGraph): void {
    const idInput = el("input", { type: "text", class: "ff-input", value: graph.id });
    idInput.addEventListener("input", () => this.store.setMetadata({ id: idInput.value }));

    const nameInput = el("input", { type: "text", class: "ff-input", value: graph.name });
    nameInput.addEventListener("input", () => this.store.setMetadata({ name: nameInput.value }));

    const descArea = el("textarea", { class: "ff-textarea", rows: 4 });
    descArea.value = graph.description;
    descArea.addEventListener("input", () => this.store.setMetadata({ description: descArea.value }));

    this.root.append(
      el("h2", { class: "ff-inspector-title" }, "Workflow"),
      el("p", { class: "ff-meta" }, `${graph.nodes.length} nodes · ${graph.connections.length} connections`),
      el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, "Workflow ID"), idInput),
      el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, "Workflow name"), nameInput),
      el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, "Description"), descArea),
      el(
        "p",
        { class: "ff-hint" },
        "Select a node to edit its settings, drag a node header to move it, or click/drag between ports to connect stages.",
      ),
    );
  }

  private renderNodeInspector(node: FlowNode): void {
    const nameInput = el("input", { type: "text", class: "ff-input", value: node.name });
    nameInput.addEventListener("input", () => this.store.updateNodeName(node.id, nameInput.value));

    const removeButton = el("button", { type: "button", class: "ff-btn ff-btn-danger" }, "Remove node");
    removeButton.addEventListener("click", () => this.store.removeNode(node.id));

    const connections = this.store.getConnectionsForNode(node.id);
    const stageForm = buildStageSettingsForm(node, this.store);

    this.root.append(
      el(
        "div",
        { class: "ff-inspector-head" },
        el("h2", { class: "ff-inspector-title" }, NODE_KIND_LABELS[node.kind]),
        el("span", { class: "ff-badge" }, node.id),
      ),
      el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, "Node name"), nameInput),
      ...(stageForm ? [stageForm] : []),
      this.renderConnectionList("Connections", connections),
      el("div", { class: "ff-inspector-actions" }, removeButton),
    );
  }

  private renderPortInspector(node: FlowNode, portRef: SelectedPort): void {
    const spec = findNodePort(node, portRef);
    const connections = this.store.getConnectionsForPort(portRef);
    const kindLabel = spec ? spec.kind : "unknown";
    const requiredText = spec?.required ? "required" : "optional";
    const backBtn = el("button", { type: "button", class: "ff-btn" }, "Inspect node");
    backBtn.addEventListener("click", () => this.store.selectNode(node.id));

    this.root.append(
      el(
        "div",
        { class: "ff-inspector-head" },
        el("h2", { class: "ff-inspector-title" }, `Port: ${portRef.portName}`),
        el("span", { class: `ff-badge ff-port-kind-${kindLabel}` }, kindLabel),
      ),
      el("p", { class: "ff-meta" }, `${portRef.direction} port on ${node.name} (${requiredText})`),
      ...(spec?.description ? [el("p", { class: "ff-hint" }, spec.description)] : []),
      el(
        "p",
        { class: "ff-hint" },
        "Click or drag to a compatible port of the opposite direction to create a connection.",
      ),
      this.renderConnectionList("Port connections", connections),
      el("div", { class: "ff-inspector-actions" }, backBtn),
    );
  }

  private renderConnectionInspector(graph: FlowGraph, conn: FlowConnection): void {
    const fromNode = graph.nodes.find(node => node.id === conn.from.nodeId);
    const toNode = graph.nodes.find(node => node.id === conn.to.nodeId);
    const outPort = fromNode?.outputs.find(port => port.name === conn.from.portName);
    const disconnectBtn = el("button", { type: "button", class: "ff-btn ff-btn-danger" }, "Disconnect");
    disconnectBtn.addEventListener("click", () => this.store.disconnect(conn.id));

    this.root.append(
      el("h2", { class: "ff-inspector-title" }, "Connection"),
      el("p", { class: "ff-meta" }, `Payload kind: ${outPort?.kind ?? "unknown"}`),
      el("div", { class: "ff-conn-detail" }, el("strong", {}, "From: "), `${fromNode?.name ?? conn.from.nodeId}.${conn.from.portName}`),
      el("div", { class: "ff-conn-detail" }, el("strong", {}, "To: "), `${toNode?.name ?? conn.to.nodeId}.${conn.to.portName}`),
      el("div", { class: "ff-inspector-actions" }, disconnectBtn),
    );
  }

  private renderConnectionList(heading: string, connections: FlowConnection[]): HTMLElement {
    const list = el("div", { class: "ff-conn-list" });
    if (connections.length === 0) {
      list.append(el("p", { class: "ff-hint" }, "None"));
    } else {
      for (const conn of connections) {
        const disconnectBtn = el("button", { type: "button", class: "ff-btn ff-btn-small" }, "Disconnect");
        disconnectBtn.addEventListener("click", () => this.store.disconnect(conn.id));
        const label = `${conn.from.nodeId}.${conn.from.portName} -> ${conn.to.nodeId}.${conn.to.portName}`;
        list.append(el("div", { class: "ff-conn-row" }, el("span", { class: "ff-conn-label" }, label), disconnectBtn));
      }
    }
    return el("div", { class: "ff-form-section" }, el("h3", { class: "ff-section-title" }, heading), list);
  }
}
