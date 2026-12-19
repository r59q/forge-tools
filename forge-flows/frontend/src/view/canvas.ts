import { NODE_KIND_LABELS } from "../model/catalog.js";
import type { FlowGraphStore } from "../model/store.js";
import type { FlowConnection, FlowGraph, FlowNode, Point, PortDirection, PortSpec, SelectedPort } from "../model/types.js";
import { el, svgEl } from "./dom.js";
import { bezierPath, clientToSurface, socketCenter } from "./geometry.js";

interface NodeDragState {
  kind: "node";
  pointerId: number;
  nodeId: string;
  offsetX: number;
  offsetY: number;
}

interface WireDragState {
  kind: "wire";
  pointerId: number;
  startPort: SelectedPort;
  originClient: Point;
  moved: boolean;
}

type DragState = NodeDragState | WireDragState | null;

const DRAG_THRESHOLD_PX = 6;

function portKey(nodeId: string, direction: PortDirection, portName: string): string {
  return `${nodeId}:${direction}:${portName}`;
}

function summarizeTrigger(node: FlowNode): string {
  const cfg = node.trigger;
  if (!cfg) return "";
  const repo = cfg.repositories[0] ?? "any repo";
  const pipe = cfg.pipelines[0] ?? "any pipeline";
  const branch = cfg.defaultBranchOnly ? "default branch" : (cfg.branches[0] ?? "any branch");
  return `${repo} · ${pipe} · ${branch}`;
}

function summarizePrompt(node: FlowNode): string {
  const text = node.prompt?.prompt.trim() ?? "";
  if (!text) return "No prompt text";
  return text.length > 44 ? `${text.slice(0, 44)}...` : text;
}

function summarizeNode(node: FlowNode): string {
  switch (node.kind) {
    case "trigger":
      return summarizeTrigger(node);
    case "sandbox":
      return node.sandbox ? `${node.sandbox.vendor || "default"} · ${node.sandbox.profile || node.sandbox.segment}` : "";
    case "prompt":
      return summarizePrompt(node);
    case "create_pr":
      return node.createPR ? `${node.createPR.draft ? "Draft" : "Ready"} · ${node.createPR.branchPrefix || "auto"}` : "";
    case "custom":
      return node.custom ? (node.custom.capability || node.custom.type) : "";
  }
}

/** Interactive shader-graph style canvas showing nodes, named ports, and Bezier connections. */
export class CanvasView {
  readonly root: HTMLElement;
  private readonly svgLayer: SVGSVGElement;
  private readonly wiresGroup: SVGGElement;
  private readonly previewWire: SVGPathElement;
  private readonly nodesLayer: HTMLElement;
  private readonly socketElements = new Map<string, HTMLElement>();
  private drag: DragState = null;

  constructor(
    private readonly store: FlowGraphStore,
    private readonly onStatus: (message: string) => void,
  ) {
    this.wiresGroup = svgEl("g", { class: "ff-wires-group" });
    this.previewWire = svgEl("path", { class: "ff-wire ff-wire-preview", d: "" });
    this.svgLayer = svgEl("svg", { class: "ff-svg-layer", "aria-hidden": "false" }, this.wiresGroup, this.previewWire);
    this.nodesLayer = el("div", { class: "ff-nodes-layer" });
    this.root = el(
      "div",
      { class: "ff-canvas", tabindex: 0, role: "region", "aria-label": "Workflow canvas" },
      this.svgLayer,
      this.nodesLayer,
    );

    this.root.addEventListener("pointerdown", event => this.onCanvasPointerDown(event));
    this.root.addEventListener("pointermove", event => this.onPointerMove(event));
    this.root.addEventListener("pointerup", event => this.onPointerUp(event));
    this.root.addEventListener("pointercancel", () => this.clearDrag());
  }

  /** Render all nodes and Bezier connection curves from current store state. */
  render(): void {
    const graph = this.store.getGraph();
    this.socketElements.clear();
    this.nodesLayer.replaceChildren(...graph.nodes.map(node => this.renderNode(node)));
    this.updateCanvasBounds(graph);
    this.renderWires(graph);
  }

  /** Recompute SVG wire geometry after layout changes (e.g. window resize). */
  refreshWires(): void {
    this.renderWires(this.store.getGraph());
  }

  private renderNode(node: FlowNode): HTMLElement {
    const sel = this.store.getSelection();
    const isSelected = sel.kind === "node" && sel.nodeId === node.id;
    const header = el(
      "div",
      { class: "ff-node-header", "data-drag-node": node.id },
      el("span", { class: "ff-node-kind" }, NODE_KIND_LABELS[node.kind]),
      el("span", { class: "ff-node-title" }, node.name),
    );
    header.addEventListener("pointerdown", event => this.startNodeDrag(event, node));

    const summary = el("div", { class: "ff-node-summary" }, summarizeNode(node));
    const inputsCol = el(
      "div",
      { class: "ff-port-col ff-port-col-in" },
      ...node.inputs.map(port => this.renderPort(node, port, "input")),
    );
    const outputsCol = el(
      "div",
      { class: "ff-port-col ff-port-col-out" },
      ...node.outputs.map(port => this.renderPort(node, port, "output")),
    );

    const card = el(
      "article",
      {
        class: `ff-node ff-kind-${node.kind}${isSelected ? " is-selected" : ""}`,
        "data-node-id": node.id,
        "data-node-kind": node.kind,
        style: `left:${node.position.x}px;top:${node.position.y}px`,
      },
      header,
      summary,
      el("div", { class: "ff-node-ports" }, inputsCol, outputsCol),
    );

    card.addEventListener("pointerdown", event => {
      const target = event.target as HTMLElement;
      if (target.closest(".ff-port")) return;
      this.store.selectNode(node.id);
    });

    return card;
  }

  private renderPort(node: FlowNode, port: PortSpec, direction: PortDirection): HTMLButtonElement {
    const sel = this.store.getSelection();
    const pending = this.store.getPendingPort();
    const isSelected =
      sel.kind === "port" &&
      sel.port.nodeId === node.id &&
      sel.port.portName === port.name &&
      sel.port.direction === direction;
    const isPending =
      pending !== null &&
      pending.nodeId === node.id &&
      pending.portName === port.name &&
      pending.direction === direction;

    const socket = el("span", { class: `ff-port-socket ff-port-kind-${port.kind}` });
    this.socketElements.set(portKey(node.id, direction, port.name), socket);

    const label = el("span", { class: "ff-port-name" }, port.name);
    const kindBadge = el("span", { class: "ff-port-type" }, port.kind);
    const dirWord = direction === "input" ? "Input" : "Output";
    const children = direction === "input" ? [socket, label, kindBadge] : [kindBadge, label, socket];

    const button = el(
      "button",
      {
        type: "button",
        class: `ff-port ff-port-${direction}${isSelected ? " is-selected" : ""}${isPending ? " is-pending" : ""}`,
        "data-node-id": node.id,
        "data-port-name": port.name,
        "data-port-direction": direction,
        "data-port-kind": port.kind,
        "aria-label": `${dirWord} port ${port.name} (${port.kind}) on ${node.name}`,
      },
      ...children,
    );

    button.addEventListener("pointerdown", event => {
      event.stopPropagation();
      this.startWireDrag(event, { nodeId: node.id, portName: port.name, direction });
    });

    return button;
  }

  private renderWires(graph: FlowGraph): void {
    const sel = this.store.getSelection();
    const elements: SVGElement[] = [];

    for (const conn of graph.connections) {
      const points = this.connectionEndpoints(graph, conn);
      if (!points) continue;

      const d = bezierPath(points.start, points.end);
      const isSelected = sel.kind === "connection" && sel.connectionId === conn.id;
      const hit = svgEl("path", { class: "ff-wire-hit", d });
      const visible = svgEl("path", {
        class: `ff-wire ff-port-kind-${points.kind}${isSelected ? " is-selected" : ""}`,
        d,
      });
      const group = svgEl(
        "g",
        {
          class: "ff-wire-group",
          "data-connection-id": conn.id,
          "data-from": `${conn.from.nodeId}:${conn.from.portName}`,
          "data-to": `${conn.to.nodeId}:${conn.to.portName}`,
          role: "button",
          "aria-label": `Connection ${conn.from.nodeId}.${conn.from.portName} to ${conn.to.nodeId}.${conn.to.portName}`,
        },
        hit,
        visible,
      );
      group.addEventListener("pointerdown", event => {
        event.stopPropagation();
        this.store.selectConnection(conn.id);
      });
      elements.push(group);
    }

    this.wiresGroup.replaceChildren(...elements);
  }

  private connectionEndpoints(
    graph: FlowGraph,
    conn: FlowConnection,
  ): { start: Point; end: Point; kind: string } | null {
    const fromNode = graph.nodes.find(node => node.id === conn.from.nodeId);
    const toNode = graph.nodes.find(node => node.id === conn.to.nodeId);
    if (!fromNode || !toNode) return null;

    const fromSocket = this.socketElements.get(portKey(conn.from.nodeId, "output", conn.from.portName));
    const toSocket = this.socketElements.get(portKey(conn.to.nodeId, "input", conn.to.portName));
    const start = fromSocket ? socketCenter(fromSocket, this.root) : { x: fromNode.position.x + 240, y: fromNode.position.y + 60 };
    const end = toSocket ? socketCenter(toSocket, this.root) : { x: toNode.position.x, y: toNode.position.y + 60 };
    const portSpec = fromNode.outputs.find(port => port.name === conn.from.portName);
    return { start, end, kind: portSpec?.kind ?? "trigger" };
  }

  private updateCanvasBounds(graph: FlowGraph): void {
    const maxX = graph.nodes.reduce((acc, node) => Math.max(acc, node.position.x + 360), 1280);
    const maxY = graph.nodes.reduce((acc, node) => Math.max(acc, node.position.y + 280), 680);
    this.svgLayer.setAttribute("width", String(maxX));
    this.svgLayer.setAttribute("height", String(maxY));
    this.nodesLayer.style.minWidth = `${maxX}px`;
    this.nodesLayer.style.minHeight = `${maxY}px`;
  }

  private onCanvasPointerDown(event: PointerEvent): void {
    const target = event.target as HTMLElement;
    if (target.closest(".ff-node") || target.closest(".ff-wire-group")) return;
    this.store.selectNode(null);
    this.onStatus("");
  }

  private startNodeDrag(event: PointerEvent, node: FlowNode): void {
    if (event.button !== 0) return;
    event.preventDefault();
    event.stopPropagation();
    this.store.selectNode(node.id);
    const cursor = clientToSurface(event.clientX, event.clientY, this.root);
    this.drag = {
      kind: "node",
      pointerId: event.pointerId,
      nodeId: node.id,
      offsetX: cursor.x - node.position.x,
      offsetY: cursor.y - node.position.y,
    };
    this.root.setPointerCapture(event.pointerId);
  }

  private startWireDrag(event: PointerEvent, port: SelectedPort): void {
    if (event.button !== 0) return;
    event.preventDefault();
    this.drag = {
      kind: "wire",
      pointerId: event.pointerId,
      startPort: port,
      originClient: { x: event.clientX, y: event.clientY },
      moved: false,
    };
    this.root.setPointerCapture(event.pointerId);
  }

  private onPointerMove(event: PointerEvent): void {
    if (!this.drag || event.pointerId !== this.drag.pointerId) return;

    if (this.drag.kind === "node") {
      const cursor = clientToSurface(event.clientX, event.clientY, this.root);
      this.store.moveNode(this.drag.nodeId, {
        x: cursor.x - this.drag.offsetX,
        y: cursor.y - this.drag.offsetY,
      });
      return;
    }

    const dx = event.clientX - this.drag.originClient.x;
    const dy = event.clientY - this.drag.originClient.y;
    if (!this.drag.moved && Math.hypot(dx, dy) >= DRAG_THRESHOLD_PX) {
      this.drag.moved = true;
    }
    if (!this.drag.moved) return;

    const socket = this.socketElements.get(
      portKey(this.drag.startPort.nodeId, this.drag.startPort.direction, this.drag.startPort.portName),
    );
    if (!socket) return;
    const start = socketCenter(socket, this.root);
    const end = clientToSurface(event.clientX, event.clientY, this.root);
    const path = this.drag.startPort.direction === "output" ? bezierPath(start, end) : bezierPath(end, start);
    this.previewWire.setAttribute("d", path);
  }

  private onPointerUp(event: PointerEvent): void {
    if (!this.drag || event.pointerId !== this.drag.pointerId) return;
    const active = this.drag;
    this.clearDrag();

    if (active.kind === "node") return;

    if (active.moved) {
      const targetPort = this.portAtClientPoint(event.clientX, event.clientY);
      if (targetPort) {
        this.attemptConnect(active.startPort, targetPort);
      } else {
        this.store.selectPort(active.startPort);
      }
      return;
    }

    this.handlePortClick(active.startPort);
  }

  private handlePortClick(clicked: SelectedPort): void {
    const pending = this.store.getPendingPort();
    if (pending && pending.direction !== clicked.direction) {
      const result = this.store.connectPorts(pending, clicked);
      if (result.ok) {
        this.onStatus(
          `Connected ${result.connection.from.nodeId}.${result.connection.from.portName} -> ${result.connection.to.nodeId}.${result.connection.to.portName}`,
        );
        return;
      }
      this.store.selectPort(clicked);
      this.onStatus(result.reason);
      return;
    }
    this.store.selectPort(clicked);
    this.onStatus(`Selected ${clicked.direction} port ${clicked.portName}. Click or drag to a compatible port to connect.`);
  }

  private attemptConnect(first: SelectedPort, second: SelectedPort): void {
    const result = this.store.connectPorts(first, second);
    if (result.ok) {
      this.onStatus(`Connected ${result.connection.from.nodeId}.${result.connection.from.portName} -> ${result.connection.to.nodeId}.${result.connection.to.portName}`);
    } else {
      this.onStatus(result.reason);
    }
  }

  private portAtClientPoint(clientX: number, clientY: number): SelectedPort | null {
    const element = document.elementFromPoint(clientX, clientY);
    const button = element?.closest<HTMLElement>(".ff-port");
    if (!button) return null;
    const nodeId = button.dataset.nodeId;
    const portName = button.dataset.portName;
    const direction = button.dataset.portDirection as PortDirection | undefined;
    if (!nodeId || !portName || (direction !== "input" && direction !== "output")) return null;
    return { nodeId, portName, direction };
  }

  private clearDrag(): void {
    if (this.drag && this.root.hasPointerCapture(this.drag.pointerId)) {
      this.root.releasePointerCapture(this.drag.pointerId);
    }
    this.drag = null;
    this.previewWire.setAttribute("d", "");
  }
}
