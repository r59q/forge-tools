import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, request } from "node:http";
import { text } from "node:stream/consumers";
import { test } from "node:test";
import { chatToken, operatorToken, startFixture, subscriberToken } from "./fixture.mjs";

const machines = "/v1/machines";
const machine = machines + "/0123456789abcdef0123456789abcdef";
const prefix = "/api/setup";

test("machine management forwards only the caller bearer to Chat", async t => {
  const calls = [];
  const publicURL = "https://sinterguild.example.test:8443";
  const server = createServer(async (req, res) => {
    const body = await text(req);
    calls.push({ path: req.url, method: req.method, headers: req.headers, body });
    const enrollment = { machineId: machine.split("/").at(-1), enrollmentCode: "synthetic-code", expiresAt: new Date().toISOString() };
    const response = req.method === "POST" ? enrollment : {};
    res.writeHead(req.headers.authorization === "Bearer " + operatorToken ? 200 : 401).end(JSON.stringify(response));
  });
  const { url, management } = await startFixture(t, { server }, publicURL);
  for (const [method, path, body] of [
    ["POST", machines, '{"name":"Builder"}'], ["GET", machines],
    ["PUT", machines + "/default", '{"name":"Built-in server"}'], ["DELETE", machines + "/default"],
    ["POST", machine + "/retry"], ["DELETE", machine],
  ]) {
    for (const token of ["", chatToken, subscriberToken, operatorToken]) {
      const headers = {
        "Content-Type": "application/json", Origin: url,
        "X-Forge-Subscriber-Token": subscriberToken, "X-Forge-Operator": "true",
        "Grpc-Metadata-Authorization": "Bearer " + operatorToken,
      };
      if (token) headers.Authorization = "Bearer " + token;
      const reply = await fetch(url + prefix + path, { method, headers, body });
      assert.equal(reply.status, token === operatorToken ? 200 : 401);
      assert.equal(reply.headers.get("cache-control"), "no-store");
      const response = await reply.json();
      if (token === operatorToken && method === "POST") {
        assert.equal(response.enrollmentCode, "synthetic-code");
        assert.equal(response.instructions.sinterGuildUrl, publicURL);
        assert.ok(!response.instructions.compose.includes("synthetic-code"));
      }
      const last = calls.at(-1);
      assert.equal(last.path, path);
      assert.equal(last.method, method);
      assert.equal(last.body, body ?? "");
      assert.equal(last.headers.origin, url);
      assert.equal(last.headers.authorization, headers.Authorization);
      for (const name of ["x-forge-subscriber-token", "x-forge-operator", "grpc-metadata-authorization"]) {
        assert.equal(last.headers[name], undefined);
      }
    }
  }
  assert.equal(management.requests.length, 0);
});

test("worker exchange, unrelated paths, queries and methods stay outside the gateway", async t => {
  const { url, chat, management } = await startFixture(t);
  for (const [method, path] of [
    ["POST", "/api/setup/v1/machine-enrollments/exchange"],
    ["POST", "/api/chat/v1/machine-enrollments/exchange"],
    ["POST", "/api/management/v1/machine-enrollments/exchange"],
    ["POST", "/api/chat" + machines], ["GET", "/api/management" + machines],
    ["GET", prefix + machine], ["PUT", prefix + machines], ["HEAD", prefix + machines],
    ["DELETE", prefix + machines + "/invalid"], ["POST", prefix + machine + "/retry/extra"],
    ["POST", prefix + machines + "/default/retry"], ["GET", prefix + machines + "/default"],
    ["POST", prefix + machine + "/%72etry"], ["POST", prefix + machine + "/./retry"],
    ["POST", prefix + machine + "/retry?"], ["GET", prefix + machines + "?code=fixture-code"],
  ]) {
    const req = request(url, { method, path });
    req.end();
    const [reply] = await once(req, "response");
    assert.equal(reply.statusCode, 404);
    assert.equal(reply.headers.location, undefined);
    assert.equal(await text(reply), "");
  }
  assert.equal(chat.requests.length, 0);
  assert.equal(management.requests.length, 0);
});
