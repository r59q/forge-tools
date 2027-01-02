import type { LinkerClient } from "../model/client.js";
import {
  applyLoadedView,
  computeGraphLayout,
  createGraphState,
  panViewport,
  previousFocusKey,
  resetKindFilters,
  resetViewport,
  selectNodeKey,
  setViewMode,
  stepSelectedNode,
  toggleKindFilter,
  zoomViewport,
} from "../model/graph.js";
import type { GraphExplorerState, GraphLayout, WebViewMode } from "../model/graph.js";
import { nodeKey, nodeKind } from "../model/types.js";
import type { LinkRecord, NodeID, NodeKind, WebView } from "../model/types.js";
import { renderBacklinksPanel } from "./backlinks-panel.js";
import { h, kindLabel } from "./dom.js";
import { createWebCanvas } from "./web-canvas.js";

/** Pluggable sync or async data source backing mountLinkWeb. */
export interface WebDataSource {
  getDirectView(focus: NodeID): WebView | Promise<WebView>;
  getExpandedView(focus: NodeID, maxDepth?: number): WebView | Promise<WebView>;
  getBacklinks(node: NodeID): LinkRecord[] | Promise<LinkRecord[]>;
  getForwardLinks?(node: NodeID): LinkRecord[] | Promise<LinkRecord[]>;
}

/** Options for mountLinkWeb. */
export interface LinkWebOptions {
  dataSource: WebDataSource;
  initialFocus: NodeID;
  initialMode?: WebViewMode;
  maxNodes?: number;
  maxDepth?: number;
  onFocusChange?: (node: NodeID) => void;
}

/** Handle returned by mountLinkWeb for programmatic focus control and teardown. */
export interface LinkWebController {
  focus(target: NodeID | string): Promise<void>;
  setMode(mode: WebViewMode): Promise<void>;
  getState(): GraphExplorerState;
  destroy(): void;
}

/** Wrap a LinkerClient as a WebDataSource for mountLinkWeb. */
export function clientToWebDataSource(client: LinkerClient, defaults?: { maxNodes?: number; maxDepth?: number }): WebDataSource {
  return {
    getDirectView: focus => client.getDirectView({ focus, maxNodes: defaults?.maxNodes }),
    getExpandedView: (focus, maxDepth) => client.getExpandedView({
      focus,
      maxDepth: maxDepth ?? defaults?.maxDepth ?? 2,
      maxNodes: defaults?.maxNodes,
    }),
    getBacklinks: node => client.getBacklinks({ node }),
    getForwardLinks: node => client.getForwardLinks({ node }),
  };
}

/**
 * Mount the interactive Obsidian-style link web and synced backlinks explorer.
 */
export function mountLinkWeb(container: HTMLElement, options: LinkWebOptions): LinkWebController {
  let state = createGraphState({ mode: options.initialMode, maxNodes: options.maxNodes });
  let requestSeq = 0;
  const knownNodes = new Map<string, NodeID>();
  const ui = createExplorerShell(container);

  const resolveNodeID = (target: NodeID | string): NodeID =>
    (typeof target === "string" ? knownNodes.get(target) ?? { uri: target } : target);

  let latestLayout: GraphLayout = computeGraphLayout(state);
  const canvasView = createWebCanvas(ui.canvasHost, {
    onFocusNode: key => { void loadFocus(resolveNodeID(key), state.mode); },
    onSelectNode: key => { state = selectNodeKey(state, key); render(); },
    onPan: (dx, dy) => { state = panViewport(state, dx, dy); render(); },
    onZoom: factor => { state = zoomViewport(state, factor); render(); },
    onResetViewport: () => { state = resetViewport(state); render(); },
    onStepSelection: delta => {
      state = selectNodeKey(state, stepSelectedNode(latestLayout, state.selectedKey, delta));
      render();
    },
  });

  const render = (): void => {
    latestLayout = computeGraphLayout(state);
    renderToolbar(ui.toolbarEl, state, latestLayout, {
      onMode: mode => { void loadFocus(resolveNodeID(state.focusKey), mode); },
      onBack: () => {
        const prev = previousFocusKey(state);
        if (prev) void loadFocus(resolveNodeID(prev), state.mode);
      },
      onZoom: factor => { state = zoomViewport(state, factor); render(); },
      onReset: () => { state = resetViewport(state); render(); },
    });
    renderKindFilters(
      ui.filtersEl,
      state,
      kind => { state = toggleKindFilter(state, kind); render(); },
      () => { state = resetKindFilters(state); render(); },
    );
    renderStatusBar(ui.statusEl, state, latestLayout);
    canvasView.update(state, latestLayout);
    renderBacklinksPanel(ui.panelHost, state, key => { void loadFocus(resolveNodeID(key), state.mode); });
  };

  const loadFocus = async (focus: NodeID, mode: WebViewMode): Promise<void> => {
    const seq = ++requestSeq;
    state = { ...setViewMode(state, mode), loading: true, error: null };
    render();
    try {
      const [view, backlinks, forward] = await fetchFocusBundle(options, focus, mode);
      if (seq !== requestSeq) return;
      rememberNodes(knownNodes, view, backlinks, forward);
      state = applyLoadedView(state, view, backlinks, forward);
      render();
      if (view.focus) options.onFocusChange?.(view.focus);
    } catch (err) {
      if (seq !== requestSeq) return;
      state = { ...state, loading: false, error: err instanceof Error ? err.message : "Failed to load link web" };
      render();
    }
  };

  void loadFocus(options.initialFocus, state.mode);

  return {
    focus: target => loadFocus(resolveNodeID(target), state.mode),
    setMode: mode => loadFocus(resolveNodeID(state.focusKey || options.initialFocus), mode),
    getState: () => state,
    destroy: () => {
      requestSeq++;
      ui.root.remove();
    },
  };
}

function createExplorerShell(container: HTMLElement): {
  root: HTMLElement;
  toolbarEl: HTMLElement;
  filtersEl: HTMLElement;
  statusEl: HTMLElement;
  canvasHost: HTMLElement;
  panelHost: HTMLElement;
} {
  const root = h("div", { class: "fl-web-explorer" });
  const toolbarEl = h("div", { class: "fl-web-toolbar" });
  const filtersEl = h("div", { class: "fl-web-filters" });
  const statusEl = h("div", { class: "fl-web-status", role: "status" });
  const canvasHost = h("div", { class: "fl-web-canvas-host" });
  const panelHost = h("aside", { class: "fl-backlinks-panel", "aria-label": "Node links and backlinks" });
  root.append(toolbarEl, filtersEl, statusEl, h("div", { class: "fl-web-body" }, canvasHost, panelHost));
  container.replaceChildren(root);
  return { root, toolbarEl, filtersEl, statusEl, canvasHost, panelHost };
}

async function fetchFocusBundle(
  options: LinkWebOptions,
  focus: NodeID,
  mode: WebViewMode,
): Promise<[WebView, LinkRecord[], LinkRecord[]]> {
  const viewPromise = mode === "expanded"
    ? options.dataSource.getExpandedView(focus, options.maxDepth ?? 2)
    : options.dataSource.getDirectView(focus);
  const backlinksPromise = options.dataSource.getBacklinks(focus);
  const forwardPromise = options.dataSource.getForwardLinks?.(focus) ?? Promise.resolve([]);
  return Promise.all([viewPromise, backlinksPromise, forwardPromise]);
}

function rememberNodes(
  known: Map<string, NodeID>,
  view: WebView,
  backlinks: readonly LinkRecord[],
  forward: readonly LinkRecord[],
): void {
  if (view.focus) known.set(nodeKey(view.focus), view.focus);
  for (const n of view.nodes ?? []) {
    known.set(nodeKey(n.id), n.id);
  }
  for (const rec of [...backlinks, ...forward]) {
    known.set(nodeKey(rec.from.id), rec.from.id);
    known.set(nodeKey(rec.to.id), rec.to.id);
  }
}

function renderToolbar(
  host: HTMLElement,
  state: GraphExplorerState,
  layout: GraphLayout,
  actions: {
    onMode(mode: WebViewMode): void;
    onBack(): void;
    onZoom(factor: number): void;
    onReset(): void;
  },
): void {
  const directBtn = h("button", {
    type: "button",
    class: state.mode === "direct" ? "fl-btn is-active" : "fl-btn",
    "aria-pressed": String(state.mode === "direct"),
  }, "Direct");
  directBtn.addEventListener("click", () => actions.onMode("direct"));

  const expandedBtn = h("button", {
    type: "button",
    class: state.mode === "expanded" ? "fl-btn is-active" : "fl-btn",
    "aria-pressed": String(state.mode === "expanded"),
  }, "Expanded");
  expandedBtn.addEventListener("click", () => actions.onMode("expanded"));

  const backBtn = h("button", {
    type: "button",
    class: "fl-btn",
    disabled: previousFocusKey(state) === null,
  }, "Back");
  backBtn.addEventListener("click", () => actions.onBack());

  const zoomOutBtn = h("button", { type: "button", class: "fl-btn", "aria-label": "Zoom out" }, "−");
  zoomOutBtn.addEventListener("click", () => actions.onZoom(0.83));

  const zoomInBtn = h("button", { type: "button", class: "fl-btn", "aria-label": "Zoom in" }, "+");
  zoomInBtn.addEventListener("click", () => actions.onZoom(1.2));

  const resetBtn = h("button", { type: "button", class: "fl-btn" }, "Reset view");
  resetBtn.addEventListener("click", () => actions.onReset());

  const countBadge = h(
    "span",
    { class: "fl-web-meta" },
    `${layout.nodes.length} nodes · ${layout.edges.length} links · ${Math.round(state.viewport.zoom * 100)}%`,
  );

  host.replaceChildren(
    h("div", { class: "fl-btn-group" }, directBtn, expandedBtn, backBtn),
    h("div", { class: "fl-btn-group" }, zoomOutBtn, zoomInBtn, resetBtn, countBadge),
  );
}

function renderKindFilters(
  host: HTMLElement,
  state: GraphExplorerState,
  onToggle: (kind: NodeKind) => void,
  onReset: () => void,
): void {
  const present = new Set<NodeKind>();
  for (const n of state.view.nodes ?? []) {
    present.add(nodeKind(n.id));
  }
  const chips: HTMLElement[] = [];
  for (const kind of present) {
    const active = state.allowedKinds.has(kind);
    const chip = h("button", {
      type: "button",
      class: active ? `fl-kind-chip fl-kind-${kind} is-active` : `fl-kind-chip fl-kind-${kind}`,
      "data-filter-kind": kind,
      "aria-pressed": String(active),
    }, kindLabel(kind));
    chip.addEventListener("click", () => onToggle(kind));
    chips.push(chip);
  }
  if (chips.length > 0 && present.size > state.allowedKinds.size) {
    const resetChip = h("button", { type: "button", class: "fl-kind-chip" }, "Show all");
    resetChip.addEventListener("click", onReset);
    chips.push(resetChip);
  }
  host.replaceChildren(...chips);
}

function renderStatusBar(host: HTMLElement, state: GraphExplorerState, layout: GraphLayout): void {
  if (state.error) {
    host.hidden = false;
    host.className = "fl-web-status is-error";
    host.textContent = state.error;
    return;
  }
  if (state.loading) {
    host.hidden = false;
    host.className = "fl-web-status";
    host.textContent = "Loading link neighborhood…";
    return;
  }
  if (layout.clamped) {
    host.hidden = false;
    host.className = "fl-web-status";
    host.textContent = `Showing ${layout.nodes.length} of ${layout.totalNodes} matching nodes.`;
    return;
  }
  host.hidden = true;
  host.textContent = "";
}
