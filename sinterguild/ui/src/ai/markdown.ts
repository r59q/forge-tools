/** A safe inline segment inside a formatted chat message. */
export type MarkdownInline =
  | { kind: "text"; value: string }
  | { kind: "code"; value: string }
  | { kind: "strong"; value: string }
  | { kind: "link"; href: string; label: string };

/** A top-level block parsed from assistant markdown without raw HTML execution. */
export type MarkdownBlock =
  | { kind: "code"; language: string; content: string }
  | { kind: "heading"; level: 1 | 2 | 3; inlines: MarkdownInline[] }
  | { kind: "list"; ordered: boolean; items: MarkdownInline[][] }
  | { kind: "paragraph"; inlines: MarkdownInline[] };

const fenceStart = /^```([A-Za-z0-9_+.-]*)\s*$/;
const fenceEnd = /^```\s*$/;
const headingPattern = /^(#{1,3})\s+(.+)$/;
const unorderedPattern = /^\s*[-*]\s+(.+)$/;
const orderedPattern = /^\s*\d+\.\s+(.+)$/;

/** Parse markdown text into safe structured blocks suitable for React rendering. */
export function parseMarkdown(text: string): MarkdownBlock[] {
  const lines = text.replaceAll("\r\n", "\n").split("\n");
  const blocks: MarkdownBlock[] = [];
  let index = 0;

  while (index < lines.length) {
    const line = lines[index]!;
    if (!line.trim()) {
      index++;
      continue;
    }
    const fence = fenceStart.exec(line);
    if (fence) {
      index = readCodeBlock(lines, index + 1, fence[1] ?? "", blocks);
      continue;
    }
    const heading = headingPattern.exec(line);
    if (heading) {
      blocks.push({ kind: "heading", level: heading[1]!.length as 1 | 2 | 3, inlines: parseInlines(heading[2]!) });
      index++;
      continue;
    }
    if (unorderedPattern.test(line) || orderedPattern.test(line)) {
      index = readList(lines, index, blocks);
      continue;
    }
    index = readParagraph(lines, index, blocks);
  }
  return blocks;
}

function readCodeBlock(lines: string[], start: number, language: string, blocks: MarkdownBlock[]): number {
  const body: string[] = [];
  let index = start;
  while (index < lines.length && !fenceEnd.test(lines[index]!)) {
    body.push(lines[index]!);
    index++;
  }
  blocks.push({ kind: "code", language, content: body.join("\n") });
  return index < lines.length ? index + 1 : index;
}

function readList(lines: string[], start: number, blocks: MarkdownBlock[]): number {
  const ordered = orderedPattern.test(lines[start]!);
  const pattern = ordered ? orderedPattern : unorderedPattern;
  const items: MarkdownInline[][] = [];
  let index = start;
  while (index < lines.length) {
    const match = pattern.exec(lines[index]!);
    if (!match) break;
    items.push(parseInlines(match[1]!));
    index++;
  }
  blocks.push({ kind: "list", ordered, items });
  return index;
}

function readParagraph(lines: string[], start: number, blocks: MarkdownBlock[]): number {
  const collected: string[] = [];
  let index = start;
  while (index < lines.length) {
    const line = lines[index]!;
    if (!line.trim() || fenceStart.test(line) || headingPattern.test(line)
      || unorderedPattern.test(line) || orderedPattern.test(line)) break;
    collected.push(line);
    index++;
  }
  blocks.push({ kind: "paragraph", inlines: parseInlines(collected.join("\n")) });
  return index;
}

const inlinePattern = /`([^`\n]+)`|\*\*([^*\n]+)\*\*|\[([^\]\n]+)\]\((https?:\/\/[^\s<>"')]+)\)|https?:\/\/[^\s<>"']+/g;

/** Parse inline code, bold spans and safe HTTP(S) links from plain text. */
export function parseInlines(text: string): MarkdownInline[] {
  const nodes: MarkdownInline[] = [];
  let offset = 0;

  for (const match of text.matchAll(inlinePattern)) {
    const start = match.index;
    const node = matchInline(match);
    if (!node) continue;
    if (start > offset) nodes.push({ kind: "text", value: text.slice(offset, start) });
    nodes.push(node.inline);
    offset = start + node.consumed;
  }
  if (offset < text.length) nodes.push({ kind: "text", value: text.slice(offset) });
  return nodes;
}

function matchInline(match: RegExpExecArray): { inline: MarkdownInline; consumed: number } | undefined {
  if (match[1] !== undefined) return { inline: { kind: "code", value: match[1] }, consumed: match[0].length };
  if (match[2] !== undefined) return { inline: { kind: "strong", value: match[2] }, consumed: match[0].length };
  const raw = match[4] ?? match[0].replace(/[.,;!?)]+$/, "");
  if (!safeHttpUrl(raw)) return undefined;
  const consumed = match[4] ? match[0].length : raw.length;
  return { inline: { kind: "link", href: raw, label: match[3] ?? raw }, consumed };
}

function safeHttpUrl(href: string): boolean {
  if (!URL.canParse(href)) return false;
  const protocol = new URL(href).protocol;
  return protocol === "http:" || protocol === "https:";
}
