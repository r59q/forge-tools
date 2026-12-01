import assert from "node:assert/strict";
import { test } from "node:test";
import { httpChat } from "../dist/src/index.js";

test("account billing sends subscriber proof only to agent routes", async t => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, options) => {
    requests.push({
      url,
      authorization: options.headers.get("Authorization"),
      subscriber: options.headers.get("X-Forge-Subscriber-Token"),
      body: options.body,
    });
    if (url.includes("/stream")) return new Response('{"event":{"seq":"1","kind":"message"}}\n');
    return Response.json({});
  });

  const chat = httpChat({ baseURL: "/api/chat", token: () => "chat-proof", subscriberToken: () => "subscriber-proof" });
  const signal = new AbortController().signal;
  await chat.metadata(signal);
  const spec = { client: "codex", credentialSource: "account" };
  await chat.create(spec, signal);
  await chat.send("agent", "Hello", signal);
  for await (const event of chat.stream("agent", "0", signal)) assert.equal(event.seq, "1");

  assert.deepEqual(requests.map(({ url, subscriber }) => [url, subscriber]), [
    ["/api/chat/v1/chat-metadata", null],
    ["/api/chat/v1/agents", "subscriber-proof"],
    ["/api/chat/v1/agents/agent/messages", "subscriber-proof"],
    ["/api/chat/v1/agents/agent/stream?after=0", "subscriber-proof"],
  ]);
  assert.ok(requests.every(({ authorization }) => authorization === "Bearer chat-proof"));
  assert.deepEqual(JSON.parse(requests[1].body), spec);
});
