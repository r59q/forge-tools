import assert from "node:assert/strict";
import { test } from "node:test";
import { Transcript } from "../../../forge-chat/frontend/src/transcript.ts";
import { parseInlines, parseMarkdown } from "../../ui/src/ai/markdown.ts";
import { agentStateTone, buildTrace, groupTranscriptTurns, visibleResultNote } from "../src/transcript-model.ts";

test("buildTrace pairs tool calls with matching results and tracks status", () => {
  const transcript = new Transcript();
  transcript.append({ seq: "1", time: "2026-01-01T00:00:00Z", turn: 1, kind: "message", role: "reasoning", text: "Check README first." });
  transcript.append({ seq: "2", time: "2026-01-01T00:00:01Z", turn: 1, kind: "tool_call", toolId: "t1", toolName: "Read", input: "README.md" });
  transcript.append({ seq: "3", time: "2026-01-01T00:00:02Z", turn: 1, kind: "tool_result", toolId: "t1", text: "# SinterGuild" });
  transcript.append({
    seq: "4", time: "2026-01-01T00:00:03Z", turn: 1, kind: "usage",
    usage: { inputTokens: "120", outputTokens: "45", cachedTokens: "80", costUsd: 0.0025 },
  });

  const block = transcript.blocks[0];
  assert.ok(block && "entries" in block);
  const trace = buildTrace(block, transcript);
  assert.equal(trace.status, "completed");
  assert.equal(trace.stepCount, 2);
  assert.equal(trace.summary, "Reasoned and used 1 tool");
  assert.deepEqual(trace.items, [
    { kind: "reasoning", key: "1", text: "Check README first." },
    {
      kind: "tool",
      key: "2",
      name: "Read",
      preview: "README.md",
      status: "completed",
      input: "README.md",
      output: "# SinterGuild",
      truncated: undefined,
    },
  ]);
});

test("groupTranscriptTurns strips usage-only dropdowns and attaches summed turn usage to the turn reply", () => {
  const transcript = new Transcript();
  transcript.append({ seq: "1", time: "2026-01-01T00:00:00Z", turn: 1, kind: "message", role: "user", text: "Hello" });
  transcript.append({ seq: "2", time: "2026-01-01T00:00:01Z", turn: 1, kind: "message", role: "assistant", text: "Hi there" });
  transcript.append({
    seq: "3", time: "2026-01-01T00:00:02Z", turn: 1, kind: "usage",
    usage: { inputTokens: "120", outputTokens: "45", cachedTokens: "80", costUsd: 0.002 },
  });
  transcript.append({
    seq: "4", time: "2026-01-01T00:00:03Z", turn: 1, kind: "usage",
    usage: { inputTokens: "30", outputTokens: "15", cachedTokens: "20", costUsd: 0.001 },
  });
  transcript.append({ seq: "5", time: "2026-01-01T00:00:04Z", turn: 2, kind: "message", role: "user", text: "Run check" });
  transcript.append({
    seq: "6", time: "2026-01-01T00:00:05Z", turn: 2, kind: "usage",
    usage: { inputTokens: "50", outputTokens: "10" },
  });

  const turns = groupTranscriptTurns(transcript.blocks, transcript);
  assert.equal(turns.length, 2);
  assert.equal(turns[0]?.blocks.length, 2);
  assert.equal(turns[0]?.usageAnchorSeq, "2");
  assert.deepEqual(turns[0]?.usage, { inputTokens: "150", outputTokens: "60", cachedTokens: "100", costUsd: 0.003 });

  assert.equal(turns[1]?.blocks.length, 1);
  assert.equal(turns[1]?.usageAnchorSeq, "5");
  assert.deepEqual(turns[1]?.usage, { inputTokens: "50", outputTokens: "10" });
});

test("buildTrace reports running and error tool states accurately", () => {
  const transcript = new Transcript();
  transcript.append({ seq: "1", time: "2026-01-01T00:00:00Z", turn: 1, kind: "tool_call", toolId: "a", toolName: "Bash", input: "npm test" });
  let block = transcript.blocks[0];
  assert.ok(block && "entries" in block);
  assert.equal(buildTrace(block, transcript).status, "running");

  transcript.append({ seq: "2", time: "2026-01-01T00:00:01Z", turn: 1, kind: "tool_result", toolId: "a", text: "exit 1", isError: true, truncated: true });
  block = transcript.blocks[0];
  assert.ok(block && "entries" in block);
  const failed = buildTrace(block, transcript);
  assert.equal(failed.status, "error");
  assert.equal(failed.summary, "Bash · npm test");
  assert.equal(failed.items[0]?.kind, "tool");
  if (failed.items[0]?.kind === "tool") {
    assert.equal(failed.items[0].output, "exit 1");
    assert.equal(failed.items[0].truncated, true);
  }
});

test("visibleResultNote suppresses redundant successful turn cards while keeping errors and distinct notes", () => {
  const base = { seq: "5", time: "2026-01-01T00:00:00Z", turn: 1, kind: "result" };
  assert.equal(visibleResultNote({ ...base, status: "completed", text: "Done." }, true), undefined);
  assert.equal(visibleResultNote({ ...base, status: "ended" }, false), undefined);
  assert.deepEqual(visibleResultNote({ ...base, status: "completed", text: "Final summary" }, false), {
    text: "Final summary",
    tone: "neutral",
  });
  assert.deepEqual(visibleResultNote({ ...base, status: "failed" }, false), {
    text: "Turn 1 failed",
    tone: "error",
  });
  assert.equal(agentStateTone("running"), "pending");
  assert.equal(agentStateTone("idle"), "success");
  assert.equal(agentStateTone("failed"), "error");
  assert.equal(agentStateTone("stopped"), "neutral");
});

test("parseMarkdown safely parses headings, lists, fenced code blocks, and inline links", () => {
  const sample = [
    "## Summary",
    "",
    "Run `npm test` and check **all** [docs](https://example.test/docs) or javascript:alert(1).",
    "",
    "- First item",
    "- Second item",
    "",
    "```ts",
    "const ok = true;",
    "```",
  ].join("\n");

  const blocks = parseMarkdown(sample);
  assert.deepEqual(blocks, [
    { kind: "heading", level: 2, inlines: [{ kind: "text", value: "Summary" }] },
    {
      kind: "paragraph",
      inlines: [
        { kind: "text", value: "Run " },
        { kind: "code", value: "npm test" },
        { kind: "text", value: " and check " },
        { kind: "strong", value: "all" },
        { kind: "text", value: " " },
        { kind: "link", href: "https://example.test/docs", label: "docs" },
        { kind: "text", value: " or javascript:alert(1)." },
      ],
    },
    {
      kind: "list",
      ordered: false,
      items: [
        [{ kind: "text", value: "First item" }],
        [{ kind: "text", value: "Second item" }],
      ],
    },
    { kind: "code", language: "ts", content: "const ok = true;" },
  ]);

  assert.deepEqual(parseInlines("See https://example.test/a."), [
    { kind: "text", value: "See " },
    { kind: "link", href: "https://example.test/a", label: "https://example.test/a" },
    { kind: "text", value: "." },
  ]);
});
