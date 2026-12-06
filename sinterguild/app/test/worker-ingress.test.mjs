import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, request } from "node:http";
import { text } from "node:stream/consumers";
import { test } from "node:test";
import { startFixture } from "./fixture.mjs";

const exchange = "/api/worker/v1/machine-enrollments/exchange";
const connect = "/api/worker/v1/machines/" + "a".repeat(32) + "/connect";
const protocol = "forge-agents-h2-v1";
const headers = {
  upgrade: "websocket", connection: "Upgrade", "sec-websocket-protocol": protocol,
  "sec-websocket-version": "13", "sec-websocket-key": "dGhlIHNhbXBsZSBub25jZQ==",
  authorization: "Bearer synthetic-machine", cookie: "private", "x-forge-subscriber-token": "browser",
};

test("public worker enrollment forwards only the body proof to the exchange endpoint", async t => {
  const calls = [];
  const grant = { checkoutProxyUrl: "https://proxy.example.test", checkoutToken: "synthetic-fetch-only" };
  const server = createServer(async (req, res) => {
    calls.push({ path: req.url, body: await text(req), headers: req.headers });
    res.writeHead(200).end(JSON.stringify(grant));
  });
  const { url } = await startFixture(t, { server });
  const body = '{"enrollmentCode":"synthetic-code"}';
  const reply = await fetch(url + exchange, { method: "POST", body, headers: { authorization: headers.authorization } });
  assert.equal(reply.status, 200);
  assert.equal(reply.headers.get("cache-control"), "no-store");
  assert.deepEqual(await reply.json(), grant);
  for (const [method, path] of [["GET", exchange], ["POST", exchange + "?code=x"], ["POST", exchange + "/"], ["GET", connect],
    ["GET", "/api/worker/v1/machines"], ["GET", "/api/worker/v1/agents"]]) {
    const response = await fetch(url + path, { method });
    assert.equal(response.status, 404);
    await response.body.cancel();
  }
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/v1/machine-enrollments/exchange");
  assert.equal(calls[0].body, body);
  assert.equal(calls[0].headers.authorization, undefined);
});

test("worker upgrade relays bidirectional bytes and tears down the upstream peer", { timeout: 5000 }, async t => {
  const server = createServer();
  const closed = Promise.withResolvers();
  server.on("upgrade", (req, peer) => {
    assert.equal(req.url, connect.slice("/api/worker".length));
    assert.equal(req.headers.authorization, headers.authorization);
    assert.equal(req.headers.cookie, undefined);
    assert.equal(req.headers["x-forge-subscriber-token"], undefined);
    peer.once("close", closed.resolve);
    peer.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n" +
      `Sec-WebSocket-Protocol: ${protocol}\r\nSec-WebSocket-Accept: test-accept\r\nX-Private: secret\r\n\r\n`);
    peer.pipe(peer);
  });
  const { url } = await startFixture(t, { server });
  const req = request(url + connect, { headers });
  const upgrade = once(req, "upgrade");
  req.end();
  const [reply, socket] = await upgrade;
  assert.equal(reply.headers["sec-websocket-accept"], "test-accept");
  assert.equal(reply.headers["x-private"], undefined);
  const bytes = Buffer.from([0, 1, 200, 255]);
  const echo = once(socket, "data");
  socket.write(bytes);
  assert.deepEqual((await echo)[0], bytes);
  socket.destroy();
  await closed.promise;
});

test("worker upgrades reject unapproved paths, methods, protocols and invalid credentials", async t => {
  const server = createServer();
  let attempts = 0;
  server.on("upgrade", (_req, peer) => {
    attempts++;
    peer.end("HTTP/1.1 401 Unauthorized\r\nContent-Length: 7\r\n\r\nprivate");
  });
  const { url } = await startFixture(t, { server });
  for (const [path, method, subprotocol, code] of [
    [connect, "GET", protocol, 401], [connect, "GET", "other", 400],
    [connect, "POST", protocol, 404], [connect + "?token=private", "GET", protocol, 404],
    [connect.replace("/worker/", "/setup/"), "GET", protocol, 404], ["/api/worker/v1/agents", "GET", protocol, 404],
  ]) {
    const req = request(url + path, { method, headers: { ...headers, "sec-websocket-protocol": subprotocol } });
    req.end();
    const [reply] = await once(req, "response");
    assert.equal(reply.statusCode, code);
    assert.equal(await text(reply), "");
  }
  assert.equal(attempts, 1);
});
