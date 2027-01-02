export {
  ALL_NODE_KINDS,
  nodeKey,
  nodeKind,
  nodeLabel,
} from "./model/types.js";
export type {
  Annotation,
  CatalogInfo,
  LineRange,
  Link,
  LinkOptions,
  LinkRecord,
  LinkResponse,
  LinkScope,
  Node,
  NodeID,
  NodeKind,
  Occurrence,
  ResolvedTarget,
  SourceSyncStatus,
  Span,
  SyncStatus,
  Target,
  UnresolvedRef,
  WebView,
} from "./model/types.js";

export { annotationKey, projectAnnotations } from "./model/segments.js";
export type { AnnotationSegment, PlainTextSegment, ProjectedSegment } from "./model/segments.js";

export { DisambiguationStore } from "./model/disambiguation.js";
export type { DisambiguationListener, DisambiguationSnapshot, ResolveCallback } from "./model/disambiguation.js";

export {
  applyLoadedView,
  computeGraphLayout,
  createGraphState,
  DEFAULT_MAX_GRAPH_NODES,
  MAX_GRAPH_ZOOM,
  MIN_GRAPH_ZOOM,
  panViewport,
  previousFocusKey,
  resetKindFilters,
  resetViewport,
  selectNodeKey,
  setViewMode,
  stepSelectedNode,
  toggleKindFilter,
  zoomViewport,
} from "./model/graph.js";
export type {
  GraphExplorerState,
  GraphLayout,
  GraphViewport,
  PositionedEdge,
  PositionedNode,
  WebViewMode,
} from "./model/graph.js";

export { LinkerAPIError, LinkerClient } from "./model/client.js";
export type {
  DirectViewOptions,
  ExpandedViewOptions,
  LinkerClientConfig,
  LinkQueryOptions,
  ListTargetsFilter,
} from "./model/client.js";

export { createFixtureWebDataSource, createPreviewDataset } from "./model/fixtures.js";
export type { PreviewDataset } from "./model/fixtures.js";

export { mountLinkedText } from "./view/linked-text.js";
export type { LinkedTextController, LinkedTextOptions } from "./view/linked-text.js";

export { clientToWebDataSource, mountLinkWeb } from "./view/web-explorer.js";
export type { LinkWebController, LinkWebOptions, WebDataSource } from "./view/web-explorer.js";
