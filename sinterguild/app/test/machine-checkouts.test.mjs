import assert from "node:assert/strict";
import { test } from "node:test";
import { ChatRequestError, defaultMachine } from "../../../forge-chat/frontend/src/index.ts";
import { chatMachines, chatReadiness, checkedCreate, checkoutAccessProblem } from "../src/chat-machines.ts";
import { ClientSetupSession } from "../src/client-setup.ts";
import { listCheckoutChoices } from "../src/machine-checkouts.ts";

const machineA = "a".repeat(32);
const machineB = "b".repeat(32);

test("chatMachines retains paired connectionIds and checkoutAccessProblem reports missing access", async t => {
  t.mock.method(globalThis, "fetch", async () => Response.json({
    machines: [
      { machineId: defaultMachine, name: "Configured Agents", state: "configured", connectionIds: [] },
      { machineId: machineA, name: "No Checkouts", state: "connected", connectionIds: [] },
      { machineId: machineB, name: "Scoped", state: "connected", connectionIds: ["conn-1"] },
    ],
  }));
  const list = await chatMachines("chat-token");
  assert.deepEqual(list, [
    { id: defaultMachine, label: "Configured Agents" },
    { id: machineA, label: "No Checkouts", connectionIds: [] },
    { id: machineB, label: "Scoped", connectionIds: ["conn-1"] },
  ]);
  assert.equal(checkoutAccessProblem(list[0], "conn-1"), undefined);
  assert.match(checkoutAccessProblem(list[1]), /no checkout access configured/i);
  assert.match(checkoutAccessProblem(list[1], "conn-1"), /no checkout access configured/i);
  assert.equal(checkoutAccessProblem(list[2], "conn-1"), undefined);
  assert.match(checkoutAccessProblem(list[2], "conn-2"), /connection conn-2/);
  assert.equal(checkoutAccessProblem({ id: machineA, label: "Legacy" }, "conn-1"), undefined);
});

test("chatMachines returns an empty list when no machines have been enabled", async t => {
  t.mock.method(globalThis, "fetch", async () => Response.json({ machines: [] }));
  assert.deepEqual(await chatMachines("chat-token"), []);
});

test("checkedCreate surfaces actionable checkout errors instead of opaque 400 or 404", async t => {
  const ready = {
    clients: [{ client: "codex", source: "account", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: true }],
  };
  let calls = 0;
  t.mock.method(globalThis, "fetch", async () => {
    calls++;
    return Response.json(ready);
  });
  const spec = {
    machineId: machineA, client: "codex", credentialSource: "account",
    workspace: { kind: "checkout", repository: { source: "conn-2", path: "org/repo" } },
  };
  const provider = failure => ({ create: async () => { throw failure; } });
  const signal = new AbortController().signal;

  const blocked = checkedCreate(provider(new Error("should not reach provider")), "chat", "sub", [
    { id: machineA, label: "No Checkouts", connectionIds: [] },
  ]);
  await assert.rejects(blocked(spec, signal), /no checkout access configured/i);
  assert.equal(calls, 0);

  const coded400 = checkedCreate(provider(new ChatRequestError(400, "checkout_not_configured")), "chat", "sub");
  await assert.rejects(coded400(spec, signal), /does not have checkout access configured/i);

  const coded404 = checkedCreate(provider(new ChatRequestError(404, "checkout_connection_denied")), "chat", "sub");
  await assert.rejects(coded404(spec, signal), /repository’s forge connection/i);

  const opaque400 = checkedCreate(provider(new ChatRequestError(400)), "chat", "sub");
  await assert.rejects(opaque400(spec, signal), /Could not create the chat on this machine \(400\)/);

  const opaque404 = checkedCreate(provider(new ChatRequestError(404)), "chat", "sub");
  await assert.rejects(opaque404(spec, signal), /Could not check out this repository on the selected machine \(404\)/);
});

test("readiness checks never request source=account before a subscriber is connected", async t => {
  const urls = [];
  t.mock.method(globalThis, "fetch", async url => {
    urls.push(String(url));
    return Response.json({
      clients: [{ client: "codex", source: "saved", state: "ready", deploymentKey: false, canSaveKey: true, canSignIn: true }],
    });
  });

  await chatReadiness("chat-token", machineA, new AbortController().signal);
  await chatReadiness("chat-token", machineA, new AbortController().signal, "   ");
  const setup = new ClientSetupSession({ operator: "op-token", machineId: machineA }, () => {});
  t.after(() => setup.dispose());
  await setup.refresh();

  assert.equal(urls.length, 3);
  assert.ok(urls.every(url => url === `/api/setup/v1/chat-machines/${machineA}/clients`));
});

test("listCheckoutChoices reports whether the machine checkout proxy is configured", async t => {
  const replies = [
    { configured: true, machineCheckoutProxyConfigured: false, connections: [{ id: "gh", name: "GitHub", status: "ok" }] },
    { configured: true, machineCheckoutProxyConfigured: true, connections: [{ id: "gh", name: "GitHub", status: "ok" }] },
    { configured: true, connections: [{ id: "gh", status: "ok" }] },
  ];
  t.mock.method(globalThis, "fetch", async () => Response.json(replies.shift()));
  const signal = new AbortController().signal;

  assert.deepEqual(await listCheckoutChoices("op", signal), {
    choices: [{ id: "gh", label: "GitHub · gh" }], proxyConfigured: false,
  });
  assert.deepEqual(await listCheckoutChoices("op", signal), {
    choices: [{ id: "gh", label: "GitHub · gh" }], proxyConfigured: true,
  });
  assert.deepEqual(await listCheckoutChoices("op", signal), {
    choices: [{ id: "gh", label: "gh" }], proxyConfigured: undefined,
  });
});
