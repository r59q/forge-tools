import assert from "node:assert/strict";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer, request } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import {
  adminCookie,
  adminUser,
  chatGatewayToken,
  chatToken,
  createUpstreamMock,
  disabledCookie,
  expiredCookie,
  listen,
  machineId,
  managementGatewayToken,
  memberCookie,
  memberUser,
  operatorToken,
  revokedCookie,
  spoofedHeaders,
  startAuthGateway,
  usersToken,
} from "./auth-fixture.mjs";

const memberAllowed = [
  ["GET", "/api/chat/v1/chat-metadata"],
  ["GET", "/api/chat/v1/chat-machines"],
  ["GET", "/api/chat/v1/repositories"],
  ["POST", "/api/chat/v1/agents", '{"prompt":"hi"}'],
  ["POST", "/api/chat/v1/subscriber-invites/redeem", '{"inviteCode":"c"}'],
  ["GET", "/api/setup/v1/chat-machines"],
  ["GET", "/api/setup/v1/clients"],
  ["GET", "/api/setup/v1/clients?source=account"],
  ["GET", "/api/setup/v1/chat-machines/default/clients?source=account"],
  ["POST", "/api/setup/v1/subscriber-invites/redeem", '{"inviteCode":"c"}'],
];

const memberForbidden = [
  ["GET", "/api/management/v1/connections"],
  ["POST", "/api/management/v1/connections"],
  ["GET", "/api/management/v1/repositories"],
  ["GET", "/api/setup/v1/machines"],
  ["POST", "/api/setup/v1/machines"],
  ["PUT", "/api/setup/v1/machines/default"],
  ["DELETE", "/api/setup/v1/machines/default"],
  ["DELETE", `/api/setup/v1/machines/${machineId}`],
  ["POST", `/api/setup/v1/machines/${machineId}/retry`],
  ["POST", "/api/setup/v1/subscribers"],
  ["POST", "/api/setup/v1/subscriber-invites"],
  ["GET", "/api/setup/v1/clients/codex/sign-in"],
  ["POST", "/api/setup/v1/clients/codex/sign-in/start"],
  ["POST", "/api/setup/v1/clients/codex/sign-in/cancel"],
  ["POST", "/api/setup/v1/clients/codex/sign-in/sign-out"],
  ["POST", "/api/setup/v1/clients/claude/key/verify"],
  ["PUT", "/api/setup/v1/clients/claude/key"],
  ["DELETE", "/api/setup/v1/clients/claude/key"],
  ["PUT", "/api/setup/v1/clients/claude/source"],
  ["PUT", `/api/setup/v1/chat-machines/${machineId}/clients/codex/key`],
];

function assertCleanUpstreamHeaders(headers) {
  assert.equal(headers.cookie, undefined);
  assert.equal(headers["x-forge-operator"], undefined);
  assert.equal(headers["x-forge-subscriber"], undefined);
  assert.equal(headers["grpc-metadata-authorization"], undefined);
  assert.equal(headers["grpc-metadata-x-forge-user-id"], undefined);
  assert.equal(headers["grpc-metadata-x-forge-user-role"], undefined);
}

test("admin session cookies resolve via forge-users and inject gateway identity headers without cookies", async t => {
  const { url, users, management, chat } = await startAuthGateway(t);
  const headers = {
    Cookie: `other=1; forge_users_session=${adminCookie}`,
    Origin: url,
    "Sec-Fetch-Site": "same-origin",
    "X-Forge-Subscriber-Token": "stale-subscriber-proof",
    ...spoofedHeaders,
  };

  const mgmtReply = await fetch(url + "/api/management/v1/connections", {
    method: "POST",
    headers: { ...headers, "Content-Type": "application/json" },
    body: '{"name":"work"}',
  });
  assert.equal(mgmtReply.status, 200);
  assert.deepEqual(await mgmtReply.json(), {
    ok: true, method: "POST", url: "/v1/connections", userId: adminUser.id, role: "admin",
  });
  assert.equal(management.requests[0].headers.authorization, `Bearer ${managementGatewayToken}`);
  assert.equal(management.requests[0].headers["x-forge-user-id"], adminUser.id);
  assert.equal(management.requests[0].headers["x-forge-user-role"], "admin");
  assert.equal(management.requests[0].headers["x-forge-subscriber-token"], undefined);
  assert.equal(management.requests[0].headers.origin, url);
  assert.equal(management.requests[0].headers.host, new URL(url).host);
  assert.equal(management.requests[0].body, '{"name":"work"}');
  assertCleanUpstreamHeaders(management.requests[0].headers);

  for (const [method, path, body] of [
    ["GET", "/api/setup/v1/machines"],
    ["POST", "/api/setup/v1/machines", '{"name":"Builder"}'],
    ["POST", `/api/setup/v1/machines/${machineId}/retry`],
    ["POST", "/api/setup/v1/subscribers", "{}"],
    ["PUT", "/api/setup/v1/clients/codex/key", '{"key":"k"}'],
    ["GET", "/api/chat/v1/chat-metadata"],
  ]) {
    const reply = await fetch(url + path, { method, headers, body });
    assert.equal(reply.status, 200, `${method} ${path}`);
    const data = await reply.json();
    if (path.endsWith("/machines") && method === "POST") assert.ok(data.instructions);
    const forwarded = chat.requests.at(-1);
    assert.equal(forwarded.headers.authorization, `Bearer ${chatGatewayToken}`);
    assert.equal(forwarded.headers["x-forge-user-id"], adminUser.id);
    assert.equal(forwarded.headers["x-forge-user-role"], "admin");
    assert.equal(forwarded.headers["x-forge-subscriber-token"], undefined);
    assertCleanUpstreamHeaders(forwarded.headers);
  }
  const resolves = users.requests.filter(r => r.url === "/v1/sessions:resolve");
  assert.equal(resolves.length, 7);
  assert.equal(resolves[0].headers.authorization, `Bearer ${usersToken}`);
  assert.equal(resolves[0].headers.cookie, undefined);
});

test("member sessions access chat and client readiness, stream NDJSON incrementally, and get 403 on operator routes", async t => {
  const { url, management, chat } = await startAuthGateway(t);
  const headers = { Cookie: `forge_users_session=${memberCookie}`, Origin: url, "Sec-Fetch-Site": "same-origin", ...spoofedHeaders };

  for (const [method, path, body] of memberAllowed) {
    const reply = await fetch(url + path, { method, headers, body });
    assert.equal(reply.status, 200, `${method} ${path}`);
    await reply.json();
    const last = chat.requests.at(-1);
    assert.equal(last.headers.authorization, `Bearer ${chatGatewayToken}`);
    assert.equal(last.headers["x-forge-user-id"], memberUser.id);
    assert.equal(last.headers["x-forge-user-role"], "member");
    assertCleanUpstreamHeaders(last.headers);
  }

  const abort = new AbortController();
  const streamReply = await fetch(url + "/api/chat/v1/agents/agent-1/stream?after=0", { headers, signal: abort.signal });
  assert.equal(streamReply.status, 200);
  assert.equal(streamReply.headers.get("content-type"), "application/x-ndjson");
  const reader = streamReply.body.getReader();
  assert.equal(new TextDecoder().decode((await reader.read()).value), '{"event":{"seq":"1","text":"first"}}\n');
  chat.streams[0].res.write('{"event":{"seq":"2","text":"second"}}\n');
  assert.equal(new TextDecoder().decode((await reader.read()).value), '{"event":{"seq":"2","text":"second"}}\n');
  const streamClosed = once(chat.streams[0].res, "close");
  abort.abort();
  await reader.cancel().catch(() => {});
  await streamClosed;

  const chatCountBefore = chat.requests.length;
  for (const [method, path] of memberForbidden) {
    const reply = await fetch(url + path, { method, headers });
    assert.equal(reply.status, 403, `${method} ${path}`);
    assert.equal(reply.headers.get("cache-control"), "no-store");
    await reply.body?.cancel();
  }
  assert.equal(management.requests.length, 0);
  assert.equal(chat.requests.length, chatCountBefore);
});

test("invalid, expired, revoked, duplicate, or failing sessions fail closed and non-auth redirects remain 502", async t => {
  const { url, users, management, chat } = await startAuthGateway(t);
  for (const cookie of [
    `forge_users_session=${expiredCookie}`,
    `forge_users_session=${revokedCookie}`,
    `forge_users_session=${disabledCookie}`,
    "forge_users_session=",
    `forge_users_session=${adminCookie}; forge_users_session=${memberCookie}`,
  ]) {
    const reply = await fetch(url + "/api/chat/v1/chat-metadata", { headers: { Cookie: cookie } });
    assert.equal(reply.status, 401, cookie);
    await reply.body?.cancel();
  }

  for (const [mode, expected] of [["disabled-in-200", 401], ["302", 502], ["bad-json", 502], ["bad-role", 502], ["500", 503]]) {
    users.setResolveMode(mode);
    const reply = await fetch(url + "/api/management/v1/connections", { headers: { Cookie: `forge_users_session=${adminCookie}` } });
    assert.equal(reply.status, expected, mode);
    await reply.body?.cancel();
  }
  assert.equal(management.requests.length, 0);
  assert.equal(chat.requests.length, 0);

  users.setResolveMode("");
  management.setMode("redirect");
  const redir = await fetch(url + "/api/management/v1/connections", {
    redirect: "manual",
    headers: { Cookie: `forge_users_session=${adminCookie}` },
  });
  assert.equal(redir.status, 502);
  assert.equal(redir.headers.get("location"), null);
  assert.deepEqual(redir.headers.getSetCookie(), []);
  await redir.body?.cancel();
});

test("file-backed secrets reread on rotation and missing secrets fail closed with 503", async t => {
  const dir = await mkdtemp(join(tmpdir(), "sinterguild-auth-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const usersFile = join(dir, "users-token");
  const mgmtFile = join(dir, "mgmt-gateway");
  await Promise.all([writeFile(usersFile, `${usersToken}\n`), writeFile(mgmtFile, "rotated-mgmt-1\n")]);

  const { url, management } = await startAuthGateway(t, {
    serverOptions: {
      usersCookieName: "custom_session",
      usersToken: undefined,
      usersTokenFile: usersFile,
      managementGatewayToken: undefined,
      managementGatewayTokenFile: mgmtFile,
      chatGatewayToken: undefined,
    },
  });

  const cookie = { Cookie: `custom_session=${adminCookie}` };
  const first = await fetch(url + "/api/management/v1/connections", { headers: cookie });
  assert.equal(first.status, 200);
  await first.json();
  assert.equal(management.requests.at(-1).headers.authorization, "Bearer rotated-mgmt-1");

  await writeFile(mgmtFile, "rotated-mgmt-2\n");
  const second = await fetch(url + "/api/management/v1/connections", { headers: cookie });
  assert.equal(second.status, 200);
  await second.json();
  assert.equal(management.requests.at(-1).headers.authorization, "Bearer rotated-mgmt-2");

  // Unconfigured chat gateway token and removed management token file both fail closed with 503.
  const noChatToken = await fetch(url + "/api/chat/v1/chat-metadata", { headers: cookie });
  assert.equal(noChatToken.status, 503);
  await noChatToken.body?.cancel();
  await rm(mgmtFile);
  const missingMgmt = await fetch(url + "/api/management/v1/connections", { headers: cookie });
  assert.equal(missingMgmt.status, 503);
  await missingMgmt.body?.cancel();
});

test("bearer passthrough, startup resilience, and worker ingress remain strictly isolated from cookies", async t => {
  const chat = createUpstreamMock();
  const upgrades = [];
  chat.server.on("upgrade", (req, peer) => {
    upgrades.push(req.headers);
    peer.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n" +
      "Sec-WebSocket-Protocol: forge-agents-h2-v1\r\nSec-WebSocket-Accept: accept-token\r\n\r\n");
    peer.end();
  });
  const { url, users } = await startAuthGateway(t, { chat });

  // Explicit bearer passthrough bypasses forge-users even when a session cookie is present.
  const bearerReply = await fetch(url + "/api/chat/v1/agents", {
    headers: {
      Authorization: `Bearer ${chatToken}`,
      Cookie: `forge_users_session=${adminCookie}`,
      "X-Forge-Subscriber-Token": "sub-proof",
      ...spoofedHeaders,
    },
  });
  assert.equal(bearerReply.status, 200);
  await bearerReply.json();
  assert.equal(users.requests.length, 0);
  assert.equal(chat.requests[0].headers.authorization, `Bearer ${chatToken}`);
  assert.equal(chat.requests[0].headers["x-forge-subscriber-token"], "sub-proof");
  assert.equal(chat.requests[0].headers["x-forge-user-id"], undefined);
  assertCleanUpstreamHeaders(chat.requests[0].headers);

  // Worker exchange and WebSocket upgrade stay isolated from cookies and forge-users.
  const exchangeReply = await fetch(url + "/api/worker/v1/machine-enrollments/exchange", {
    method: "POST",
    headers: { Cookie: `forge_users_session=${adminCookie}`, Authorization: "Bearer ignored", ...spoofedHeaders },
    body: '{"enrollmentCode":"e1"}',
  });
  assert.equal(exchangeReply.status, 200);
  await exchangeReply.json();
  assert.equal(chat.requests.at(-1).headers.authorization, undefined);
  assertCleanUpstreamHeaders(chat.requests.at(-1).headers);

  const wsReq = request(`${url}/api/worker/v1/machines/${machineId}/connect`, {
    headers: {
      upgrade: "websocket", connection: "Upgrade", "sec-websocket-protocol": "forge-agents-h2-v1",
      "sec-websocket-version": "13", "sec-websocket-key": "dGhlIHNhbXBsZSBub25jZQ==",
      authorization: "Bearer synthetic-machine", cookie: `forge_users_session=${adminCookie}`, ...spoofedHeaders,
    },
  });
  const upgraded = once(wsReq, "upgrade");
  wsReq.end();
  const [, socket] = await upgraded;
  socket.destroy();
  assert.equal(upgrades.length, 1);
  assert.equal(upgrades[0].authorization, "Bearer synthetic-machine");
  assertCleanUpstreamHeaders(upgrades[0]);
  assert.equal(users.requests.length, 0);

  // Startup resilience: unreachable forge-users fails cookie auth with 503 while bearer passthrough succeeds.
  const dead = createServer();
  const deadURL = await listen(t, dead);
  dead.close();
  const resilientMgmt = createUpstreamMock();
  const resilient = await startAuthGateway(t, { usersURL: deadURL, management: resilientMgmt });
  const cookieDown = await fetch(resilient.url + "/api/management/v1/connections", {
    headers: { Cookie: `forge_users_session=${adminCookie}` },
  });
  assert.equal(cookieDown.status, 503);
  await cookieDown.body?.cancel();
  assert.equal(resilientMgmt.requests.length, 0);
  const authDown = await fetch(resilient.url + "/api/auth/status");
  assert.equal(authDown.status, 502);
  await authDown.body?.cancel();
  const bearerUp = await fetch(resilient.url + "/api/management/v1/connections", {
    headers: { Authorization: `Bearer ${operatorToken}` },
  });
  assert.equal(bearerUp.status, 200);
  await bearerUp.json();
});
