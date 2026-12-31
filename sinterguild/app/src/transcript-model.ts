import type { Activity, Transcript, TranscriptBlock } from "../../../forge-chat/frontend/src/transcript.js";
import type { TranscriptEvent } from "../../../forge-chat/frontend/src/types.js";

/** A normalized item displayed inside a collapsible AI trace block. */
export type TraceItem =
  | {
    kind: "tool";
    key: string;
    name: string;
    preview?: string;
    status: "running" | "completed" | "error";
    input?: string;
    output?: string;
    truncated?: boolean;
  }
  | { kind: "reasoning"; key: string; text: string }
  | { kind: "note"; key: string; title: string; text?: string; truncated?: boolean };

/** Structured presentation of one activity run, pairing tool calls with their results. */
export interface TracePresentation {
  summary: string;
  status: "running" | "completed" | "error";
  stepCount: number;
  items: TraceItem[];
}

/** Aggregated token and optional cost usage for a single conversation turn. */
export interface TurnUsage {
  inputTokens?: string;
  outputTokens?: string;
  cachedTokens?: string;
  costUsd?: number;
}

/** Contiguous transcript blocks belonging to one turn, paired with hover-revealed token usage. */
export interface TurnGroup {
  key: string;
  turn: number;
  blocks: TranscriptBlock[];
  usage?: TurnUsage;
  usageAnchorSeq?: string;
}

/** Pair tool calls with matching tool results and compute concise trace status and labels (excluding usage). */
export function buildTrace(activity: Activity, transcript: Transcript): TracePresentation {
  const items: TraceItem[] = [];
  const pendingTools = new Map<string, Extract<TraceItem, { kind: "tool" }>>();

  for (const event of activity.entries) {
    if (event.kind === "usage") continue;
    if (event.kind === "tool_call") {
      const tool: Extract<TraceItem, { kind: "tool" }> = {
        kind: "tool",
        key: event.seq,
        name: event.toolName || "Tool",
        preview: compactPreview(event.input),
        status: "running",
        input: event.input,
        truncated: event.truncated,
      };
      if (event.toolId) pendingTools.set(toolKey(event), tool);
      items.push(tool);
      continue;
    }

    if (event.kind === "tool_result") {
      attachToolResult(event, transcript, pendingTools, items);
      continue;
    }

    if (event.role === "reasoning" && event.text) {
      items.push({ kind: "reasoning", key: event.seq, text: event.text });
      continue;
    }

    items.push({
      kind: "note",
      key: event.seq,
      title: transcript.title(event),
      text: event.text || event.input,
      truncated: event.truncated,
    });
  }

  return {
    summary: traceSummary(items, activity.title),
    status: traceStatus(items),
    stepCount: items.length,
    items,
  };
}

/** Group transcript blocks by turn, strip usage-only activity dropdowns, and attach turn usage to its message. */
export function groupTranscriptTurns(blocks: readonly TranscriptBlock[], transcript: Transcript): TurnGroup[] {
  const usageByTurn = collectTurnUsage(blocks);
  const groups: TurnGroup[] = [];

  for (const block of blocks) {
    if ("entries" in block && block.entries.every(entry => entry.kind === "usage")) continue;
    const turn = blockTurn(block);
    const key = blockKey(block);
    const last = groups.at(-1);
    if (last && last.turn === turn) {
      last.blocks.push(block);
    } else {
      groups.push({ key, turn, blocks: [block] });
    }
  }

  const lastGroupForTurn = new Map<number, TurnGroup>();
  for (const group of groups) lastGroupForTurn.set(group.turn, group);

  for (const [turn, usage] of usageByTurn) {
    const target = lastGroupForTurn.get(turn);
    if (target) {
      target.usage = usage;
      target.usageAnchorSeq = findUsageAnchor(target.blocks, transcript);
    } else {
      groups.push({ key: `usage-turn-${turn}`, turn, blocks: [], usage });
    }
  }

  return groups;
}

function collectTurnUsage(blocks: readonly TranscriptBlock[]): Map<number, TurnUsage> {
  const byTurn = new Map<number, TurnUsage>();
  const record = (event: TranscriptEvent) => {
    if (event.kind !== "usage" || !event.usage) return;
    const existing = byTurn.get(event.turn);
    byTurn.set(event.turn, mergeTurnUsage(existing, event.usage));
  };
  for (const block of blocks) {
    if ("entries" in block) {
      for (const entry of block.entries) record(entry);
    } else {
      record(block);
    }
  }
  return byTurn;
}

function mergeTurnUsage(current: TurnUsage | undefined, next: TurnUsage): TurnUsage {
  if (!current) return { ...next };
  const cost = (current.costUsd ?? 0) + (next.costUsd ?? 0);
  return {
    inputTokens: addTokenStrings(current.inputTokens, next.inputTokens),
    outputTokens: addTokenStrings(current.outputTokens, next.outputTokens),
    cachedTokens: addTokenStrings(current.cachedTokens, next.cachedTokens),
    ...(cost > 0 ? { costUsd: cost } : {}),
  };
}

function addTokenStrings(left?: string, right?: string): string | undefined {
  if (!left) return right;
  if (!right) return left;
  try {
    return (BigInt(left) + BigInt(right)).toString();
  } catch {
    return right;
  }
}

function findUsageAnchor(blocks: readonly TranscriptBlock[], transcript: Transcript): string | undefined {
  let assistantSeq: string | undefined;
  let resultSeq: string | undefined;
  let userSeq: string | undefined;
  for (const block of blocks) {
    if ("entries" in block) continue;
    if (block.kind === "message" && (block.text || block.input)) {
      if (block.role === "user") userSeq = block.seq;
      else assistantSeq = block.seq;
    } else if (block.kind === "result") {
      const note = visibleResultNote(block, transcript.repeatsMessage(block));
      if (note?.tone === "neutral") resultSeq = block.seq;
    }
  }
  return assistantSeq ?? resultSeq ?? userSeq;
}

function blockTurn(block: TranscriptBlock): number {
  return "entries" in block ? (block.entries[0]?.turn ?? 0) : block.turn;
}

function blockKey(block: TranscriptBlock): string {
  return "entries" in block ? block.entries[0]!.seq : block.seq;
}

function attachToolResult(
  event: TranscriptEvent,
  transcript: Transcript,
  pendingTools: Map<string, Extract<TraceItem, { kind: "tool" }>>,
  items: TraceItem[],
): void {
  const existing = event.toolId ? pendingTools.get(toolKey(event)) : undefined;
  const output = event.text || event.input;
  const status = event.isError ? "error" : "completed";
  if (existing) {
    existing.status = status;
    existing.output = output;
    if (event.truncated) existing.truncated = true;
    pendingTools.delete(toolKey(event));
    return;
  }
  const label = event.toolName || transcript.title(event).split(" · ")[0] || "Tool";
  items.push({
    kind: "tool",
    key: event.seq,
    name: label,
    preview: compactPreview(output),
    status,
    output,
    truncated: event.truncated,
  });
}

function toolKey(event: TranscriptEvent): string {
  return `${event.turn}:${event.toolId}`;
}

function compactPreview(text?: string): string | undefined {
  if (!text) return undefined;
  const trimmed = text.trimStart().slice(0, 160).replace(/\s+/g, " ").trimEnd();
  if (!trimmed) return undefined;
  return trimmed.length > 64 ? trimmed.slice(0, 64) + "…" : trimmed;
}

function traceStatus(items: readonly TraceItem[]): "running" | "completed" | "error" {
  if (items.some(item => item.kind === "tool" && item.status === "running")) return "running";
  if (items.some(item => item.kind === "tool" && item.status === "error")) return "error";
  return "completed";
}

function traceSummary(items: readonly TraceItem[], fallback: string): string {
  if (!items.length) return fallback;
  if (items.length === 1) {
    const sole = items[0]!;
    if (sole.kind === "reasoning") return "Reasoning";
    if (sole.kind === "tool") return sole.preview ? `${sole.name} · ${sole.preview}` : sole.name;
    if (sole.kind === "note") return sole.title;
    return fallback;
  }
  const tools = items.filter((item): item is Extract<TraceItem, { kind: "tool" }> => item.kind === "tool");
  const reasoning = items.some(item => item.kind === "reasoning");
  const running = tools.find(item => item.status === "running");
  if (running) return `Running ${running.name}…`;
  if (tools.length && reasoning) return `Reasoned and used ${tools.length} ${tools.length === 1 ? "tool" : "tools"}`;
  if (tools.length) return `Used ${tools.length} ${tools.length === 1 ? "tool" : "tools"}`;
  if (reasoning) return "Reasoning";
  return fallback;
}

/** Decide whether a terminal turn result carries distinct content or status worth rendering. */
export function visibleResultNote(event: TranscriptEvent, repeatsMessage: boolean): { text: string; tone: "neutral" | "error" } | undefined {
  if (event.kind !== "result") return undefined;
  const status = (event.status ?? "").toLowerCase();
  const failed = status === "failed" || status === "error" || status === "cancelled" || status === "canceled";
  const text = repeatsMessage ? "" : (event.text ?? "").trim();
  if (text) return { text, tone: failed ? "error" : "neutral" };
  if (failed) return { text: `Turn ${event.turn} ${status}`, tone: "error" };
  return undefined;
}

/** Map an agent wire state to a concise visual tone for status indicators. */
export function agentStateTone(state: string): "success" | "pending" | "error" | "neutral" {
  switch (state) {
    case "running":
    case "waiting_input":
      return "pending";
    case "idle":
    case "created":
      return "success";
    case "failed":
      return "error";
    default:
      return "neutral";
  }
}
