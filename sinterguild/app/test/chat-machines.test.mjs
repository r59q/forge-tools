import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, request } from "node:http";
import { text } from "node:stream/consumers";
import { test } from "node:test";
import { chatToken, operatorToken, startFixture, subscriberToken } from "./fixture.mjs";

const directory = "/v1/chat-machines";
const first = "a".repeat(32);
const second = "b".repeat(32);

function machineRoutePath(id, operation) {
  if (!operation) return directory;
  if (operation === "/select") return directory + operation;
  return directory + "/" + id + operation;
}

test("machine routes retain the destination and forward only the appropriate browser authority", async t => {
  const calls = [];
  const server = createServer((req, res) => {
    calls.push(req);
    res.end(req.url);
  });
  const { url, management } = await startFixture(t, { server });
  for (const id of [first, second, "default"]) {
    for (const [prefix, method, operation, proof] of [
      ["setup", "GET", "", false], ["chat", "GET", "", false],
      ["chat", "POST", "/select", true],
      ["setup", "GET", "/clients?source=account", true], ["setup", "POST", "/clients/codex/sign-in/start", true],
      ["setup", "GET", "/clients/codex/sign-in", true], ["setup", "POST", "/clients/codex/sign-in/cancel", true],
      ["setup", "POST", "/clients/codex/sign-in/sign-out", true], ["setup", "PUT", "/clients/gemini/key", true],
      ["setup", "DELETE", "/clients/gemini/key", true], ["setup", "PUT", "/clients/gemini/source", true],
      ["setup", "POST", "/clients/gemini/key/verify", true],
      ["setup", "POST", "/clients/agy/key/verify", true], ["setup", "PUT", "/clients/agy/key", true],
      ["setup", "DELETE", "/clients/agy/key", true], ["setup", "PUT", "/clients/agy/source", true],
      ["setup", "POST", "/clients/agy/sign-in/start", true], ["setup", "GET", "/clients/agy/sign-in", true],
      ["setup", "POST", "/clients/agy/sign-in/cancel", true], ["setup", "POST", "/clients/agy/sign-in/sign-out", true],
      ["setup", "GET", "/cli", false], ["setup", "POST", "/cli/codex/update", false], ["setup", "DELETE", "/cli/codex", false],
      ["chat", "GET", "/agents", true], ["chat", "POST", "/agents", true], ["chat", "GET", "/agents/same", true],
      ["chat", "GET", "/agents/same/events?after=2&limit=1", true], ["chat", "GET", "/agents/same/stream?after=4", true],
      ["chat", "POST", "/agents/same/messages", true], ["chat", "POST", "/agents/same/inputs/q", true],
      ["chat", "POST", "/agents/same/stop", true], ["chat", "GET", "/chat-metadata", false],
      ["chat", "PATCH", "/chat-metadata/same", false],
    ]) {
      const path = machineRoutePath(id, operation);
      const bearer = prefix === "setup" ? operatorToken : chatToken;
      const headers = {
        Authorization: "Bearer " + bearer, "X-Forge-Subscriber-Token": subscriberToken, Origin: url,
        "X-Forge-Subscriber": "spoofed", "X-Forge-Operator": "true", Cookie: "private=value",
        "Grpc-Metadata-Authorization": "Bearer " + operatorToken,
      };
      const reply = await fetch(url + "/api/" + prefix + path, { method, headers });
      assert.equal(reply.status, 200);
      assert.equal(reply.headers.get("cache-control"), "no-store");
      assert.equal(await reply.text(), path);
      const last = calls.at(-1);
      assert.equal(last.method, method);
      assert.equal(last.headers.origin, url);
      assert.equal(last.headers.authorization, headers.Authorization);
      assert.equal(last.headers["x-forge-subscriber-token"], proof ? subscriberToken : undefined);
      for (const name of ["x-forge-subscriber", "x-forge-operator", "grpc-metadata-authorization", "cookie"]) {
        assert.equal(last.headers[name], undefined);
      }
    }
  }
  assert.equal(management.requests.length, 0);
});

test("qualified addresses cannot widen the gateway allowlist", async t => {
  const { url, chat, management } = await startFixture(t);
  const scope = directory + "/" + first;
  for (const [prefix, method, path] of [
    ["chat", "GET", directory + "?token=private"], ["setup", "POST", directory],
    ["chat", "GET", directory + "/select"], ["setup", "POST", directory + "/select"],
    ["chat", "POST", directory + "/select?extra=1"],
    ["management", "GET", directory], ["chat", "GET", directory + "/invalid/agents"],
    ["chat", "GET", scope + "/../default/agents"], ["chat", "GET", scope + "/%61gents"],
    ["chat", "GET", scope + "//agents"], ["chat", "GET", scope + "/agents/bad%2Fid"],
    ["chat", "GET", scope + "/v1/agents"], ["chat", "DELETE", scope + "/agents/same"],
    ["chat", "GET", scope + "/agents/same/turns/3/output"], ["chat", "HEAD", scope + "/agents"],
    ["setup", "POST", scope + "/agents"], ["chat", "GET", scope + "/clients"],
    ["setup", "POST", scope + "/machine-enrollments/exchange"], ["setup", "POST", scope + "/subscriber-invites"],
    ["setup", "POST", scope + "/clients/other/sign-in/start"], ["setup", "GET", scope + "/clients/codex/key"],
    ["setup", "GET", scope + "/clients/agy/key"], ["setup", "POST", scope + "/clients/agy/sign-in"],
    ["chat", "POST", scope + "/clients/agy/sign-in/start"], ["setup", "POST", scope + "/clients/agy-extra/sign-in/start"],
    ["chat", "GET", scope + "/cli"], ["chat", "POST", scope + "/cli/codex/update"],
    ["setup", "GET", scope + "/cli?extra=1"], ["setup", "POST", scope + "/cli/unknown/update"],
    ["setup", "DELETE", scope + "/cli/unknown"],
  ]) {
    const req = request(url, { method, path: "/api/" + prefix + path });
    req.end();
    const [reply] = await once(req, "response");
    assert.equal(reply.statusCode, 404, path);
    assert.equal(await text(reply), "");
  }
  assert.equal(chat.requests.length, 0);
  assert.equal(management.requests.length, 0);
});

test("disconnecting a resumed machine stream cancels its request to Chat", { timeout: 5000 }, async t => {
  const path = directory + "/" + second + "/agents/same/stream?after=17";
  const stopped = Promise.withResolvers();
  const server = createServer((req, res) => {
    assert.equal(req.url, path);
    res.on("close", stopped.resolve);
    res.writeHead(200, { "Content-Type": "application/x-ndjson" });
    res.write('{"event":{"seq":"18"}}\n');
  });
  const { url } = await startFixture(t, { server });
  const req = request(url + "/api/chat" + path, { headers: { Authorization: "Bearer " + chatToken } });
  req.end();
  const [reply] = await once(req, "response");
  const [record] = await once(reply, "data");
  assert.equal(record.toString(), '{"event":{"seq":"18"}}\n');
  reply.destroy();
  await stopped.promise;
});
