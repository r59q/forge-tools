import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { request } from "node:https";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { join } from "node:path";

const {
  AGENTS_VOLUME_TEST_DIR: work,
  AGENTS_VOLUME_TEST_PORT: port,
  SINTER_HOSTNAME_PRIMARY: host,
  FORGE_CHAT_TOKEN: chat,
  FORGE_BROKER_KEY: brokerKey,
} = process.env;
export const origin = "https://" + host;
export const deviceCode = "PAIR-CODE";
const gitAuthorization = Buffer.from("x-access-token:volume-test-forge-credential").toString("base64");
const secrets = new Set([brokerKey, encodeURIComponent(brokerKey), gitAuthorization]);

export function rememberSecret(secret) {
  assert(typeof secret === "string" && secret.length > 12, "Missing generated credential");
  secrets.add(secret);
}

export function assertRedacted(text, location, permitted = "") {
  const inspected = permitted ? text.replace(permitted, "") : text;
  assert(!/volume-test-(operator|chat|agents|delegation|subscriber-|broker-admin|connector-proxy-credential|forge-credential|placeholder-)|synthetic-native-|codex-synthetic-saved|client-credential|ABCD-EFGH|PAIR-CODE/.test(inspected)
    && ![...secrets].some(secret => inspected.includes(secret)), "Fixture secret appeared in " + location);
}

function send(method, path, { token = chat, proof, body, headers = {}, timeout = 8_000 } = {}) {
  const payload = body === undefined ? undefined : JSON.stringify(body);
  const fields = { Host: host, Origin: origin, ...headers };
  if (token) fields.Authorization = "Bearer " + token;
  if (proof) fields["X-Forge-Subscriber-Token"] = proof;
  if (payload) {
    fields["Content-Type"] = "application/json";
    fields["Content-Length"] = Buffer.byteLength(payload);
  }
  return new Promise((resolve, reject) => {
    const req = request({
      method, path, host: "127.0.0.1", port, servername: host,
      headers: fields, ca: readFileSync(join(work, "tls", "cert.pem")), agent: false,
      signal: AbortSignal.timeout(timeout),
    });
    req.on("response", resolve);
    req.on("error", reject);
    req.on("upgrade", (_reply, socket) => {
      socket.destroy();
      reject(new Error("Revoked machine unexpectedly upgraded its connection"));
    });
    req.end(payload);
  });
}

export async function exchange(method, path, options = {}) {
  const reply = await send(method, path, options);
  const chunks = [];
  for await (const chunk of reply) chunks.push(chunk);
  const text = Buffer.concat(chunks).toString();
  const expected = [options.status ?? 200].flat();
  assert(expected.includes(reply.statusCode),
    method + " " + path + " returned HTTP " + reply.statusCode + ", expected " + expected.join(" or "));
  // Only an authorized enrollment reply or a pending device login may carry
  // its respective one-time code.
  const value = reply.headers["content-type"]?.startsWith("application/json") && text ? JSON.parse(text) : undefined;
  const permitted = options.enrollment ? value?.enrollmentCode
    : options.pending && value?.phase === "pending" ? deviceCode : "";
  if (options.enrollment) rememberSecret(permitted);
  assertRedacted(text, method + " " + path, permitted);
  return value;
}

export async function waitFor(label, check) {
  for (let attempt = 0; attempt < 60; attempt++) {
    // A worker can take a moment to register or an in-flight turn to settle.
    if (await check()) return;
    await delay(500);
  }
  throw new Error("Timed out waiting for " + label);
}

export async function withTranscript(path, after, proof, use) {
  const reply = await send("GET", path + "/stream?after=" + after, { proof, timeout: 35_000 });
  const reader = createInterface({ input: reply, crlfDelay: Infinity });
  try {
    assert.equal(reply.statusCode, 200, "Open transcript");
    assert.match(reply.headers["content-type"], /^application\/x-ndjson/);
    const lines = reader[Symbol.asyncIterator]();
    const events = [];
    async function until(predicate) {
      while (true) {
        const { value, done } = await lines.next();
        assert(!done, "Transcript closed before the expected event");
        assertRedacted(value, "streamed transcript");
        const { event } = JSON.parse(value);
        const previous = events.at(-1)?.seq ?? after;
        assert.equal(BigInt(event.seq), BigInt(previous) + 1n, "Transcript sequence");
        events.push(event);
        if (predicate(event)) return event;
      }
    }
    return await use(until, events);
  } finally {
    reader.close();
    reply.destroy();
  }
}
