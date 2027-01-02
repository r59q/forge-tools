import { nodeKey, nodeKind, nodeLabel } from "../model/types.js";
import type { GraphExplorerState } from "../model/graph.js";
import type { LinkRecord, Node } from "../model/types.js";
import { h, kindLabel } from "./dom.js";

/** Render the synced backlinks and focus summary panel beside the link web. */
export function renderBacklinksPanel(
  host: HTMLElement,
  state: GraphExplorerState,
  onFocusNode: (key: string) => void,
): void {
  const focusNode = findFocusNode(state);
  const summary = buildFocusSummary(focusNode, state);
  const backlinksSection = buildLinkListSection("Backlinks", state.backlinks, "from", onFocusNode);
  const outgoingSection = buildLinkListSection("Outgoing links", state.forwardLinks, "to", onFocusNode);
  host.replaceChildren(summary, backlinksSection, outgoingSection);
}

function findFocusNode(state: GraphExplorerState): Node | undefined {
  for (const node of state.view.nodes ?? []) {
    if (nodeKey(node.id) === state.focusKey) return node;
  }
  return state.view.focus ? { id: state.view.focus } : undefined;
}

function buildFocusSummary(focusNode: Node | undefined, state: GraphExplorerState): HTMLElement {
  if (!focusNode) {
    return h("section", { class: "fl-panel-section fl-focus-summary" }, h("p", { class: "fl-empty" }, "Select a node to inspect links."));
  }
  const kind = nodeKind(focusNode.id);
  return h(
    "section",
    { class: "fl-panel-section fl-focus-summary" },
    h(
      "div",
      { class: "fl-summary-head" },
      h("span", { class: `fl-kind-badge fl-kind-${kind}` }, kindLabel(kind)),
      h("span", { class: "fl-summary-counts" }, `${state.backlinks.length} backlinks · ${state.forwardLinks.length} outgoing`),
    ),
    h("h3", { class: "fl-summary-title" }, nodeLabel(focusNode)),
    h("div", { class: "fl-summary-uri" }, nodeKey(focusNode.id)),
  );
}

function buildLinkListSection(
  heading: string,
  records: readonly LinkRecord[],
  endpoint: "from" | "to",
  onFocusNode: (key: string) => void,
): HTMLElement {
  const title = h(
    "h4",
    { class: "fl-section-heading" },
    heading,
    h("span", { class: "fl-count-badge" }, String(records.length)),
  );

  if (records.length === 0) {
    return h(
      "section",
      { class: "fl-panel-section", "data-section": endpoint === "from" ? "backlinks" : "outgoing" },
      title,
      h("p", { class: "fl-empty" }, endpoint === "from" ? "No incoming references." : "No outgoing links."),
    );
  }

  const items = records.map(rec => buildLinkRecordCard(rec, endpoint, onFocusNode));
  return h(
    "section",
    { class: "fl-panel-section", "data-section": endpoint === "from" ? "backlinks" : "outgoing" },
    title,
    h("ul", { class: "fl-backlink-list" }, ...items),
  );
}

function buildLinkRecordCard(
  rec: LinkRecord,
  endpoint: "from" | "to",
  onFocusNode: (key: string) => void,
): HTMLElement {
  const peer = endpoint === "from" ? rec.from : rec.to;
  const peerKey = nodeKey(peer.id);
  const peerKind = nodeKind(peer.id);
  const line = rec.link.occurrence?.startLine;
  const excerpt = rec.link.occurrence?.excerpt;

  const jumpBtn = h(
    "button",
    {
      type: "button",
      class: "fl-backlink-target",
      "data-node-key": peerKey,
    },
    h("span", { class: `fl-kind-badge fl-kind-${peerKind}` }, kindLabel(peerKind)),
    h("span", { class: "fl-backlink-label" }, nodeLabel(peer)),
  );
  jumpBtn.addEventListener("click", () => onFocusNode(peerKey));

  const meta = h(
    "div",
    { class: "fl-backlink-meta" },
    h("span", { class: "fl-link-kind" }, rec.link.kind),
    line && line > 0 ? h("span", { class: "fl-link-line" }, `L${line}`) : null,
  );

  return h(
    "li",
    { class: "fl-backlink-item" },
    h("div", { class: "fl-backlink-row" }, jumpBtn, meta),
    excerpt ? h("blockquote", { class: "fl-backlink-excerpt" }, excerpt) : null,
  );
}
