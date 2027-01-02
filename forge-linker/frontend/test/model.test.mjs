import assert from "node:assert/strict";
import { test } from "node:test";
import {
  annotationKey,
  applyLoadedView,
  computeGraphLayout,
  createFixtureWebDataSource,
  createGraphState,
  createPreviewDataset,
  DisambiguationStore,
  LinkerAPIError,
  LinkerClient,
  MAX_GRAPH_ZOOM,
  MIN_GRAPH_ZOOM,
  nodeKind,
  panViewport,
  previousFocusKey,
  projectAnnotations,
  resetKindFilters,
  resetViewport,
  setViewMode,
  stepSelectedNode,
  toggleKindFilter,
  zoomViewport,
} from "../dist/src/index.js";
import { kindLabel } from "../dist/src/view/dom.js";

test("projectAnnotations handles UTF-16 surrogate pairs, byte-offset fallback, and overlapping spans", () => {
  // Multi-byte emoji "🚀" takes 2 UTF-16 code units and 4 UTF-8 bytes.
  const text = "Ship 🚀 #42 and résumé #99!";
  const ann1 = {
    span: { startLine: 1, startColumn: 8, endLine: 1, endColumn: 11 },
    matchedText: "#42",
    displayText: "#42",
    status: "resolved",
    target: { id: { kind: "issue", ref: "42" }, uri: "forge://issue/r/42", title: "Issue 42" },
  };
  // Overlapping annotation inside #42 must be skipped cleanly without duplicating text.
  const overlap = {
    span: { startLine: 1, startColumn: 9, endLine: 1, endColumn: 11 },
    matchedText: "42",
    status: "resolved",
    target: { id: { kind: "issue", ref: "42" }, uri: "forge://issue/r/42" },
  };
  // Byte-offset-only span for "#99": "Ship " (5) + "🚀" (4) + " #42 and r" (10) + "é" (2) + "sum" (3) + "é" (2) + " " (1) = 27
  const byteStart = Buffer.byteLength(text.slice(0, text.indexOf("#99")), "utf8");
  const byteEnd = byteStart + 3;
  const ann2 = {
    span: { byteStart, byteEnd },
    matchedText: "#99",
    status: "ambiguous",
    candidates: [
      { id: { kind: "issue", ref: "99" }, uri: "forge://issue/a/99", title: "Repo A #99" },
      { id: { kind: "issue", ref: "99" }, uri: "forge://issue/b/99", title: "Repo B #99" },
    ],
  };

  // Pass annotations intentionally out of order.
  const segs = projectAnnotations(text, [ann2, overlap, ann1]);
  assert.equal(segs.map(s => s.text).join(""), text);

  const mentions = segs.filter(s => s.kind === "annotation");
  assert.equal(mentions.length, 2);
  assert.equal(mentions[0].text, "#42");
  assert.equal(mentions[0].effectiveTarget?.uri, "forge://issue/r/42");
  assert.equal(mentions[1].text, "#99");
  assert.equal(mentions[1].effectiveTarget, undefined);

  // Applying a user selection resolves the ambiguous segment.
  const userSelections = new Map([[annotationKey(ann2), ann2.candidates[1]]]);
  const resolvedSegs = projectAnnotations(text, [ann2, ann1], userSelections);
  const resolvedMentions = resolvedSegs.filter(s => s.kind === "annotation");
  assert.equal(resolvedMentions[1].effectiveTarget?.uri, "forge://issue/b/99");
  assert.equal(resolvedMentions[1].resolvedByUser, true);
});

test("DisambiguationStore tracks popovers, hover previews, selections, and host callbacks", () => {
  const callbacks = [];
  const store = new DisambiguationStore({
    onResolve: (ann, target) => callbacks.push({ matched: ann.matchedText, uri: target.uri }),
  });

  const snapshots = [];
  const unsubscribe = store.subscribe(snap => snapshots.push(snap));

  const ann = {
    span: { startLine: 1, startColumn: 0, endLine: 1, endColumn: 3 },
    matchedText: "#12",
    status: "ambiguous",
    candidates: [
      { id: { kind: "issue", ref: "12" }, uri: "forge://issue/a/12", title: "A" },
      { id: { kind: "issue", ref: "12" }, uri: "forge://issue/b/12", title: "B" },
    ],
  };
  const key = annotationKey(ann);

  store.setHovered(key);
  assert.equal(store.snapshot().hoveredKey, key);

  store.togglePopover(key);
  assert.equal(store.snapshot().activePopoverKey, key);
  assert.equal(store.snapshot().hoveredKey, null);

  store.selectCandidate(ann, ann.candidates[1]);
  assert.equal(store.snapshot().activePopoverKey, null);
  assert.equal(store.snapshot().selections.get(key)?.uri, "forge://issue/b/12");
  assert.deepEqual(callbacks, [{ matched: "#12", uri: "forge://issue/b/12" }]);

  store.clearSelection(key);
  assert.equal(store.snapshot().selections.has(key), false);
  unsubscribe();
  assert.ok(snapshots.length >= 4);
});

test("GraphExplorerState clamps large graphs, filters by NodeKind, pans/zooms, and steps keyboard selection", () => {
  const focus = { kind: "concept", concept: "hub", uri: "forge://concept/hub" };
  const nodes = [{ id: focus, label: "Hub" }];
  const links = [];
  for (let i = 1; i <= 15; i++) {
    const kind = i % 2 === 0 ? "issue" : "file";
    const id = { kind, repository: "r", ref: kind === "issue" ? String(i) : undefined, path: kind === "file" ? `f${i}.go` : undefined, uri: `forge://${kind}/r/${i}` };
    nodes.push({ id, label: `Node ${i}` });
    links.push({ kind: "references", from: id, to: focus });
  }

  let state = createGraphState({
    maxNodes: 6,
    view: { found: true, focus, nodes, links },
  });
  let layout = computeGraphLayout(state);
  assert.equal(layout.clamped, true);
  assert.equal(layout.totalNodes, 16);
  assert.equal(layout.nodes.length, 6);
  assert.equal(layout.nodes[0].isFocus, true);
  assert.equal(layout.nodes[0].x, 0);
  assert.equal(layout.nodes[0].y, 0);

  // Filter out "file" nodes; focused "concept" node stays visible even if concept is toggled off.
  state = toggleKindFilter(state, "file");
  layout = computeGraphLayout(state);
  assert.equal(layout.nodes.every(n => n.isFocus || n.kind !== "file"), true);
  state = toggleKindFilter(state, "concept");
  layout = computeGraphLayout(state);
  assert.equal(layout.nodes.some(n => n.isFocus), true);
  state = resetKindFilters(state);

  // Pan and zoom clamping.
  state = panViewport(state, 30, -15);
  assert.deepEqual({ x: state.viewport.panX, y: state.viewport.panY }, { x: 30, y: -15 });
  state = zoomViewport(state, 100);
  assert.equal(state.viewport.zoom, MAX_GRAPH_ZOOM);
  state = zoomViewport(state, 0.001);
  assert.equal(state.viewport.zoom, MIN_GRAPH_ZOOM);
  state = resetViewport(state);
  assert.deepEqual(state.viewport, { panX: 0, panY: 0, zoom: 1 });

  // Focus transition records history and mode switching works.
  state = setViewMode(state, "expanded");
  assert.equal(state.mode, "expanded");
  const nextFocus = nodes[1].id;
  state = applyLoadedView(state, { found: true, focus: nextFocus, nodes: nodes.slice(0, 3), links: links.slice(0, 2) }, []);
  assert.equal(previousFocusKey(state), focus.uri);

  // Keyboard stepping cycles cleanly across visible nodes.
  const curLayout = computeGraphLayout(state);
  const first = curLayout.nodes[0].key;
  const second = stepSelectedNode(curLayout, first, 1);
  assert.notEqual(second, first);
  assert.equal(stepSelectedNode(curLayout, second, -1), first);
});

test("PreviewDataset spans align verbatim and fixture data source computes direct vs expanded hops", () => {
  const ds = createPreviewDataset();
  const segs = projectAnnotations(ds.text, ds.annotations);
  assert.equal(segs.map(s => s.text).join(""), ds.text);
  for (const seg of segs) {
    if (seg.kind === "annotation") {
      assert.equal(seg.text, seg.annotation.matchedText);
    }
  }

  const src = createFixtureWebDataSource(ds);
  const direct = src.getDirectView(ds.initialFocus);
  const expanded = src.getExpandedView(ds.initialFocus, 2);
  assert.equal(direct.found, true);
  assert.ok((expanded.nodes?.length ?? 0) > (direct.nodes?.length ?? 0));
  assert.ok(src.getBacklinks(ds.initialFocus).length >= 2);
});

test("LinkerClient calls REST routes with auth header and maps HTTP errors", async () => {
  const seen = [];
  const mockFetch = async (url, init) => {
    seen.push({ url: String(url), method: init?.method, headers: init?.headers, body: init?.body });
    if (String(url).endsWith("/v1/catalogs/missing")) {
      return new Response(JSON.stringify({ message: "catalog not found" }), { status: 404 });
    }
    if (String(url).includes("/targets?")) {
      return new Response(JSON.stringify({ targets: [{ id: { kind: "issue", ref: "1" }, title: "One" }] }), { status: 200 });
    }
    if (String(url).endsWith("/v1/web:backlinks")) {
      return new Response(JSON.stringify({ links: [{ link: { kind: "references", from: { uri: "forge://a" }, to: { uri: "forge://b" } }, from: { id: { uri: "forge://a" } }, to: { id: { uri: "forge://b" } } }] }), { status: 200 });
    }
    return new Response(JSON.stringify({ rendered: "[#42](forge://issue/r/42)", annotations: [] }), { status: 200 });
  };

  const client = new LinkerClient({ baseUrl: "http://127.0.0.1:8101/", token: "tok-123", fetchImpl: mockFetch });
  const linkRes = await client.link({ text: "See #42", scope: { catalogs: ["main"] } });
  assert.equal(linkRes.rendered, "[#42](forge://issue/r/42)");
  assert.equal(seen[0].headers.Authorization, "Bearer tok-123");

  const targets = await client.listTargets("main", { kind: "issue", repository: "org/app" });
  assert.equal(targets.length, 1);
  assert.match(seen[1].url, /kind=issue&repository=org%2Fapp/);

  const backlinks = await client.getBacklinks({ node: { uri: "forge://b" } });
  assert.equal(backlinks.length, 1);

  await assert.rejects(
    () => client.getCatalog("missing"),
    err => err instanceof LinkerAPIError && err.status === 404 && err.message === "catalog not found",
  );
});

test("nodeKind and kindLabel recognize canonical hyphenated line-range kind", () => {
  assert.equal(
    nodeKind({ kind: "line-range", repository: "r", path: "README.md", lines: { start: 1, end: 1 } }),
    "line-range",
  );
  assert.equal(kindLabel("line-range"), "Lines");
});
