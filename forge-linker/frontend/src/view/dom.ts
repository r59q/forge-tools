import type { NodeKind } from "../model/types.js";

const SVG_NS = "http://www.w3.org/2000/svg";

/** Attributes accepted by DOM creation helpers. */
export type Props = Record<string, string | number | boolean | undefined>;

/** Build an HTML element with optional attributes and children. */
export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props?: Props,
  ...children: Array<Node | string | null | undefined>
): HTMLElementTagNameMap[K] {
  const elem = document.createElement(tag);
  if (props) setProps(elem, props);
  appendChildren(elem, children);
  return elem;
}

/** Build an SVG element with optional attributes and children. */
export function svg<K extends keyof SVGElementTagNameMap>(
  tag: K,
  props?: Props,
  ...children: Array<Node | string | null | undefined>
): SVGElementTagNameMap[K] {
  const elem = document.createElementNS(SVG_NS, tag);
  if (props) setProps(elem, props);
  appendChildren(elem, children);
  return elem;
}

/** Validate that a URL uses an allowed web or forge scheme before binding to href. */
export function safeHref(raw: string | undefined): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (/^(https?:|forge:)\/\//i.test(trimmed)) return trimmed;
  return null;
}

/** Short human-readable badge text for a NodeKind. */
export function kindLabel(kind: NodeKind | string | undefined): string {
  switch (kind) {
    case "change":
      return "PR / MR";
    case "line_range":
      return "Lines";
    case "repository":
      return "Repo";
    default:
      return kind ? kind.charAt(0).toUpperCase() + kind.slice(1) : "Node";
  }
}

function setProps(elem: Element, props: Props): void {
  for (const [key, val] of Object.entries(props)) {
    if (val === undefined || val === false) continue;
    elem.setAttribute(key, val === true ? "" : String(val));
  }
}

function appendChildren(parent: Element, children: Array<Node | string | null | undefined>): void {
  for (const child of children) {
    if (child === null || child === undefined) continue;
    parent.append(child);
  }
}
