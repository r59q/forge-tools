import { ChatRequestError, defaultMachine, isPairedMachineId } from "../../../forge-chat/frontend/src/index.js";
import type { ChatMachine, ChatProvider, ChatReadiness } from "../../../forge-chat/frontend/src/index.js";
import { readyClients } from "./client-status.js";
import { SetupAPI, SetupError, setupDenied } from "./setup-api.js";

const configured = { id: defaultMachine, label: "Configured Agents" };
const stale = "This client or billing method is no longer ready. Refresh machine readiness.";

/** Read the chat-visible directory, with support for older configured-upstream services. */
export async function chatMachines(token: string, signal?: AbortSignal): Promise<ChatMachine[]> {
  const timeout = AbortSignal.timeout(10_000);
  const scope = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const response = await fetch("/api/chat/v1/chat-machines", {
    headers: { Authorization: `Bearer ${token}` }, signal: scope, cache: "no-store", credentials: "omit", redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    if (response.status === 404) return [configured];
    throw new ChatRequestError(response.status);
  }
  const { machines } = await response.json() as { machines?: Record<string, unknown>[] };
  if (!Array.isArray(machines)) throw new Error("Invalid chat machine listing");
  const targets = new Map([[defaultMachine, configured]]);
  for (const { machineId, name } of machines) {
    if (isPairedMachineId(machineId) && typeof name === "string" && name.trim()) {
      targets.set(machineId, { id: machineId, label: name });
    }
  }
  const names = new Set<string>();
  const repeated = new Set<string>();
  for (const { label } of targets.values()) {
    if (names.has(label)) repeated.add(label);
    names.add(label);
  }
  return [...targets.values()].map(machine => repeated.has(machine.label)
    ? { ...machine, label: `${machine.label} · ${machine.id}` }
    : machine);
}

/** Read shared and subscriber billing choices for the selected machine. */
export async function chatReadiness(token: string, machineId: string, signal: AbortSignal, subscriber?: string): Promise<ChatReadiness> {
  const api = new SetupAPI(token, signal, machineId);
  const [shared, account] = await Promise.allSettled([api.listing(), subscriber ? api.listing(subscriber) : []]);
  const clients = readyClients(shared.status === "fulfilled" ? shared.value : [], account.status === "fulfilled" ? account.value : []);
  const failed = [shared, account].filter(result => result.status === "rejected");
  if (failed.some(({ reason }) => reason instanceof SetupError && reason.offline)) {
    return { clients: [], message: "This machine is offline. Refresh readiness after it reconnects." };
  }
  if (failed.length) return { clients, message: "Some client readiness checks failed. Refresh readiness or open client setup." };
  const message = clients.length ? "Ready clients for this machine" : "Set up an agent client on this machine to create a chat.";
  return { clients, message };
}

/** Verify subscriber proof on a reachable chat destination. */
export async function acceptChatSubscriber(
  token: string, subscriber: string, machines: readonly string[], signal?: AbortSignal,
): Promise<boolean> {
  let failure: unknown;
  for (const machineId of new Set(machines)) {
    try {
      await new SetupAPI(token, signal, machineId).listing(subscriber);
      return true;
    } catch (error) {
      signal?.throwIfAborted();
      if (setupDenied(error)) return false;
      // Chat verifies subscriber proof before checking for a live machine connection.
      if (error instanceof SetupError && error.offline) return true;
      failure = error;
    }
  }
  throw failure;
}

/** Recheck the chosen billing method on the same machine before creating the session. */
export function checkedCreate(provider: ChatProvider, token: string, subscriber?: string): ChatProvider["create"] {
  return async (spec, signal) => {
    const account = spec.credentialSource === "account";
    if (account && !subscriber) throw new Error(stale);
    const api = new SetupAPI(token, signal, spec.machineId);
    try {
      const statuses = await api.listing(account ? subscriber : undefined);
      const choices = account ? readyClients([], statuses) : readyClients(statuses, []);
      if (!choices.some(({ client, credentialSource }) => client === spec.client && credentialSource === spec.credentialSource)) {
        throw new Error(stale);
      }
      return await provider.create(spec, signal);
    } catch (error) {
      if (setupDenied(error) || error instanceof ChatRequestError && [403, 409, 412, 422].includes(error.status)) throw new Error(stale);
      throw error;
    }
  };
}
