import assert from "node:assert/strict";
import { test } from "node:test";
import { MachineAPI } from "../dist/web/sinterguild/app/src/machine-api.js";

const machineId = "a".repeat(32);
const expiresAt = "2026-01-01T10:00:00Z";
const enrollmentCode = "fixture-private-enrollment-code";
const enrollment = { machineId, expiresAt, enrollmentCode };
const instructions = {
  compose: "services: {}",
  commands: "docker compose up -d",
  prerequisites: ["Install Docker Compose."],
  sinterGuildUrl: "https://sinterguild.example/",
};

test("enrollment accepts the base response and the generated instructions extension", async t => {
  const replies = [enrollment, { ...enrollment, instructions }];
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers.get("authorization"), options.body]);
    assert.equal(options.cache, "no-store");
    return Response.json(replies.shift());
  });
  const api = new MachineAPI("operator", new AbortController().signal);
  const parsed = { ...enrollment, expiresAt: Date.parse(expiresAt) };
  assert.deepEqual(await api.create("Builder"), { ...parsed, instructions: undefined });
  assert.deepEqual(await api.retry(machineId), { ...parsed, instructions });
  assert.deepEqual(calls, [
    ["/api/setup/v1/machines", "POST", "Bearer operator", '{"name":"Builder"}'],
    [`/api/setup/v1/machines/${machineId}/retry`, "POST", "Bearer operator", undefined],
  ]);
});

test("a retry validates the response identity and keeps the code separate from copyable instructions", async t => {
  const replies = [
    { ...enrollment, machineId: "b".repeat(32) },
    { ...enrollment, instructions: { ...instructions, sinterGuildUrl: `https://example.test/${enrollmentCode}` } },
    { ...enrollment, instructions: { ...instructions, commands: `docker compose up # ${enrollmentCode}` } },
  ];
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(replies.shift()));
  const api = new MachineAPI("operator", new AbortController().signal);
  await assert.rejects(api.retry("invalid/extra"), /^Error: Invalid machine ID$/);
  assert.equal(fetch.mock.callCount(), 0);
  await assert.rejects(api.retry(machineId), /^Error: Mismatched machine ID$/);
  await assert.rejects(api.retry(machineId), /^Error: Invalid SinterGuild URL$/);
  await assert.rejects(api.retry(machineId), /^Error: Invalid machine instructions$/);
});
