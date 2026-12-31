import assert from "node:assert/strict";
import { test } from "node:test";
import { ChatCatalog, recentChats, sessionTree } from "../dist/src/chats.js";
import { Transcript } from "../dist/src/transcript.js";

function event(seq, kind, changes = {}) {
  return { seq: String(seq), kind, turn: 1, ...changes };
}

test("the last activity is the title, with file reads grouped between messages", () => {
  const transcript = new Transcript();
  transcript.append(event(1, "message", { role: "user", text: "Review this" }));
  transcript.append(event(2, "tool_call", { toolName: "Read", toolId: "r1" }));
  assert.equal(transcript.blocks[1].title, "Read · Call");
  const change = transcript.append(event(3, "tool_result", { toolId: "r1", text: "contents" }));
  assert.equal(change.index, 1);
  assert.equal(change.block.title, "Read · Result · contents");
  assert.deepEqual(change.block.entries.map(entry => entry.seq), ["2", "3"]);
  transcript.append(event(4, "message", { role: "assistant", text: "Done" }));
  transcript.append(event(5, "tool_call", { toolName: "Edit" }));
  assert.equal(transcript.blocks.length, 4);
  assert.equal(transcript.blocks[3].title, "Edit · Call");
});

test("final results can reuse message text and replayed sequences are ignored without rounding", () => {
  const transcript = new Transcript();
  const message = event("9007199254740992", "message", { role: "assistant", text: "Conclusion" });
  const result = event("9007199254740993", "result", { text: "Conclusion" });
  transcript.append(message);
  transcript.append(result);
  assert.equal(transcript.repeatsMessage(result), true);
  assert.equal(transcript.append(message), undefined);
  assert.equal(transcript.after, result.seq);
  assert.equal(transcript.blocks.length, 2);
});

test("answers, expired requests and turn results all settle pending input", () => {
  const transcript = new Transcript();
  for (const [index, id] of ["question", "permission", "third"].entries()) {
    transcript.append(event(index + 1, "input_request", { requestId: id }));
  }

  assert.equal(transcript.pending.size, 3);
  assert.deepEqual(transcript.append(event(4, "input_answer", { requestId: "permission" })).settled, ["permission"]);
  assert.deepEqual(transcript.append(event(5, "error", { requestId: "question" })).settled, ["question"]);
  assert.deepEqual(transcript.append(event(6, "result")).settled, ["third"]);
  assert.equal(transcript.pending.size, 0);
});

test("activity sorting preserves nanoseconds and archiving leaves family navigation intact", () => {
  const agents = [
    { id: "grandchild", parent: "child", updatedAt: "2026-01-01T00:00:00Z" },
    { id: "child", parent: "parent", updatedAt: "2026-01-01T00:00:00.000000002Z" },
    { id: "parent", parent: "", updatedAt: "2026-01-01T00:00:00.000000001Z" },
    { id: "orphan", parent: "missing", updatedAt: "2026-01-02T00:00:00Z" },
  ];
  const metadata = new Map([["child", { archived: true }]]);
  assert.deepEqual(recentChats(agents, metadata, false).map(a => a.id), ["orphan", "parent", "grandchild"]);
  assert.deepEqual(recentChats(agents, metadata, true).map(a => a.id), ["child"]);
  const tree = sessionTree(agents, { id: "grandchild" });
  assert.equal(tree.agent.id, "parent");
  assert.equal(tree.children[0].agent.id, "child");
  assert.equal(tree.children[0].children[0].agent.id, "grandchild");
  assert.equal(sessionTree(agents, { id: "orphan" }).agent.id, "orphan");
});

test("a stale refresh cannot undo a local update", () => {
  const catalog = new ChatCatalog();
  const agent = { id: "parent", updatedAt: "2026-01-01T00:00:00Z" };
  catalog.replace([agent], [], catalog.version);
  assert.equal(catalog.select(agent), true);
  const beforeSave = catalog.version;
  catalog.save({ id: agent.id, archived: true });
  catalog.replace([agent], [], beforeSave);
  assert.equal(catalog.metadata.get(agent.id).archived, true);
  assert.equal(catalog.active.id, agent.id);
  catalog.replace([], [], catalog.version);
  assert.equal(catalog.active, undefined);
  assert.equal(catalog.select(agent), false);
});

test("equal local IDs keep independent selections, archives and session trees", () => {
  const machineA = "a".repeat(32);
  const machineB = "b".repeat(32);
  const legacy = { id: "same", updatedAt: "2026-01-01T00:00:00Z" };
  const a = { ...legacy, machineId: machineA };
  const b = { ...legacy, machineId: machineB };
  const child = { ...b, id: "child", parent: "same" };
  const catalog = new ChatCatalog();
  catalog.select(b);
  catalog.replace([legacy, a], [], catalog.version);
  assert.equal(catalog.active, undefined, "a missing machine does not select another chat with the same ID");
  catalog.accept(b);
  catalog.accept(child);
  catalog.save({ ...a, archived: true });
  assert.equal(catalog.active, b);
  assert.deepEqual(recentChats(catalog.agents, catalog.metadata, true), [a]);
  const tree = sessionTree(catalog.agents, child);
  assert.equal(tree.agent, b);
  assert.deepEqual(tree.children.map(node => node.agent), [child]);
  assert.equal(catalog.select(legacy), true);
  assert.equal(catalog.active, legacy);
});

test("choosing a session cancels the previous stream and publishes only its address", async () => {
  const { ChatSession } = await import("../dist/src/session.js");
  const pushed = [];
  let restore;
  const navigation = {
    current: () => ({ id: "bookmark" }), push: address => pushed.push(address),
    subscribe: open => { restore = open; return () => { restore = undefined; }; },
  };
  const provider = {
    agents: async () => [], metadata: async () => [],
    get: (_id, signal) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason))),
  };
  const session = new ChatSession(provider, navigation, () => {});
  session.start();
  try {
    const original = session.current;
    const target = { id: "bookmark", machineId: "a".repeat(32) };
    session.choose({ ...target, client: "codex" });
    assert.ok(original.stream.signal.aborted);
    assert.deepEqual(pushed, [target]);
    assert.deepEqual(session.current.address, target);
    restore(undefined);
    assert.equal(session.current, undefined);
    assert.deepEqual(pushed, [target]);
  } finally {
    session.dispose();
  }
  assert.equal(restore, undefined);
});

test("message links preserve surrounding text and leave markup as text", async () => {
  const { messageParts } = await import("../dist/src/format.js");
  assert.deepEqual(messageParts("<b>[docs](https://example.test/guide) or http://example.test."), [
    "<b>", { href: "https://example.test/guide", label: "docs" }, " or ",
    { href: "http://example.test", label: "http://example.test" }, ".",
  ]);
});

test("client efforts match each supported client and stay empty for unrecognized clients", async () => {
  const { clientEfforts } = await import("../dist/src/format.js");
  assert.deepEqual(clientEfforts("agy"), ["none", "low", "medium", "high", "xhigh", "max"]);
  assert.deepEqual(clientEfforts("claude"), ["low", "medium", "high", "xhigh", "max"]);
  assert.deepEqual(clientEfforts("codex"), ["none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"]);
  assert.deepEqual(clientEfforts("gemini"), []);
  assert.deepEqual(clientEfforts(""), []);
  assert.deepEqual(clientEfforts("unknown"), []);
});
