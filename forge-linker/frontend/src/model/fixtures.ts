import { nodeKey } from "./types.js";
import type { Annotation, Link, LinkRecord, Node, NodeID, ResolvedTarget, UnresolvedRef, WebView } from "./types.js";

/** Self-contained synthetic dataset for standalone preview and browser testing. */
export interface PreviewDataset {
  text: string;
  annotations: Annotation[];
  unresolvedRefs: UnresolvedRef[];
  initialFocus: NodeID;
  nodes: Node[];
  links: Link[];
}

const NODE_CONCEPT: Node = {
  id: { kind: "concept", concept: "heading:auto-linking", uri: "forge://concept/heading:auto-linking" },
  label: "Auto-Linking",
};
const NODE_ISSUE_42: Node = {
  id: { kind: "issue", repository: "gh/r59q/forge-tools", ref: "42", uri: "forge://issue/gh%2Fr59q%2Fforge-tools/42" },
  label: "#42 Forge-linker epic",
};
const NODE_PR_348: Node = {
  id: { kind: "change", repository: "gh/r59q/forge-tools", ref: "348", uri: "forge://change/gh%2Fr59q%2Fforge-tools/348" },
  label: "PR #348 Linker service",
};
const NODE_ENGINE_FILE: Node = {
  id: {
    kind: "file",
    repository: "gh/r59q/forge-tools",
    path: "forge-linker/library/linker/engine.go",
    uri: "forge://file/gh%2Fr59q%2Fforge-tools/forge-linker/library/linker/engine.go",
  },
  label: "linker/engine.go",
};
const NODE_SYMBOL: Node = {
  id: {
    kind: "symbol",
    repository: "gh/r59q/forge-tools",
    path: "forge-linker/library/linker/engine.go",
    ref: "Engine.Link",
    uri: "forge://symbol/gh%2Fr59q%2Fforge-tools/forge-linker/library/linker/engine.go#Engine.Link",
  },
  label: "Engine.Link",
};
const NODE_PIPELINE: Node = {
  id: { kind: "pipeline", repository: "gh/r59q/forge-tools", ref: "901", uri: "forge://pipeline/gh%2Fr59q%2Fforge-tools/901" },
  label: "pipeline #901 CI",
};
const NODE_COMMIT: Node = {
  id: {
    kind: "commit",
    repository: "gh/r59q/forge-tools",
    ref: "010b4ee5c94a41e897887eb9256099d0507ba082",
    uri: "forge://commit/gh%2Fr59q%2Fforge-tools/010b4ee5c94a41e897887eb9256099d0507ba082",
  },
  label: "010b4ee5 adapters merge",
};
const NODE_EVIDENCE: Node = {
  id: {
    kind: "evidence",
    repository: "gh/r59q/forge-tools",
    ref: "010b4ee5c94a41e897887eb9256099d0507ba082/race-tests",
    uri: "forge://evidence/gh%2Fr59q%2Fforge-tools/010b4ee5c94a41e897887eb9256099d0507ba082/race-tests",
  },
  label: "race-tests evidence",
};
const NODE_ISSUE_12_CORE: Node = {
  id: { kind: "issue", repository: "gh/r59q/forge-tools", ref: "12", uri: "forge://issue/gh%2Fr59q%2Fforge-tools/12" },
  label: "#12 Core catalog limits",
};
const NODE_ISSUE_12_UI: Node = {
  id: { kind: "issue", repository: "fj/team/sinterguild", ref: "12", uri: "forge://issue/fj%2Fteam%2Fsinterguild/12" },
  label: "#12 Web theme tokens",
};

const TARGET_ISSUE_42: ResolvedTarget = {
  id: NODE_ISSUE_42.id,
  uri: NODE_ISSUE_42.id.uri!,
  title: "Forge-linker: Forge-wide auto-linking and Obsidian-style link web",
  webUrl: "https://github.com/r59q/forge-tools/issues/42",
  connection: "gh",
  forge: "github",
  repository: "r59q/forge-tools",
  metadata: { state: "open", area: "linker" },
};

const TARGET_SYMBOL: ResolvedTarget = {
  id: NODE_SYMBOL.id,
  uri: NODE_SYMBOL.id.uri!,
  title: "Engine.Link",
  connection: "gh",
  repository: "r59q/forge-tools",
  metadata: { symbolKind: "method", language: "go" },
};

const TARGET_CONCEPT: ResolvedTarget = {
  id: NODE_CONCEPT.id,
  uri: NODE_CONCEPT.id.uri!,
  title: "Auto-Linking",
  metadata: { source: "concepts" },
};

const TARGET_PIPELINE: ResolvedTarget = {
  id: NODE_PIPELINE.id,
  uri: NODE_PIPELINE.id.uri!,
  title: "CI Build & Race Suite",
  webUrl: "https://github.com/r59q/forge-tools/actions/runs/901",
  connection: "gh",
  forge: "github",
  repository: "r59q/forge-tools",
  metadata: { phase: "finished", result: "success" },
};

const TARGET_ISSUE_12_CORE: ResolvedTarget = {
  id: NODE_ISSUE_12_CORE.id,
  uri: NODE_ISSUE_12_CORE.id.uri!,
  title: "Core catalog target limits",
  webUrl: "https://github.com/r59q/forge-tools/issues/12",
  connection: "gh",
  forge: "github",
  repository: "r59q/forge-tools",
  metadata: { state: "open" },
};

const TARGET_ISSUE_12_UI: ResolvedTarget = {
  id: NODE_ISSUE_12_UI.id,
  uri: NODE_ISSUE_12_UI.id.uri!,
  title: "Web theme tokens",
  webUrl: "https://forge.local/team/sinterguild/issues/12",
  connection: "fj",
  forge: "forgejo",
  repository: "team/sinterguild",
  metadata: { state: "open" },
};

/** Create the default synthetic dataset used by the standalone preview and browser tests. */
export function createPreviewDataset(): PreviewDataset {
  const line1 = "Epic #42 tracks Auto-Linking across the forge via `Engine.Link`.";
  const line2 = "Verified by pipeline #901; compare #12 before closing [[UnknownNote]].";
  return {
    text: `${line1}\n${line2}`,
    annotations: createPreviewAnnotations(line1, line2),
    unresolvedRefs: [
      {
        span: { startLine: 2, startColumn: 54, endLine: 2, endColumn: 69 },
        matchedText: "[[UnknownNote]]",
        refKind: "wikilink",
        rawRef: "UnknownNote",
      },
    ],
    initialFocus: NODE_ISSUE_42.id,
    nodes: PREVIEW_NODES,
    links: createPreviewLinks(),
  };
}

const PREVIEW_NODES: Node[] = [
  NODE_CONCEPT,
  NODE_ISSUE_42,
  NODE_PR_348,
  NODE_ENGINE_FILE,
  NODE_SYMBOL,
  NODE_PIPELINE,
  NODE_COMMIT,
  NODE_EVIDENCE,
  NODE_ISSUE_12_CORE,
  NODE_ISSUE_12_UI,
];

function createPreviewAnnotations(line1: string, line2: string): Annotation[] {
  return [
    {
      span: { startLine: 1, startColumn: 5, endLine: 1, endColumn: 8 },
      matchedText: "#42",
      displayText: "#42",
      status: "resolved",
      explicit: true,
      refKind: "issue_or_change",
      target: TARGET_ISSUE_42,
      excerpt: line1,
    },
    {
      span: { startLine: 1, startColumn: 16, endLine: 1, endColumn: 28 },
      matchedText: "Auto-Linking",
      displayText: "Auto-Linking",
      status: "resolved",
      refKind: "phrase",
      target: TARGET_CONCEPT,
      excerpt: line1,
    },
    {
      span: { startLine: 1, startColumn: 50, endLine: 1, endColumn: 63 },
      matchedText: "`Engine.Link`",
      displayText: "Engine.Link",
      status: "resolved",
      inlineCode: true,
      refKind: "phrase",
      target: TARGET_SYMBOL,
      excerpt: line1,
    },
    {
      span: { startLine: 2, startColumn: 12, endLine: 2, endColumn: 25 },
      matchedText: "pipeline #901",
      displayText: "pipeline #901",
      status: "resolved",
      explicit: true,
      refKind: "pipeline",
      target: TARGET_PIPELINE,
      excerpt: line2,
    },
    {
      span: { startLine: 2, startColumn: 35, endLine: 2, endColumn: 38 },
      matchedText: "#12",
      displayText: "#12",
      status: "ambiguous",
      explicit: true,
      refKind: "issue_or_change",
      candidates: [TARGET_ISSUE_12_CORE, TARGET_ISSUE_12_UI],
      excerpt: line2,
    },
  ];
}

function createPreviewLinks(): Link[] {
  return [
    {
      kind: "references",
      from: NODE_ISSUE_42.id,
      to: NODE_CONCEPT.id,
      occurrence: { startLine: 1, excerpt: "Epic #42 tracks Auto-Linking across the forge." },
    },
    {
      kind: "supported_by",
      from: NODE_CONCEPT.id,
      to: NODE_ENGINE_FILE.id,
      occurrence: { startLine: 12, excerpt: "Core scanning and phrase indexing live in linker/engine.go." },
    },
    {
      kind: "references",
      from: NODE_PR_348.id,
      to: NODE_ISSUE_42.id,
      occurrence: { startLine: 3, excerpt: "Implements service API for #42 with SQLite catalogs." },
    },
    {
      kind: "references",
      from: NODE_PR_348.id,
      to: NODE_SYMBOL.id,
      occurrence: { startLine: 8, excerpt: "Exposes `Engine.Link` over gRPC and REST." },
    },
    {
      kind: "references",
      from: NODE_ENGINE_FILE.id,
      to: NODE_SYMBOL.id,
      occurrence: { startLine: 44, excerpt: "func (e *Engine) Link(ctx context.Context, req Request) (Result, error)" },
    },
    {
      kind: "references",
      from: NODE_COMMIT.id,
      to: NODE_PR_348.id,
      occurrence: { startLine: 1, excerpt: "Merge adapters and on-demand lookup after PR #348." },
    },
    {
      kind: "references",
      from: NODE_PIPELINE.id,
      to: NODE_COMMIT.id,
      occurrence: { startLine: 1, excerpt: "CI pipeline #901 verified 010b4ee5 with -race." },
    },
    {
      kind: "references",
      from: NODE_EVIDENCE.id,
      to: NODE_COMMIT.id,
      occurrence: { startLine: 1, excerpt: "Stored race-detector logs for 010b4ee5." },
    },
    {
      kind: "references",
      from: NODE_ISSUE_12_CORE.id,
      to: NODE_ISSUE_42.id,
      occurrence: { startLine: 5, excerpt: "Catalog bounds follow-up linked to epic #42." },
    },
  ];
}

/** Query an in-memory PreviewDataset as a DirectView, ExpandedView, or backlinks store. */
export function createFixtureWebDataSource(dataset: PreviewDataset): {
  getDirectView(focus: NodeID): WebView;
  getExpandedView(focus: NodeID, maxDepth?: number): WebView;
  getBacklinks(node: NodeID): LinkRecord[];
  getForwardLinks(node: NodeID): LinkRecord[];
} {
  const byKey = new Map<string, Node>(dataset.nodes.map(n => [nodeKey(n.id), n]));

  const collectHop = (focus: NodeID, maxDepth: number): WebView => {
    const startKey = nodeKey(focus);
    const startNode = byKey.get(startKey);
    if (!startNode) return { found: false, nodes: [], links: [] };

    const visited = new Map<string, number>([[startKey, 0]]);
    const queue = [startKey];
    for (let i = 0; i < queue.length; i++) {
      const cur = queue[i];
      if (!cur) continue;
      const depth = visited.get(cur) ?? 0;
      if (depth >= maxDepth) continue;
      for (const link of dataset.links) {
        const fk = nodeKey(link.from);
        const tk = nodeKey(link.to);
        const neighbor = otherEndpoint(fk, tk, cur);
        if (neighbor && byKey.has(neighbor) && !visited.has(neighbor)) {
          visited.set(neighbor, depth + 1);
          queue.push(neighbor);
        }
      }
    }

    const nodes = [...visited.keys()].map(k => byKey.get(k)!);
    const links = dataset.links.filter(l => visited.has(nodeKey(l.from)) && visited.has(nodeKey(l.to)));
    return { found: true, focus: startNode.id, nodes, links, truncated: false };
  };

  const toRecords = (links: readonly Link[]): LinkRecord[] =>
    links.map(link => ({
      link,
      from: byKey.get(nodeKey(link.from)) ?? { id: link.from },
      to: byKey.get(nodeKey(link.to)) ?? { id: link.to },
    }));

  return {
    getDirectView: focus => collectHop(focus, 1),
    getExpandedView: (focus, maxDepth = 2) => collectHop(focus, maxDepth),
    getBacklinks: node => {
      const target = nodeKey(node);
      return toRecords(dataset.links.filter(l => nodeKey(l.to) === target));
    },
    getForwardLinks: node => {
      const source = nodeKey(node);
      return toRecords(dataset.links.filter(l => nodeKey(l.from) === source));
    },
  };
}

function otherEndpoint(fromKey: string, toKey: string, current: string): string {
  if (fromKey === current) return toKey;
  if (toKey === current) return fromKey;
  return "";
}
