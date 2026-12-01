import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "node:http";
import { agentId, chatToken, operatorToken, startFixture } from "./fixture.mjs";

test("the gateway retains separate service authorization, including streams", async t => {
  const { url, management, chat } = await startFixture(t);
  const operator = { Authorization: `Bearer ${operatorToken}` };
  const chatAccess = { Authorization: `Bearer ${chatToken}` };
  const cases = [
    ["/api/management/v1/connections", {}, 401],
    ["/api/management/v1/connections", chatAccess, 401],
    ["/api/management/v1/connections", operator, 200],
    ["/api/chat/v1/chat-metadata", operator, 401],
    ["/api/chat/v1/chat-metadata", chatAccess, 200],
    [`/api/chat/v1/agents/${agentId}/stream?after=0`, {}, 401],
    [`/api/chat/v1/agents/${agentId}/stream?after=0`, operator, 401],
    ["/api/management/v1/chat-metadata", operator, 404],
    ["/api/chat/v1/connections", chatAccess, 404],
  ];
  for (const [path, headers, status] of cases) {
    const response = await fetch(url + path, {
      headers: { ...headers, Cookie: "private=value",
        "Grpc-Metadata-Authorization": chatAccess.Authorization, "X-Forge-Subscriber-Token": "proof" },
    });
    await response.body?.cancel();
    assert.equal(response.status, status, path);
  }
  assert.equal(management.requests.length, 3);
  assert.equal(chat.requests.length, 4);
  for (const { headers } of [...management.requests, ...chat.requests.filter(r => r.url === "/v1/chat-metadata")]) {
    assert.equal(headers["x-forge-subscriber-token"], undefined);
  }
  for (const { headers } of [...management.requests, ...chat.requests]) {
    assert.equal(headers.cookie, undefined);
    assert.equal(headers["grpc-metadata-authorization"], undefined);
  }
});

test("management receives the public origin and still rejects cross-origin changes", async t => {
  const { url, management } = await startFixture(t);
  const response = await fetch(url + "/api/management/v1/connections", {
    method: "POST",
    headers: {
      Authorization: `Bearer ${operatorToken}`,
      Origin: "https://other.example",
      "Content-Type": "application/json",
    },
    body: "{}",
  });
  await response.body?.cancel();
  assert.equal(response.status, 403);
  const [{ headers }] = management.requests;
  assert.equal(headers.origin, "https://other.example");
  assert.equal(headers.host, new URL(url).host);
  assert.deepEqual(management.attempts, []);
});

test("setup reaches the chat authorization boundary with the public origin and subscriber proof", async t => {
  const calls = [];
  const server = createServer((req, res) => {
    calls.push(req);
    const { authorization, origin, host } = req.headers;
    if (authorization !== `Bearer ${operatorToken}`) return res.writeHead(401).end();
    if (origin && new URL(origin).host !== host) return res.writeHead(403).end();
    res.writeHead(200).end("{}");
  });
  const { url } = await startFixture(t, { server });
  const path = "/api/setup/v1/clients/codex/sign-in/start";
  const headers = {
    Authorization: `Bearer ${operatorToken}`,
    Origin: url,
    "X-Forge-Subscriber-Token": "alice-proof",
    "X-Forge-Subscriber": "bob",
    "X-Forge-Operator": "true",
    "Grpc-Metadata-X-Forge-Subscriber": "bob",
    Cookie: "irrelevant=value",
  };
  for (const [extra, expected] of [
    [{ Authorization: "" }, 401], [{ Authorization: `Bearer ${chatToken}` }, 401],
    [{ Origin: "https://other.example" }, 403], [{}, 200],
  ]) {
    const reply = await fetch(url + path, { method: "POST", headers: { ...headers, ...extra } });
    assert.equal(reply.status, expected);
    await reply.body.cancel();
  }
  assert.equal(calls.length, 4);
  const last = calls.at(-1);
  assert.equal(last.url, "/v1/clients/codex/sign-in/start");
  assert.equal(last.headers.origin, url);
  assert.equal(last.headers.host, new URL(url).host);
  assert.equal(last.headers["x-forge-subscriber-token"], "alice-proof");
  for (const name of ["x-forge-subscriber", "x-forge-operator", "grpc-metadata-x-forge-subscriber", "cookie"]) {
    assert.equal(last.headers[name], undefined);
  }
});

test("the public gateway enforces the route and method allowlists before forwarding", async t => {
  const { url, chat, management } = await startFixture(t);
  const cases = [
    ["GET", "/api/chat/v1/agents/known/turns/1/output"],
    ["DELETE", "/api/chat/v1/agents/known"],
    ["GET", "/api/chat/v1/agents/invalid%2Fid"],
    ["POST", "/api/chat/v1/clients/gemini/sign-in/start"],
    ["GET", "/api/setup/v1/clients/codex/key"],
    ["POST", "/api/setup/v1/clients/unknown/sign-in/start"],
    ["GET", "/api/setup/v1/clients/codex/sign-in/cancel"],
    ["POST", "/api/setup/v1/agents/known/messages"],
    ["PUT", "/api/management/v1/clients/claude/key"],
  ];
  for (const [method, path] of cases) {
    const reply = await fetch(url + path, { method });
    assert.equal(reply.status, 404, method + " " + path);
    await reply.body.cancel();
  }
  assert.equal(chat.requests.length, 0);
  assert.equal(management.requests.length, 0);
});
