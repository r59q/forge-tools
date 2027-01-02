import { ALL_NODE_KINDS, nodeKey, nodeKind, nodeLabel } from "./types.js";
import type { Link, LinkRecord, Node, NodeKind, WebView } from "./types.js";

/** Graph neighborhood view mode. */
export type WebViewMode = "direct" | "expanded";

/** Viewport pan and zoom transform in SVG canvas coordinates. */
export interface GraphViewport {
  panX: number;
  panY: number;
  zoom: number;
}

/** Positioned node computed by layoutGraph. */
export interface PositionedNode {
  key: string;
  node: Node;
  kind: NodeKind;
  label: string;
  x: number;
  y: number;
  ring: number;
  degree: number;
  isFocus: boolean;
}

/** Positioned edge referencing source and target keys present in the clamped graph. */
export interface PositionedEdge {
  id: string;
  kind: string;
  fromKey: string;
  toKey: string;
  excerpt?: string;
}

/** Computed graph projection ready for rendering. */
export interface GraphLayout {
  nodes: PositionedNode[];
  edges: PositionedEdge[];
  totalNodes: number;
  clamped: boolean;
}

/** Pure state for the Obsidian-style link web and backlinks explorer. */
export interface GraphExplorerState {
  mode: WebViewMode;
  focusKey: string;
  selectedKey: string;
  maxNodes: number;
  allowedKinds: ReadonlySet<NodeKind>;
  viewport: GraphViewport;
  view: WebView;
  backlinks: readonly LinkRecord[];
  forwardLinks: readonly LinkRecord[];
  history: readonly string[];
  loading: boolean;
  error: string | null;
}

/** Default pan/zoom and node bounds for the web explorer. */
export const DEFAULT_MAX_GRAPH_NODES = 40;
export const MIN_GRAPH_ZOOM = 0.35;
export const MAX_GRAPH_ZOOM = 2.5;

/** Create an initial GraphExplorerState from an optional WebView and backlinks. */
export function createGraphState(options?: {
  mode?: WebViewMode;
  maxNodes?: number;
  view?: WebView;
  backlinks?: readonly LinkRecord[];
  forwardLinks?: readonly LinkRecord[];
}): GraphExplorerState {
  const view = options?.view ?? { found: false, nodes: [], links: [] };
  const focusKey = nodeKey(view.focus);
  return {
    mode: options?.mode ?? "direct",
    focusKey,
    selectedKey: focusKey,
    maxNodes: Math.max(2, options?.maxNodes ?? DEFAULT_MAX_GRAPH_NODES),
    allowedKinds: new Set<NodeKind>(ALL_NODE_KINDS),
    viewport: { panX: 0, panY: 0, zoom: 1 },
    view,
    backlinks: options?.backlinks ?? [],
    forwardLinks: options?.forwardLinks ?? [],
    history: focusKey ? [focusKey] : [],
    loading: false,
    error: null,
  };
}

/** Apply a loaded WebView + backlinks/forwardLinks snapshot, pushing focus to history. */
export function applyLoadedView(
  state: GraphExplorerState,
  view: WebView,
  backlinks: readonly LinkRecord[],
  forwardLinks: readonly LinkRecord[] = [],
): GraphExplorerState {
  const focusKey = nodeKey(view.focus);
  const history = focusKey && state.history[state.history.length - 1] !== focusKey
    ? [...state.history.slice(-31), focusKey]
    : state.history;
  return {
    ...state,
    focusKey,
    selectedKey: focusKey || state.selectedKey,
    view,
    backlinks,
    forwardLinks,
    history,
    loading: false,
    error: null,
  };
}

/** Return the previous focus key from navigation history, if any. */
export function previousFocusKey(state: GraphExplorerState): string | null {
  if (state.history.length < 2) return null;
  return state.history[state.history.length - 2] ?? null;
}

/** Switch between direct and expanded neighborhood modes. */
export function setViewMode(state: GraphExplorerState, mode: WebViewMode): GraphExplorerState {
  if (state.mode === mode) return state;
  return { ...state, mode };
}

/** Toggle one NodeKind in the visibility filter (the focused node always stays visible). */
export function toggleKindFilter(state: GraphExplorerState, kind: NodeKind): GraphExplorerState {
  const next = new Set(state.allowedKinds);
  if (next.has(kind)) {
    next.delete(kind);
  } else {
    next.add(kind);
  }
  return { ...state, allowedKinds: next };
}

/** Reset kind filters to include every NodeKind. */
export function resetKindFilters(state: GraphExplorerState): GraphExplorerState {
  return { ...state, allowedKinds: new Set<NodeKind>(ALL_NODE_KINDS) };
}

/** Select a node key without changing focus. */
export function selectNodeKey(state: GraphExplorerState, key: string): GraphExplorerState {
  return { ...state, selectedKey: key };
}

/** Pan the viewport by delta pixels. */
export function panViewport(state: GraphExplorerState, dx: number, dy: number): GraphExplorerState {
  return {
    ...state,
    viewport: {
      ...state.viewport,
      panX: state.viewport.panX + dx,
      panY: state.viewport.panY + dy,
    },
  };
}

/** Zoom the viewport multiplicatively within [MIN_GRAPH_ZOOM, MAX_GRAPH_ZOOM]. */
export function zoomViewport(state: GraphExplorerState, factor: number): GraphExplorerState {
  const raw = state.viewport.zoom * factor;
  const clampedZoom = Math.max(MIN_GRAPH_ZOOM, Math.min(MAX_GRAPH_ZOOM, Math.round(raw * 100) / 100));
  return {
    ...state,
    viewport: { ...state.viewport, zoom: clampedZoom },
  };
}

/** Reset pan and zoom to center origin. */
export function resetViewport(state: GraphExplorerState): GraphExplorerState {
  return { ...state, viewport: { panX: 0, panY: 0, zoom: 1 } };
}

/**
 * Filter, clamp to maxNodes, and compute deterministic radial ring coordinates
 * around the focused node. Focus is always retained at (0, 0).
 */
export function computeGraphLayout(state: GraphExplorerState): GraphLayout {
  const rawNodes = state.view.nodes ?? [];
  const rawLinks = state.view.links ?? [];
  const nodeMap = new Map<string, Node>();
  for (const node of rawNodes) {
    const k = nodeKey(node.id);
    if (k && !nodeMap.has(k)) nodeMap.set(k, node);
  }

  const eligible: Node[] = [];
  for (const [k, node] of nodeMap) {
    if (k === state.focusKey || state.allowedKinds.has(nodeKind(node.id))) {
      eligible.push(node);
    }
  }

  const { depth, degree } = computeGraphMetrics(eligible, rawLinks, state.focusKey);
  eligible.sort((a, b) => compareNodes(a, b, state.focusKey, depth, degree));

  const clamped = Boolean(state.view.truncated) || eligible.length > state.maxNodes;
  const kept = eligible.slice(0, state.maxNodes);
  const keptSet = new Set(kept.map(n => nodeKey(n.id)));

  const positioned = placeNodesInRings(kept, state.focusKey, depth, degree);
  const edges = filterEdges(rawLinks, keptSet);
  return { nodes: positioned, edges, totalNodes: eligible.length, clamped };
}

/** Step keyboard selection forward (+1) or backward (-1) across visible nodes. */
export function stepSelectedNode(layout: GraphLayout, currentKey: string, delta: number): string {
  if (layout.nodes.length === 0) return currentKey;
  const idx = layout.nodes.findIndex(n => n.key === currentKey);
  const start = idx >= 0 ? idx : 0;
  const next = (start + delta + layout.nodes.length) % layout.nodes.length;
  return layout.nodes[next]?.key ?? currentKey;
}

function computeGraphMetrics(
  nodes: readonly Node[],
  links: readonly Link[],
  focusKey: string,
): { depth: Map<string, number>; degree: Map<string, number> } {
  const { adj, degree } = buildAdjacencyAndDegree(nodes, links);
  const depth = computeFocusDepths(adj, focusKey);
  return { depth, degree };
}

function buildAdjacencyAndDegree(
  nodes: readonly Node[],
  links: readonly Link[],
): { adj: Map<string, string[]>; degree: Map<string, number> } {
  const adj = new Map<string, string[]>();
  const degree = new Map<string, number>();
  for (const n of nodes) {
    const k = nodeKey(n.id);
    adj.set(k, []);
    degree.set(k, 0);
  }
  for (const link of links) {
    const from = nodeKey(link.from);
    const to = nodeKey(link.to);
    if (!adj.has(from) || !adj.has(to)) continue;
    adj.get(from)?.push(to);
    adj.get(to)?.push(from);
    degree.set(from, (degree.get(from) ?? 0) + 1);
    degree.set(to, (degree.get(to) ?? 0) + 1);
  }
  return { adj, degree };
}

function computeFocusDepths(adj: ReadonlyMap<string, readonly string[]>, focusKey: string): Map<string, number> {
  const depth = new Map<string, number>();
  if (!focusKey || !adj.has(focusKey)) return depth;
  depth.set(focusKey, 0);
  const queue = [focusKey];
  for (let qi = 0; qi < queue.length; qi++) {
    const cur = queue[qi];
    if (!cur) continue;
    const nextDepth = (depth.get(cur) ?? 0) + 1;
    for (const next of adj.get(cur) ?? []) {
      if (!depth.has(next)) {
        depth.set(next, nextDepth);
        queue.push(next);
      }
    }
  }
  return depth;
}

function compareNodes(
  a: Node,
  b: Node,
  focusKey: string,
  depth: ReadonlyMap<string, number>,
  degree: ReadonlyMap<string, number>,
): number {
  const ka = nodeKey(a.id);
  const kb = nodeKey(b.id);
  if (ka === focusKey) return -1;
  if (kb === focusKey) return 1;
  const da = depth.get(ka) ?? 99;
  const db = depth.get(kb) ?? 99;
  if (da !== db) return da - db;
  const dega = degree.get(ka) ?? 0;
  const degb = degree.get(kb) ?? 0;
  if (dega !== degb) return degb - dega;
  return ka.localeCompare(kb);
}

function placeNodesInRings(
  nodes: readonly Node[],
  focusKey: string,
  depth: ReadonlyMap<string, number>,
  degree: ReadonlyMap<string, number>,
): PositionedNode[] {
  const rings = new Map<number, Node[]>();
  for (const node of nodes) {
    const k = nodeKey(node.id);
    const ring = k === focusKey ? 0 : Math.min(3, Math.max(1, depth.get(k) ?? 2));
    const bucket = rings.get(ring);
    if (bucket) {
      bucket.push(node);
    } else {
      rings.set(ring, [node]);
    }
  }

  const out: PositionedNode[] = [];
  for (const [ring, bucket] of [...rings.entries()].sort((a, b) => a[0] - b[0])) {
    const radius = ring === 0 ? 0 : 125 + (ring - 1) * 95;
    for (let i = 0; i < bucket.length; i++) {
      const node = bucket[i];
      if (!node) continue;
      const k = nodeKey(node.id);
      const angle = (2 * Math.PI * i) / Math.max(1, bucket.length) - Math.PI / 2;
      const x = ring === 0 ? 0 : Math.round(radius * Math.cos(angle)) || 0;
      const y = ring === 0 ? 0 : Math.round(radius * Math.sin(angle)) || 0;
      out.push({
        key: k,
        node,
        kind: nodeKind(node.id),
        label: nodeLabel(node),
        x,
        y,
        ring,
        degree: degree.get(k) ?? 0,
        isFocus: k === focusKey,
      });
    }
  }
  return out;
}

function filterEdges(links: readonly Link[], keptKeys: ReadonlySet<string>): PositionedEdge[] {
  const seen = new Set<string>();
  const out: PositionedEdge[] = [];
  for (const link of links) {
    const fromKey = nodeKey(link.from);
    const toKey = nodeKey(link.to);
    if (!keptKeys.has(fromKey) || !keptKeys.has(toKey) || fromKey === toKey) continue;
    const id = `${fromKey}->${toKey}:${link.kind}`;
    if (seen.has(id)) continue;
    seen.add(id);
    out.push({ id, kind: link.kind, fromKey, toKey, excerpt: link.occurrence?.excerpt });
  }
  return out;
}
