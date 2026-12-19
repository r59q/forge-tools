const SVG_NS = "http://www.w3.org/2000/svg";

/** Attribute map for element builders. Undefined or false omits the attribute. */
export type ElementAttrs = Record<string, string | number | boolean | undefined>;

/** Create an HTML element with attributes and text/node children. */
export function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: ElementAttrs = {},
  ...children: Array<Node | string>
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  applyAttrs(node, attrs);
  node.append(...children);
  return node;
}

/** Create an SVG element with attributes and child nodes. */
export function svgEl<K extends keyof SVGElementTagNameMap>(
  tag: K,
  attrs: ElementAttrs = {},
  ...children: Node[]
): SVGElementTagNameMap[K] {
  const node = document.createElementNS(SVG_NS, tag);
  applyAttrs(node, attrs);
  node.append(...children);
  return node;
}

function applyAttrs(node: Element, attrs: ElementAttrs): void {
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined || value === false) continue;
    node.setAttribute(key, value === true ? "" : String(value));
  }
}

/** Parse a comma-separated string into trimmed non-empty entries. */
export function parseCsv(value: string): string[] {
  return value
    .split(",")
    .map(item => item.trim())
    .filter(item => item.length > 0);
}

/** Format a list of strings as a comma-separated display value. */
export function formatCsv(values: readonly string[]): string {
  return values.join(", ");
}
