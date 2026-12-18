import assert from "node:assert/strict";
import { test } from "node:test";
import { canRetry, machineDisplayState, MachineSetupSession } from "../src/machine-setup.ts";

const firstId = "a".repeat(32);
const secondId = "b".repeat(32);

function enrollmentReply(machineId, enrollmentCode) {
  return Response.json({
    machineId, enrollmentCode, expiresAt: new Date(Date.now() + 60_000).toISOString(),
  });
}

test("a superseded poll cannot replace the retry result or enable client setup", { timeout: 5_000 }, async t => {
  const first = { machineId: firstId, name: "Builder", state: "offline" };
  const second = { machineId: secondId, name: "Reviewer", state: "connected" };
  const waiting = { ...first, state: "waiting" };
  const late = Promise.withResolvers();
  const fresh = Promise.withResolvers();
  let staleSignal;
  let polls = 0;
  t.mock.method(globalThis, "fetch", async (_url, { method, signal }) => {
    if (method === "POST") return enrollmentReply(first.machineId, "synthetic-code");
    if (++polls === 1) return Response.json({ machines: [first, second] });
    if (polls === 2) {
      staleSignal = signal;
      return late.promise;
    }
    return Response.json({ machines: [waiting, second] });
  });
  let state;
  const session = new MachineSetupSession("fixture-operator", update => {
    state = update;
    if (update.checked && update.enrollment) fresh.resolve();
  });
  t.after(() => session.dispose());

  await session.refresh();
  const stale = session.refresh();
  assert.equal(await session.retry(first.machineId), true);
  assert.ok(staleSignal.aborted);
  await fresh.promise;
  late.resolve(Response.json({ machines: [{ ...first, state: "connected" }, second] }));
  await stale;

  assert.equal(state.enrollment.material.enrollmentCode, "synthetic-code");
  assert.deepEqual(state.machines, [waiting, second]);
  assert.equal(session.connectedMachine(first.machineId), undefined);
  assert.deepEqual(session.connectedMachine(second.machineId), second);
});

test("redeeming an enrollment transitions through connecting to connected and keeps genuine disconnects distinct", { timeout: 5_000 }, async t => {
  const worker = { machineId: firstId, name: "Builder", state: "waiting" };
  let failList = false;
  let listed = false;
  let state;
  let waitChecked;
  t.mock.method(globalThis, "fetch", async (_url, { method }) => {
    if (method === "POST") {
      listed = true;
      return enrollmentReply(firstId, "synthetic-code-1");
    }
    if (failList) return Response.json({}, { status: 502 });
    return Response.json({ machines: listed ? [{ ...worker }] : [] });
  });
  const session = new MachineSetupSession("fixture-operator", update => {
    state = update;
    if (update.checked && !update.working && waitChecked) {
      const resolve = waitChecked;
      waitChecked = undefined;
      resolve();
    }
  });
  t.after(() => session.dispose());

  const firstPoll = new Promise(resolve => { waitChecked = resolve; });
  assert.equal(await session.create("Builder", []), true);
  await firstPoll;
  assert.equal(state.enrollment?.material.enrollmentCode, "synthetic-code-1");
  assert.equal(machineDisplayState(state.machines[0], state), "waiting");
  assert.equal(state.notice, undefined);

  worker.state = "offline";
  await session.refresh();
  assert.equal(state.enrollment, undefined);
  assert.deepEqual(state.connectingIds, [firstId]);
  assert.equal(machineDisplayState(state.machines[0], state), "connecting");
  assert.deepEqual(state.notice, { machineId: firstId, name: "Builder", state: "connecting" });
  assert.equal(canRetry(state.machines[0]), true);
  assert.equal(session.connectedMachine(firstId), undefined);

  failList = true;
  await session.refresh();
  assert.equal(machineDisplayState(state.machines[0], state), "unknown");
  failList = false;
  await session.refresh();
  assert.equal(machineDisplayState(state.machines[0], state), "connecting");
  assert.deepEqual(state.notice, { machineId: firstId, name: "Builder", state: "connecting" });

  worker.state = "connected";
  await session.refresh();
  assert.deepEqual(state.connectingIds, []);
  assert.equal(machineDisplayState(state.machines[0], state), "connected");
  assert.deepEqual(state.notice, { machineId: firstId, name: "Builder", state: "connected" });
  assert.equal(session.connectedMachine(firstId)?.machineId, firstId);

  worker.state = "offline";
  await session.refresh();
  assert.deepEqual(state.connectingIds, []);
  assert.equal(machineDisplayState(state.machines[0], state), "offline");
  assert.equal(state.notice, undefined);
  assert.equal(session.connectedMachine(firstId), undefined);
});

test("pre-existing offline machines stay disconnected while retry, revoke and sibling pairings manage connecting state", { timeout: 5_000 }, async t => {
  const machines = [{ machineId: firstId, name: "Builder", state: "offline" }];
  let state;
  let waitChecked;
  t.mock.method(globalThis, "fetch", async (url, { method }) => {
    if (method === "POST" && url.endsWith("/retry")) {
      machines[0].state = "waiting";
      return enrollmentReply(firstId, "synthetic-retry-code");
    }
    if (method === "POST") {
      machines.push({ machineId: secondId, name: "Reviewer", state: "waiting" });
      return enrollmentReply(secondId, "synthetic-second-code");
    }
    if (method === "DELETE") {
      machines[0].state = "revoked";
      return Response.json({});
    }
    return Response.json({ machines: machines.map(machine => ({ ...machine })) });
  });
  const session = new MachineSetupSession("fixture-operator", update => {
    state = update;
    if (update.checked && !update.working && waitChecked) {
      const resolve = waitChecked;
      waitChecked = undefined;
      resolve();
    }
  });
  t.after(() => session.dispose());

  await session.refresh();
  assert.equal(machineDisplayState(state.machines[0], state), "offline");
  assert.equal(state.notice, undefined);

  const afterRetry = new Promise(resolve => { waitChecked = resolve; });
  assert.equal(await session.retry(firstId), true);
  await afterRetry;
  machines[0].state = "offline";
  await session.refresh();
  assert.equal(machineDisplayState(state.machines[0], state), "connecting");
  assert.equal(state.enrollment, undefined);

  const afterSecond = new Promise(resolve => { waitChecked = resolve; });
  assert.equal(await session.create("Reviewer", []), true);
  await afterSecond;
  assert.equal(machineDisplayState(state.machines[0], state), "connecting");
  assert.equal(machineDisplayState(state.machines[1], state), "waiting");
  assert.equal(state.notice, undefined);

  machines[1].state = "expired";
  await session.refresh();
  assert.equal(state.enrollment, undefined);
  assert.deepEqual(state.connectingIds, [firstId]);
  assert.equal(machineDisplayState(state.machines[1], state), "expired");

  const afterRevoke = new Promise(resolve => { waitChecked = resolve; });
  assert.equal(await session.revoke(firstId), true);
  await afterRevoke;
  assert.deepEqual(state.connectingIds, []);
  assert.equal(machineDisplayState(state.machines[0], state), "revoked");
  assert.equal(state.notice, undefined);
});
