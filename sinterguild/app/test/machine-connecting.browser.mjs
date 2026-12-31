import assert from "node:assert/strict";
import { test } from "node:test";
import { subscriberToken } from "./fixture.mjs";
import { assertPrivate } from "./journey-enrollment.mjs";
import { action, assertCopy, endpoint, openApp, operatorRequest, routePairings } from "./machine-setup-fixture.mjs";

const first = "a".repeat(32);
const second = "b".repeat(32);
const initialCode = "fixture-initial-connecting-code";
const retryCode = "fixture-retry-connecting-code";

function enrollment(machineId, enrollmentCode) {
  return {
    machineId,
    enrollmentCode,
    expiresAt: new Date(Date.now() + 600_000).toISOString(),
    instructions: {
      compose: "services:\n  worker:\n    image: fixture/sinterguild-worker\n",
      commands: "docker compose up -d\n",
      prerequisites: ["Install Docker with Compose."],
      sinterGuildUrl: "https://sinterguild.example/",
    },
  };
}

test("redeeming an enrollment shows non-error connecting feedback, allows retry, and transitions cleanly to connected and disconnected",
  { timeout: 25_000 }, async t => {
    const { page, urls, diagnostics } = await openApp(t);
    const worker = { machineId: first, name: "Build worker", state: "waiting" };
    let created = false;
    await routePairings(page, async route => {
      const { method, path } = await operatorRequest(route);
      if (method === "GET") return route.fulfill({ json: { machines: created ? [worker] : [] } });
      if (method === "POST" && path === endpoint) {
        created = true;
        return route.fulfill({ json: enrollment(first, initialCode) });
      }
      if (method === "POST") {
        worker.state = "waiting";
        return route.fulfill({ json: enrollment(first, retryCode) });
      }
      return route.fulfill({ json: {} });
    });

    await action(page, "Next: Machines").click();
    await page.getByLabel("Machine name").fill("Build worker");
    await action(page, "Generate instructions").click();
    const row = page.getByRole("region", { name: "Build worker", exact: true });
    await row.getByText("Waiting for machine", { exact: true }).waitFor();
    await assertCopy(page, "Enrollment code", "Copy enrollment code", initialCode);

    worker.state = "offline";
    await assertConnecting(page, row, "Build worker");

    await action(row, "Retry pairing").click();
    await assertCopy(page, "Enrollment code", "Copy enrollment code", retryCode);
    await row.getByText("Waiting for machine", { exact: true }).waitFor();
    assert.equal(await page.getByText("Enrollment succeeded for Build worker", { exact: true }).count(), 0);

    worker.state = "offline";
    await assertConnecting(page, row, "Build worker");

    worker.state = "connected";
    await row.getByText("Connected", { exact: true }).waitFor();
    await page.getByRole("status").getByText("Build worker connected", { exact: true }).waitFor();
    await action(row, "Open client setup").waitFor();
    assert.equal(await action(row, "Retry pairing").count(), 0);

    worker.state = "offline";
    await row.getByText("Disconnected", { exact: true }).waitFor();
    assert.equal(await page.getByText("Build worker connected", { exact: true }).count(), 0);
    assert.equal(await action(row, "Open client setup").count(), 0);
    await action(row, "Retry pairing").waitFor();
    await action(row, "Revoke pairing").waitFor();

    await assertPrivate(page, [...urls, ...diagnostics], initialCode, retryCode, subscriberToken);
  });

test("pre-existing offline machines stay disconnected while a newly enrolled machine can be revoked while connecting",
  { timeout: 25_000 }, async t => {
    const { page, urls, diagnostics } = await openApp(t);
    const machines = [{ machineId: second, name: "Existing worker", state: "offline" }];
    await routePairings(page, async route => {
      const { method, path } = await operatorRequest(route);
      if (method === "GET") return route.fulfill({ json: { machines } });
      if (method === "POST" && path === endpoint) {
        machines.push({ machineId: first, name: "New worker", state: "waiting" });
        return route.fulfill({ json: enrollment(first, initialCode) });
      }
      const target = machines.find(({ machineId }) => path.endsWith(machineId));
      if (method === "DELETE" && target) target.state = "revoked";
      return route.fulfill({ json: {} });
    });

    await action(page, "Next: Machines").click();
    const existing = page.getByRole("region", { name: "Existing worker", exact: true });
    await existing.getByText("Disconnected", { exact: true }).waitFor();

    await page.getByLabel("Machine name").fill("New worker");
    await action(page, "Generate instructions").click();
    const fresh = page.getByRole("region", { name: "New worker", exact: true });
    await fresh.getByText("Waiting for machine", { exact: true }).waitFor();

    machines[1].state = "offline";
    await assertConnecting(page, fresh, "New worker");
    await existing.getByText("Disconnected", { exact: true }).waitFor();

    await action(fresh, "Revoke pairing").click();
    const dialog = page.getByRole("dialog", { name: "Revoke pairing for New worker?" });
    await action(dialog, "Revoke pairing").click();
    await fresh.getByText("Pairing revoked", { exact: true }).waitFor();
    assert.equal(await page.getByText("Enrollment succeeded for New worker", { exact: true }).count(), 0);
    await assertPrivate(page, [...urls, ...diagnostics], initialCode, subscriberToken);
  });

async function assertConnecting(page, row, name) {
  const badge = row.locator('[data-slot="badge"]', { hasText: "Connecting" });
  await badge.waitFor();
  assert.ok(await badge.evaluate(el => el.classList.contains("bg-pending-surface") && !el.classList.contains("bg-error-surface")));
  const notice = page.locator('[data-slot="alert"][role="status"]', { hasText: `Enrollment succeeded for ${name}` });
  await notice.waitFor();
  assert.ok(await notice.evaluate(el => el.classList.contains("bg-pending-surface") && !el.classList.contains("bg-error-surface")));
  assert.equal(await row.getByText("Disconnected", { exact: true }).count(), 0);
  assert.equal(await row.getByRole("alert").count(), 0);
  assert.equal(await page.getByLabel("Enrollment code").count(), 0);
  assert.equal(await action(row, "Open client setup").count(), 0);
  await action(row, "Retry pairing").waitFor();
  await action(row, "Revoke pairing").waitFor();
}
