import type { GraphExplorerState, GraphLayout, PositionedEdge, PositionedNode } from "../model/graph.js";
import { kindLabel, svg } from "./dom.js";

/** Callbacks emitted by interactive canvas gestures and keyboard controls. */
export interface WebCanvasCallbacks {
  onFocusNode(nodeKey: string): void;
  onSelectNode(nodeKey: string): void;
  onPan(dx: number, dy: number): void;
  onZoom(factor: number): void;
  onResetViewport(): void;
  onStepSelection(delta: number): void;
}

/** Mounted SVG canvas handle that updates in place without losing pointer drag or keyboard focus. */
export interface WebCanvasView {
  update(state: GraphExplorerState, layout: GraphLayout): void;
}

const VIEWBOX_HALF_W = 320;
const VIEWBOX_HALF_H = 230;

/**
 * Mount a persistent Obsidian-style SVG graph canvas with pan, wheel zoom,
 * click-to-focus, and keyboard navigation.
 */
export function createWebCanvas(host: HTMLElement, callbacks: WebCanvasCallbacks): WebCanvasView {
  const svgEl = svg("svg", {
    class: "fl-web-svg",
    viewBox: `${-VIEWBOX_HALF_W} ${-VIEWBOX_HALF_H} ${VIEWBOX_HALF_W * 2} ${VIEWBOX_HALF_H * 2}`,
    role: "application",
    tabindex: "0",
    "aria-label": "Link web graph (arrow keys select nodes, Enter focuses, +/- zooms)",
  });
  const world = svg("g", { class: "fl-web-world" });
  const edgesGroup = svg("g", { class: "fl-web-edges" });
  const nodesGroup = svg("g", { class: "fl-web-nodes" });
  world.append(edgesGroup, nodesGroup);
  svgEl.append(world);
  host.replaceChildren(svgEl);

  let latestSelectedKey = "";
  attachCanvasInteractions(svgEl, () => latestSelectedKey, callbacks);

  return {
    update(state, layout) {
      latestSelectedKey = state.selectedKey;
      const transform = `translate(${state.viewport.panX} ${state.viewport.panY}) scale(${state.viewport.zoom})`;
      world.setAttribute("transform", transform);

      const nodeLookup = new Map<string, PositionedNode>(layout.nodes.map(n => [n.key, n]));
      const edgeEls: Node[] = [];
      for (const edge of layout.edges) {
        const el = buildEdgeElement(edge, nodeLookup);
        if (el) edgeEls.push(el);
      }
      edgesGroup.replaceChildren(...edgeEls);

      const nodeEls = layout.nodes.map(node => buildNodeElement(node, state.selectedKey === node.key, callbacks));
      nodesGroup.replaceChildren(...nodeEls);
    },
  };
}

function buildEdgeElement(edge: PositionedEdge, nodes: ReadonlyMap<string, PositionedNode>): SVGGElement | null {
  const from = nodes.get(edge.fromKey);
  const to = nodes.get(edge.toKey);
  if (!from || !to) return null;

  const line = svg("line", {
    class: `fl-web-edge fl-edge-${edge.kind}`,
    x1: from.x,
    y1: from.y,
    x2: to.x,
    y2: to.y,
  });
  const title = svg("title", {}, edge.excerpt ? `${edge.kind}: ${edge.excerpt}` : edge.kind);
  return svg("g", { class: "fl-web-edge-group", "data-edge-kind": edge.kind }, line, title);
}

function buildNodeElement(
  node: PositionedNode,
  isSelected: boolean,
  callbacks: WebCanvasCallbacks,
): SVGGElement {
  const radius = node.isFocus ? 20 : 13;
  const classes = [
    "fl-web-node",
    `fl-kind-${node.kind}`,
    node.isFocus ? "is-focus" : "",
    isSelected ? "is-selected" : "",
  ].filter(Boolean).join(" ");

  const group = svg(
    "g",
    {
      class: classes,
      transform: `translate(${node.x} ${node.y})`,
      "data-node-key": node.key,
      "data-node-kind": node.kind,
      role: "button",
      tabindex: "0",
      "aria-label": `${kindLabel(node.kind)}: ${node.label}`,
    },
    node.isFocus ? svg("circle", { class: "fl-web-focus-halo", r: radius + 7 }) : null,
    svg("circle", { class: "fl-web-node-dot", r: radius }),
    svg("text", { class: "fl-web-node-label", y: radius + 16, "text-anchor": "middle" }, truncateLabel(node.label, 28)),
    svg("title", {}, `${kindLabel(node.kind)} · ${node.label}\n${node.key}`),
  );

  group.addEventListener("click", ev => {
    ev.stopPropagation();
    callbacks.onFocusNode(node.key);
  });
  group.addEventListener("keydown", ev => {
    if (ev.key === "Enter" || ev.key === " ") {
      ev.preventDefault();
      ev.stopPropagation();
      callbacks.onFocusNode(node.key);
    }
  });
  return group;
}

function attachCanvasInteractions(
  svgEl: SVGSVGElement,
  getSelectedKey: () => string,
  callbacks: WebCanvasCallbacks,
): void {
  let dragging = false;
  let lastX = 0;
  let lastY = 0;

  svgEl.addEventListener("pointerdown", ev => {
    const target = ev.target as Element | null;
    if (target?.closest(".fl-web-node")) return;
    dragging = true;
    lastX = ev.clientX;
    lastY = ev.clientY;
    svgEl.classList.add("is-dragging");
  });

  svgEl.addEventListener("pointermove", ev => {
    if (!dragging) return;
    const dx = ev.clientX - lastX;
    const dy = ev.clientY - lastY;
    lastX = ev.clientX;
    lastY = ev.clientY;
    if (dx !== 0 || dy !== 0) {
      callbacks.onPan(dx, dy);
    }
  });

  const endDrag = (): void => {
    dragging = false;
    svgEl.classList.remove("is-dragging");
  };
  svgEl.addEventListener("pointerup", endDrag);
  svgEl.addEventListener("pointerleave", endDrag);

  svgEl.addEventListener("wheel", ev => {
    ev.preventDefault();
    callbacks.onZoom(ev.deltaY < 0 ? 1.15 : 0.87);
  }, { passive: false });

  svgEl.addEventListener("keydown", ev => {
    handleCanvasKey(ev, getSelectedKey(), callbacks);
  });
}

function handleCanvasKey(
  ev: KeyboardEvent,
  selectedKey: string,
  callbacks: WebCanvasCallbacks,
): void {
  switch (ev.key) {
    case "ArrowRight":
    case "ArrowDown":
      ev.preventDefault();
      callbacks.onStepSelection(1);
      break;
    case "ArrowLeft":
    case "ArrowUp":
      ev.preventDefault();
      callbacks.onStepSelection(-1);
      break;
    case "Enter":
      if (selectedKey) {
        ev.preventDefault();
        callbacks.onFocusNode(selectedKey);
      }
      break;
    case "+":
    case "=":
      ev.preventDefault();
      callbacks.onZoom(1.2);
      break;
    case "-":
      ev.preventDefault();
      callbacks.onZoom(0.83);
      break;
    case "0":
      ev.preventDefault();
      callbacks.onResetViewport();
      break;
    default:
      break;
  }
}

function truncateLabel(value: string, maxLen: number): string {
  return value.length > maxLen ? `${value.slice(0, maxLen - 1)}…` : value;
}
