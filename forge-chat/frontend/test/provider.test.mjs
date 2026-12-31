import assert from "node:assert/strict";
import { test } from "node:test";
import { ChatMachineOffline, ChatRequestError, httpChat } from "../dist/src/index.js";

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

test("the machine owns every request when local IDs collide", async t => {
  const first = "a".repeat(32);
  const second = "b".repeat(32);
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, { method, headers, body }) => {
    requests.push([method, url, headers.get("X-Forge-Subscriber-Token"), body]);
    if (url.endsWith("/agents")) return Response.json({ id: "same", agents: [{ id: "same" }] });
    if (url.endsWith("/chat-metadata")) return Response.json({ chats: [{ id: "same", archived: true }] });
    if (url.includes("/stream")) return new Response('{"event":{"seq":"18"}}\n');
    return Response.json({ id: "same", machineId: first });
  });
  const chat = httpChat({ token: () => "bearer", subscriberToken: () => "proof", machineIds: [first, second] });
  const signal = new AbortController().signal;
  const scopes = [undefined, first, second];
  assert.deepEqual((await chat.agents(signal)).map(agent => agent.machineId), scopes);
  assert.deepEqual((await chat.metadata(signal)).map(chat => chat.machineId), scopes);
  requests.length = 0;
  assert.equal((await chat.create({ client: "codex", machineId: second }, signal)).machineId, second);
  assert.equal((await chat.get("same", signal, second)).machineId, second);
  await chat.send("same", "hello", signal, second);
  await chat.answer("same", "ask", { allow: true }, signal, second);
  await chat.stop("same", signal, second);
  await chat.update("same", { archived: true }, signal, second);
  for await (const event of chat.stream("same", "17", signal, second)) assert.equal(event.seq, "18");
  assert.equal((await chat.get("same", signal)).machineId, undefined);
  const root = `/v1/chat-machines/${second}`;
  assert.deepEqual(requests, [
    ["POST", root + "/agents", "proof", '{"client":"codex"}'],
    ["GET", root + "/agents/same", "proof", undefined],
    ["POST", root + "/agents/same/messages", "proof", '{"text":"hello"}'],
    ["POST", root + "/agents/same/inputs/ask", "proof", '{"allow":true}'],
    ["POST", root + "/agents/same/stop", "proof", "{}"],
    ["PATCH", root + "/chat-metadata/same", null, '{"archived":true}'],
    ["GET", root + "/agents/same/stream?after=17", "proof", undefined],
    ["GET", "/v1/agents/same", "proof", undefined],
  ]);
});

test("an offline machine leaves the upstream available and addressed requests surface the failure", async t => {
  const machine = "a".repeat(32);
  t.mock.method(globalThis, "fetch", async url => {
    if (url.includes(machine)) return Response.json({ code: "machine_offline" }, { status: 503 });
    if (url.endsWith("/agents")) return Response.json({ agents: [{ id: "legacy" }] });
    return new Response("unavailable", { status: 503 });
  });
  const chat = httpChat({ token: () => "bearer", machineIds: [machine] });
  const signal = new AbortController().signal;
  assert.deepEqual(await chat.agents(signal), [{ id: "legacy" }]);
  await assert.rejects(chat.get("legacy", signal, machine), ChatMachineOffline);
  await assert.rejects(chat.get("legacy", signal), ChatRequestError);
});

test("safe checkout error codes become actionable ChatRequestError messages without echoing unknown text", async t => {
  const machine = "a".repeat(32);
  const replies = [
    Response.json({ code: "checkout_not_configured" }, { status: 400 }),
    Response.json({ code: "checkout_connection_denied" }, { status: 404 }),
    Response.json({ code: "untrusted_detail", message: "secret-upstream-text" }, { status: 400 }),
  ];
  t.mock.method(globalThis, "fetch", async () => replies.shift());
  const chat = httpChat({ token: () => "bearer", machineIds: [machine] });
  const signal = new AbortController().signal;
  await assert.rejects(chat.create({ client: "codex", machineId: machine }, signal), error =>
    error instanceof ChatRequestError && error.status === 400 && error.code === "checkout_not_configured"
    && error.message.includes("does not have checkout access configured"));
  await assert.rejects(chat.create({ client: "codex", machineId: machine }, signal), error =>
    error instanceof ChatRequestError && error.status === 404 && error.code === "checkout_connection_denied"
    && error.message.includes("forge connection"));
  await assert.rejects(chat.create({ client: "codex", machineId: machine }, signal), error =>
    error instanceof ChatRequestError && error.status === 400 && error.code === undefined
    && error.message === "Chat request failed (400)");
});

test("cookie-session mode omits Authorization and sends same-origin credentials across requests and streams", async t => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, options) => {
    requests.push({
      url,
      credentials: options.credentials,
      authorization: options.headers.get("Authorization"),
      subscriber: options.headers.get("X-Forge-Subscriber-Token"),
    });
    if (url.includes("/stream")) return new Response('{"event":{"seq":"1","kind":"message"}}\n');
    return Response.json({});
  });

  const signal = new AbortController().signal;
  for (const chat of [
    httpChat({ baseURL: "/api/chat" }),
    httpChat({ baseURL: "/api/chat", token: () => "   ", subscriberToken: () => "" }),
  ]) {
    await chat.metadata(signal);
    await chat.create({ client: "codex", credentialSource: "account" }, signal);
    await chat.send("agent", "Hello", signal);
    for await (const event of chat.stream("agent", "0", signal)) assert.equal(event.seq, "1");
  }

  assert.equal(requests.length, 8);
  assert.ok(requests.every(req => req.credentials === "same-origin"));
  assert.ok(requests.every(req => req.authorization === null));
  assert.ok(requests.every(req => req.subscriber === null));
});

test("includeDefault false skips the default upstream and returns empty listings when no machines are configured", async t => {
  const machine = "a".repeat(32);
  const urls = [];
  t.mock.method(globalThis, "fetch", async url => {
    urls.push(url);
    if (url.endsWith("/agents")) return Response.json({ agents: [{ id: "paired" }] });
    return Response.json({ chats: [{ id: "paired" }] });
  });
  const signal = new AbortController().signal;

  const none = httpChat({ baseURL: "/api/chat", includeDefault: false, machineIds: [] });
  assert.deepEqual(await none.agents(signal), []);
  assert.deepEqual(await none.metadata(signal), []);
  assert.deepEqual(urls, []);

  const pairedOnly = httpChat({ baseURL: "/api/chat", includeDefault: false, machineIds: [machine] });
  assert.deepEqual(await pairedOnly.agents(signal), [{ id: "paired", machineId: machine }]);
  assert.deepEqual(await pairedOnly.metadata(signal), [{ id: "paired", machineId: machine }]);
  assert.deepEqual(urls, [
    `/api/chat/v1/chat-machines/${machine}/agents`,
    `/api/chat/v1/chat-machines/${machine}/chat-metadata`,
  ]);
});
