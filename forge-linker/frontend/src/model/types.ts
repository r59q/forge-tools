/** Supported forge-context entity and concept kinds. */
export type NodeKind =
  | "repository"
  | "branch"
  | "tag"
  | "commit"
  | "folder"
  | "file"
  | "line-range"
  | "symbol"
  | "issue"
  | "change"
  | "pipeline"
  | "evidence"
  | "concept";

/** All supported NodeKind values in canonical display order. */
export const ALL_NODE_KINDS: readonly NodeKind[] = [
  "concept",
  "issue",
  "change",
  "file",
  "symbol",
  "commit",
  "pipeline",
  "evidence",
  "repository",
  "branch",
  "tag",
  "folder",
  "line-range",
];

/** Inclusive one-based line span within a file. */
export interface LineRange {
  start: number;
  end: number;
}

/** Unique identifier for a forge-context node. */
export interface NodeID {
  kind?: NodeKind | string;
  repository?: string;
  path?: string;
  lines?: LineRange;
  concept?: string;
  ref?: string;
  uri?: string;
}

/** Graph node pairing a NodeID with a display label. */
export interface Node {
  id: NodeID;
  label?: string;
}

/** Linkable target stored in a catalog or supplied inline. */
export interface Target {
  id: NodeID;
  title?: string;
  aliases?: string[];
  webUrl?: string;
  connection?: string;
  forge?: string;
  repository?: string;
  checkout?: string;
  source?: string;
  metadata?: Record<string, string>;
  updatedAt?: string;
}

/** Span locating a mention using UTF-8 byte offsets and 1-based lines / 0-based UTF-16 columns. */
export interface Span {
  byteStart?: number;
  byteEnd?: number;
  startLine?: number;
  startColumn?: number;
  endLine?: number;
  endColumn?: number;
}

/** Resolved target identity, canonical URI, destination URL, and metadata. */
export interface ResolvedTarget {
  id: NodeID;
  uri: string;
  destination?: string;
  title?: string;
  webUrl?: string;
  connection?: string;
  forge?: string;
  repository?: string;
  checkout?: string;
  metadata?: Record<string, string>;
}

/** Resolved or ambiguous mention produced by forge-linker. */
export interface Annotation {
  span: Span;
  matchedText: string;
  displayText?: string;
  status: "resolved" | "ambiguous" | string;
  explicit?: boolean;
  inlineCode?: boolean;
  refKind?: string;
  target?: ResolvedTarget;
  candidates?: ResolvedTarget[];
  excerpt?: string;
}

/** Explicit reference that matched no target in scope. */
export interface UnresolvedRef {
  span: Span;
  matchedText: string;
  refKind?: string;
  rawRef: string;
}

/** Scope filtering and tie-breaking options for linking requests. */
export interface LinkScope {
  catalogs?: string[];
  connections?: string[];
  repositories?: string[];
  kinds?: NodeKind[];
  primaryRepository?: string;
  primaryCheckout?: string;
}

/** Request options shared by Link and LinkInline RPCs. */
export interface LinkOptions {
  text: string;
  inputMode?: "markdown" | "plain";
  wrapInlineCode?: boolean;
  scope?: LinkScope;
  occurrencePolicy?: "explicit_all_implicit_first" | "first" | "all";
  outputFormat?: "markdown" | "wikilink" | "html" | "template" | "annotations_only";
  destinationMode?: "canonical" | "web_url" | "template";
  urlTemplates?: Record<string, string>;
  linkTemplate?: string;
  source?: Node;
  writeBack?: boolean;
  allowOnDemandLookup?: boolean;
}

/** Response returned by POST /v1/link and POST /v1/link:inline. */
export interface LinkResponse {
  rendered?: string;
  annotations?: Annotation[];
  unresolvedRefs?: UnresolvedRef[];
  truncated?: boolean;
}

/** Catalog metadata returned by catalog management routes. */
export interface CatalogInfo {
  name: string;
  targets?: number;
  marker?: string;
  updatedAt?: string;
}

/** Per-source sync status inside SyncStatus. */
export interface SourceSyncStatus {
  source: string;
  state: string;
  targets?: number;
  cursor?: string;
  lastSyncedAt?: string;
  lastError?: string;
}

/** Catalog synchronization snapshot. */
export interface SyncStatus {
  catalog: string;
  state: string;
  startedAt?: string;
  completedAt?: string;
  lastError?: string;
  sources?: SourceSyncStatus[];
}

/** Mention occurrence metadata stored on a forge-context link. */
export interface Occurrence {
  byteStart?: number;
  byteEnd?: number;
  startLine?: number;
  startColumn?: number;
  endLine?: number;
  endColumn?: number;
  excerpt?: string;
}

/** Directed forge-context edge between two nodes. */
export interface Link {
  kind: string;
  from: NodeID;
  to: NodeID;
  occurrence?: Occurrence;
}

/** Stored link paired with resolved source and destination nodes. */
export interface LinkRecord {
  link: Link;
  from: Node;
  to: Node;
}

/** Neighborhood graph view returned by directView or expandedView. */
export interface WebView {
  found: boolean;
  focus?: NodeID;
  nodes?: Node[];
  links?: Link[];
  truncated?: boolean;
}

/** Derive a stable canonical string key for a NodeID. */
export function nodeKey(id: NodeID | undefined): string {
  if (!id) return "";
  if (id.uri) return id.uri;
  const kind = id.kind ?? "unknown";
  const parts = [kind, id.repository ?? "", id.path ?? "", id.concept ?? "", id.ref ?? ""];
  if (id.lines && id.lines.start > 0) {
    parts.push(`L${id.lines.start}-${id.lines.end}`);
  }
  return parts.join("|");
}

/** Choose the best short display label for a Node. */
export function nodeLabel(node: Node): string {
  if (node.label && node.label.trim().length > 0) return node.label;
  const id = node.id;
  if (id.concept) return id.concept;
  if (id.ref && id.path) return `${id.path}#${id.ref}`;
  if (id.ref) return id.kind === "issue" ? `#${id.ref}` : id.ref;
  if (id.path) return id.path;
  if (id.repository) return id.repository;
  return id.uri ?? "node";
}

/** Normalize a NodeID's kind to a known display string. */
export function nodeKind(id: NodeID | undefined): NodeKind {
  const raw = id?.kind;
  if (raw && (ALL_NODE_KINDS as readonly string[]).includes(raw)) {
    return raw as NodeKind;
  }
  return "concept";
}
