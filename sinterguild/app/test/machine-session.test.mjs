import assert from "node:assert/strict";
import { test } from "node:test";
import { MachineSetupSession } from "../src/machine-setup.ts";

test("a superseded poll cannot replace the retry result or enable client setup", { timeout: 5_000 }, async t => {
  const first = { machineId: "a".repeat(32), name: "Builder", state: "offline" };
  const second = { machineId: "b".repeat(32), name: "Reviewer", state: "connected" };
  const waiting = { ...first, state: "waiting" };
  const late = Promise.withResolvers();
  const fresh = Promise.withResolvers();
  let staleSignal;
  let polls = 0;
  t.mock.method(globalThis, "fetch", async (_url, { method, signal }) => {
    if (method === "POST") return Response.json({
      machineId: first.machineId, enrollmentCode: "synthetic-code", expiresAt: new Date(Date.now() + 60_000).toISOString(),
    });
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
