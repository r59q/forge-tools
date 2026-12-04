import assert from "node:assert/strict";
import { test } from "node:test";
import { once } from "node:events";
import { createServer, request } from "node:http";
import { text } from "node:stream/consumers";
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

const invites = "/v1/subscriber-invites";
const redeem = `${invites}/redeem`;
const inviteCode = "fixture-invite-code";
const subscriberToken = "fixture-enrolled-subscriber";
const redirectCode = "fixture-redirect-code";
const createBody = { subscriberId: "fixture-subscriber" };
const redeemBody = { inviteCode };
const identityAssertions = {
  "X-Forge-Operator": "true",
  "X-Forge-Subscriber": createBody.subscriberId,
  "Grpc-Metadata-X-Forge-Operator": "true",
  "Grpc-Metadata-X-Forge-Subscriber": createBody.subscriberId,
};

function enrollmentFixture() {
  const calls = [];
  const server = createServer(async (req, res) => {
    const body = await text(req);
    calls.push({ method: req.method, path: req.url, body, headers: req.headers });
    const { authorization, origin, host, "sec-fetch-site": site } = req.headers;
    const tokens = req.url === invites ? [operatorToken] : [operatorToken, chatToken];
    if (!tokens.some(token => authorization === `Bearer ${token}`)) return res.writeHead(401).end();
    if (origin !== `http://${host}` || site === "cross-site") return res.writeHead(403).end();
    if (body === JSON.stringify({ inviteCode: redirectCode })) {
      return res.writeHead(307, { Location: `${redeem}?inviteCode=${redirectCode}` }).end();
    }
    const result = req.url === invites ? { inviteCode } : { subscriberToken };
    res.writeHead(200, { "Content-Type": "application/json", "Cache-Control": "public, max-age=60" });
    res.end(JSON.stringify(result));
  });
  return { calls, server };
}

function enroll(url, path, body, token, headers = {}) {
  return fetch(url + path, {
    method: "POST",
    redirect: "manual",
    headers: {
      "Content-Type": "application/json",
      Origin: url,
      "Sec-Fetch-Site": "same-origin",
      Authorization: `Bearer ${token}`,
      ...identityAssertions,
      ...headers,
    },
    body: JSON.stringify(body),
  });
}

function expectNoEnrollmentLogs(t) {
  const logs = ["debug", "log", "info", "warn", "error"].map(name => t.mock.method(console, name, () => {}));
  t.after(() => {
    for (const log of logs) assert.equal(log.mock.callCount(), 0);
  });
}

test("enrollment forwards the exact POST paths, JSON bodies, and caller bearers", async t => {
  const { url, chat, management } = await startFixture(t, enrollmentFixture());
  expectNoEnrollmentLogs(t);
  const cases = [
    ["setup", invites, createBody, operatorToken, { inviteCode }],
    ["setup", redeem, redeemBody, operatorToken, { subscriberToken }],
    ["chat", redeem, redeemBody, chatToken, { subscriberToken }],
  ];
  for (const [prefix, path, body, token, result] of cases) {
    const publicURL = `${url}/api/${prefix}${path}`;
    const reply = await enroll(url, `/api/${prefix}${path}`, body, token);
    assert.equal(reply.status, 200);
    assert.equal(reply.url, publicURL);
    assert.equal(reply.headers.get("content-type"), "application/json");
    assert.equal(reply.headers.get("cache-control"), "no-store");
    assert.equal(reply.headers.get("location"), null);
    assert.deepEqual(await reply.json(), result);
  }
  const forwarded = chat.calls.map(({ method, path, body, headers }) => [method, path, body, headers.authorization]);
  assert.deepEqual(forwarded, cases.map(([, path, body, token]) => ["POST", path, JSON.stringify(body), `Bearer ${token}`]));
  for (const { headers } of chat.calls) {
    assert.equal(headers.host, new URL(url).host);
    assert.equal(headers.origin, url);
    assert.equal(headers["sec-fetch-site"], "same-origin");
    for (const name of Object.keys(identityAssertions)) assert.equal(headers[name.toLowerCase()], undefined);
  }
  assert.equal(management.requests.length, 0);
});

test("enrollment leaves authorization and same-origin checks to chat and suppresses redirects", async t => {
  const { url, chat } = await startFixture(t, enrollmentFixture());
  expectNoEnrollmentLogs(t);
  const cases = [
    [invites, createBody, chatToken, { Authorization: "" }, 401],
    [invites, createBody, chatToken, {}, 401],
    [redeem, redeemBody, operatorToken, { Origin: "https://other.example" }, 403],
    [redeem, redeemBody, operatorToken, { "Sec-Fetch-Site": "cross-site" }, 403],
    [redeem, { inviteCode: redirectCode }, operatorToken, {}, 502],
  ];
  for (const [path, body, token, headers, status] of cases) {
    const reply = await enroll(url, `/api/setup${path}`, body, token, headers);
    assert.equal(reply.status, status);
    assert.equal(reply.headers.get("cache-control"), "no-store");
    assert.equal(reply.headers.get("location"), null);
    assert.equal(await reply.text(), status === 502 ? "Service unavailable" : "");
  }
  assert.equal(chat.calls.length, cases.length);
  assert.equal(chat.calls[0].headers.authorization, undefined);
  assert.equal(chat.calls[2].headers.origin, "https://other.example");
  assert.equal(chat.calls[3].headers["sec-fetch-site"], "cross-site");
});

test("enrollment rejects methods, path variants, sibling routes, and query strings", async t => {
  const { url, chat, management } = await startFixture(t, enrollmentFixture());
  const setupInvite = `/api/setup${invites}`;
  const setupRedeem = `/api/setup${redeem}`;
  const chatRedeem = `/api/chat${redeem}`;
  const cases = [
    ["GET", setupInvite],
    ["PUT", setupRedeem],
    ["DELETE", chatRedeem],
    ["POST", `/api/chat${invites}`],
    ["POST", `${setupInvite}/`],
    ["POST", `${setupInvite}-extra`],
    ["POST", `${setupInvite}/revoke`],
    ["POST", `${chatRedeem}/extra`],
    ["POST", `${setupInvite}/%72edeem`],
    ["POST", `${setupInvite}/./redeem`],
    ["POST", `${setupInvite}?subscriberId=fixture-subscriber`],
    ["POST", `${setupRedeem}?`],
    ["POST", `${chatRedeem}?inviteCode=${inviteCode}`],
  ];
  for (const [method, path] of cases) {
    // Send the raw path so the client preserves dot segments and empty queries.
    const req = request(url, { method, path });
    req.end();
    const [reply] = await once(req, "response");
    assert.equal(reply.statusCode, 404, `${method} ${path}`);
    assert.equal(await text(reply), "");
  }
  assert.equal(chat.calls.length, 0);
  assert.equal(management.requests.length, 0);
});
