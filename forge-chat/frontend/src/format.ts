import type { Agent } from "./types.js";

/** A short session label for lists, links and headings. */
export function chatLabel(agent: Agent): string {
  return `${agent.client === "claude" ? "Claude Code" : agent.client} · ${agent.id.slice(0, 8)}`;
}

/** Display the wire state as words. */
export function stateLabel(state: string): string {
  return state.replaceAll("_", " ");
}

const commonEfforts = ["low", "medium", "high", "xhigh"];
const effortsByClient: Record<string, readonly string[]> = {
  agy: ["none", ...commonEfforts, "max"],
  claude: [...commonEfforts, "max"],
  codex: ["none", "minimal", ...commonEfforts, "max", "ultra"],
  gemini: [],
};

/** Supported reasoning efforts in addition to the client default. */
export function clientEfforts(client: string): string[] {
  return Object.hasOwn(effortsByClient, client) ? [...effortsByClient[client]!] : [];
}

/** Split plain text and HTTP links for safe rendering in either frontend. */
export function messageParts(text: string): (string | { href: string; label: string })[] {
  const parts: (string | { href: string; label: string })[] = [];
  let offset = 0;
  const links = /\[([^\]\n]+)\]\((https?:\/\/[^\s<>"')]+)\)|https?:\/\/[^\s<>"']+/g;
  for (const match of text.matchAll(links)) {
    const href = match[2] ?? match[0].replace(/[.,;!?)]+$/, "");
    if (!URL.canParse(href)) continue;
    parts.push(text.slice(offset, match.index), { href, label: match[1] ?? href });
    offset = match.index + (match[2] ? match[0].length : href.length);
  }
  parts.push(text.slice(offset));
  return parts;
}
