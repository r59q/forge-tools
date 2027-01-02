import { DisambiguationStore } from "../model/disambiguation.js";
import type { DisambiguationSnapshot, ResolveCallback } from "../model/disambiguation.js";
import { projectAnnotations } from "../model/segments.js";
import type { AnnotationSegment, ProjectedSegment } from "../model/segments.js";
import { nodeKind } from "../model/types.js";
import type { Annotation, ResolvedTarget, UnresolvedRef } from "../model/types.js";
import { h, kindLabel, safeHref } from "./dom.js";

/** Options for mountLinkedText. */
export interface LinkedTextOptions {
  text: string;
  annotations: readonly Annotation[];
  unresolvedRefs?: readonly UnresolvedRef[];
  store?: DisambiguationStore;
  onSelectTarget?: (target: ResolvedTarget, annotation: Annotation) => void;
  onResolve?: ResolveCallback;
}

/** Handle returned by mountLinkedText for updating content or tearing down listeners. */
export interface LinkedTextController {
  update(next: Pick<LinkedTextOptions, "text" | "annotations" | "unresolvedRefs">): void;
  getStore(): DisambiguationStore;
  destroy(): void;
}

/**
 * Mount the embeddable linked-text renderer with hover preview cards and
 * click-to-resolve disambiguation popovers.
 */
export function mountLinkedText(container: HTMLElement, options: LinkedTextOptions): LinkedTextController {
  const store = options.store ?? new DisambiguationStore({ onResolve: options.onResolve });
  let currentText = options.text;
  let currentAnnotations = options.annotations;
  let currentUnresolved = options.unresolvedRefs ?? [];

  const root = h("div", { class: "fl-linked-text" });
  const contentEl = h("div", { class: "fl-linked-content" });
  const overlayEl = h("div", { class: "fl-overlay-slot" });
  const footerEl = h("div", { class: "fl-unresolved-bar" });
  root.append(contentEl, overlayEl, footerEl);
  container.replaceChildren(root);

  const onKeyDown = (ev: KeyboardEvent): void => {
    if (ev.key === "Escape") {
      store.closePopover();
      store.setHovered(null);
    }
  };
  const onDocClick = (ev: MouseEvent): void => {
    const target = ev.target as Node | null;
    if (target && !root.contains(target)) {
      store.closePopover();
    }
  };
  document.addEventListener("keydown", onKeyDown);
  document.addEventListener("click", onDocClick);

  let latestSegments: ProjectedSegment[] = [];
  let lastContentKey = "";

  const renderContent = (snap: DisambiguationSnapshot, forceContent = false): void => {
    const nextKey = `${snap.activePopoverKey ?? ""}|${selectionSignature(snap.selections)}`;
    if (forceContent || nextKey !== lastContentKey) {
      lastContentKey = nextKey;
      latestSegments = projectAnnotations(currentText, currentAnnotations, snap.selections);
      renderProjectedContent(contentEl, latestSegments, snap, store, options.onSelectTarget);
      renderUnresolvedFooter(footerEl, currentUnresolved);
    }
    renderOverlaySlot(overlayEl, latestSegments, snap, store);
  };

  const unsubscribe = store.subscribe(snap => renderContent(snap, false));
  renderContent(store.snapshot(), true);

  return {
    update(next) {
      currentText = next.text;
      currentAnnotations = next.annotations;
      currentUnresolved = next.unresolvedRefs ?? [];
      renderContent(store.snapshot(), true);
    },
    getStore: () => store,
    destroy() {
      unsubscribe();
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("click", onDocClick);
      root.remove();
    },
  };
}

function renderProjectedContent(
  contentEl: HTMLElement,
  segments: readonly ProjectedSegment[],
  snap: DisambiguationSnapshot,
  store: DisambiguationStore,
  onSelectTarget?: (target: ResolvedTarget, annotation: Annotation) => void,
): void {
  const frag = document.createDocumentFragment();
  for (const seg of segments) {
    if (seg.kind === "text") {
      frag.append(document.createTextNode(seg.text));
      continue;
    }
    frag.append(buildMentionControl(seg, snap, store, onSelectTarget));
  }
  contentEl.replaceChildren(frag);
}

function renderOverlaySlot(
  overlayEl: HTMLElement,
  segments: readonly ProjectedSegment[],
  snap: DisambiguationSnapshot,
  store: DisambiguationStore,
): void {
  overlayEl.replaceChildren();
  if (snap.activePopoverKey) {
    const seg = findAnnotationSegment(segments, snap.activePopoverKey);
    if (seg) {
      overlayEl.append(buildDisambiguationPopover(seg, store));
      return;
    }
  }
  if (snap.hoveredKey) {
    const seg = findAnnotationSegment(segments, snap.hoveredKey);
    if (seg?.effectiveTarget) {
      overlayEl.append(buildPreviewCard(seg.effectiveTarget, seg.annotation));
    }
  }
}

function buildMentionControl(
  seg: AnnotationSegment,
  snap: DisambiguationSnapshot,
  store: DisambiguationStore,
  onSelectTarget?: (target: ResolvedTarget, annotation: Annotation) => void,
): HTMLElement {
  const isResolved = seg.effectiveTarget !== undefined;
  const kind = isResolved ? nodeKind(seg.effectiveTarget?.id) : "ambiguous";
  const labelNode: Node | string = seg.annotation.inlineCode
    ? h("code", { class: "fl-mention-code" }, seg.displayText)
    : seg.displayText;

  const btn = h(
    "button",
    {
      type: "button",
      class: isResolved ? `fl-mention fl-mention-resolved fl-kind-${kind}` : "fl-mention fl-mention-ambiguous",
      "data-annotation-key": seg.key,
      "data-status": isResolved ? "resolved" : "ambiguous",
      "data-uri": seg.effectiveTarget?.uri,
      "aria-expanded": !isResolved ? String(snap.activePopoverKey === seg.key) : undefined,
      "aria-haspopup": !isResolved ? "dialog" : undefined,
    },
    labelNode,
    !isResolved ? h("span", { class: "fl-ambiguous-badge", "aria-hidden": "true" }, "?") : null,
  );

  btn.addEventListener("mouseenter", () => {
    if (isResolved && !store.snapshot().activePopoverKey) {
      store.setHovered(seg.key);
    }
  });
  btn.addEventListener("focus", () => {
    if (isResolved && !store.snapshot().activePopoverKey) {
      store.setHovered(seg.key);
    }
  });
  btn.addEventListener("mouseleave", () => {
    if (store.snapshot().hoveredKey === seg.key) {
      store.setHovered(null);
    }
  });
  btn.addEventListener("click", ev => {
    ev.stopPropagation();
    if (isResolved && seg.effectiveTarget) {
      store.closePopover();
      onSelectTarget?.(seg.effectiveTarget, seg.annotation);
      return;
    }
    store.togglePopover(seg.key);
  });
  return btn;
}

function buildPreviewCard(target: ResolvedTarget, ann: Annotation): HTMLElement {
  const kind = nodeKind(target.id);
  const href = safeHref(target.webUrl ?? target.destination);
  const metaEntries = Object.entries(target.metadata ?? {});

  const metaList = metaEntries.length > 0
    ? h(
      "div",
      { class: "fl-card-meta" },
      ...metaEntries.map(([k, v]) => h("span", { class: "fl-meta-pill" }, `${k}: ${v}`)),
    )
    : null;

  const webLink = href && !href.startsWith("forge://")
    ? h("a", { class: "fl-card-link", href, target: "_blank", rel: "noopener noreferrer" }, "Open on forge")
    : null;

  return h(
    "div",
    { class: "fl-preview-card", role: "tooltip", "data-uri": target.uri },
    h(
      "div",
      { class: "fl-card-head" },
      h("span", { class: `fl-kind-badge fl-kind-${kind}` }, kindLabel(kind)),
      target.repository ? h("span", { class: "fl-card-repo" }, target.repository) : null,
    ),
    h("div", { class: "fl-card-title" }, target.title || ann.displayText || target.uri),
    h("div", { class: "fl-card-uri" }, target.uri),
    metaList,
    webLink,
  );
}

function buildDisambiguationPopover(seg: AnnotationSegment, store: DisambiguationStore): HTMLElement {
  const candidates = seg.annotation.candidates ?? [];
  const header = h(
    "div",
    { class: "fl-popover-head" },
    h("span", { class: "fl-popover-title" }, `Disambiguate "${seg.displayText}"`),
    buildCloseButton(() => store.closePopover()),
  );

  const list = h(
    "div",
    { class: "fl-popover-list", role: "listbox", "aria-label": `Candidates for ${seg.displayText}` },
    ...candidates.map(cand => buildCandidateOption(seg.annotation, cand, store)),
  );

  return h("div", { class: "fl-disambiguation-popover", role: "dialog", "aria-label": `Choose target for ${seg.displayText}` }, header, list);
}

function buildCandidateOption(ann: Annotation, cand: ResolvedTarget, store: DisambiguationStore): HTMLElement {
  const kind = nodeKind(cand.id);
  const btn = h(
    "button",
    {
      type: "button",
      class: "fl-candidate-option",
      role: "option",
      "data-uri": cand.uri,
    },
    h("span", { class: `fl-kind-badge fl-kind-${kind}` }, kindLabel(kind)),
    h(
      "span",
      { class: "fl-candidate-body" },
      h("span", { class: "fl-candidate-title" }, cand.title || cand.uri),
      h("span", { class: "fl-candidate-sub" }, cand.repository ? `${cand.repository} · ${cand.uri}` : cand.uri),
    ),
  );
  btn.addEventListener("click", ev => {
    ev.stopPropagation();
    store.selectCandidate(ann, cand);
  });
  return btn;
}

function buildCloseButton(onClick: () => void): HTMLElement {
  const btn = h("button", { type: "button", class: "fl-icon-btn", "aria-label": "Close" }, "×");
  btn.addEventListener("click", ev => {
    ev.stopPropagation();
    onClick();
  });
  return btn;
}

function renderUnresolvedFooter(footerEl: HTMLElement, unresolved: readonly UnresolvedRef[]): void {
  if (unresolved.length === 0) {
    footerEl.hidden = true;
    footerEl.replaceChildren();
    return;
  }
  footerEl.hidden = false;
  footerEl.replaceChildren(
    h("span", { class: "fl-unresolved-label" }, "Unresolved:"),
    ...unresolved.map(ref => h("span", { class: "fl-unresolved-pill" }, ref.matchedText || ref.rawRef)),
  );
}

function findAnnotationSegment(segments: readonly ProjectedSegment[], key: string): AnnotationSegment | undefined {
  for (const seg of segments) {
    if (seg.kind === "annotation" && seg.key === key) return seg;
  }
  return undefined;
}

function selectionSignature(selections: ReadonlyMap<string, ResolvedTarget>): string {
  const parts: string[] = [];
  for (const [k, v] of selections) {
    parts.push(`${k}=${v.uri}`);
  }
  return parts.join(";");
}
