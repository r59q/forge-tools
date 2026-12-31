import { ChatRequestError, defaultMachine, isPairedMachineId } from "../../../forge-chat/frontend/src/index.js";
import type { ChatMachine, ChatProvider, ChatReadiness, NewAgent } from "../../../forge-chat/frontend/src/index.js";
import { readyClients } from "./client-status.js";
import { parseMachineSpecs } from "./machine-specs.js";
import type { MachineSelectionCandidate } from "./machine-specs.js";
import { requestAuth } from "./request-auth.js";
import { SetupAPI, SetupError, setupDenied } from "./setup-api.js";

const configured = { id: defaultMachine, label: "Configured Agents" };
const stale = "This client or billing method is no longer ready. Refresh machine readiness.";
const noCheckoutAccess =
  "This machine has no checkout access configured. Pair a machine with forge connection access to create repository chats.";

/** Read the chat-visible directory, with support for older configured-upstream services. */
export async function chatMachines(token?: string, signal?: AbortSignal): Promise<ChatMachine[]> {
  const timeout = AbortSignal.timeout(10_000);
  const scope = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const { headers, credentials } = requestAuth(token);
  const response = await fetch("/api/chat/v1/chat-machines", {
    headers, signal: scope, cache: "no-store", credentials, redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    if (response.status === 404) return [configured];
    throw new ChatRequestError(response.status);
  }
  const { machines } = await response.json() as { machines?: Record<string, unknown>[] };
  if (!Array.isArray(machines)) throw new Error("Invalid chat machine listing");
  const targets = parseChatTargets(machines);
  const repeated = duplicateLabels(targets);
  return [...targets.values()].map(machine => repeated.has(machine.label)
    ? { ...machine, label: `${machine.label} · ${machine.id}` }
    : machine);
}

function parseChatTargets(machines: Record<string, unknown>[]): Map<string, ChatMachine> {
  const targets = new Map<string, ChatMachine>();
  for (const { machineId, name, connectionIds, specs } of machines) {
    if (typeof name !== "string" || !name.trim()) continue;
    const label = name.trim();
    const parsedSpecs = parseMachineSpecs(specs);
    if (machineId === defaultMachine) {
      targets.set(defaultMachine, parsedSpecs ? { id: defaultMachine, label, specs: parsedSpecs } : { id: defaultMachine, label });
    } else if (isPairedMachineId(machineId)) {
      const scopeIds = parseConnectionIds(connectionIds);
      const entry: ChatMachine = { id: machineId, label };
      if (scopeIds) entry.connectionIds = scopeIds;
      if (parsedSpecs) entry.specs = parsedSpecs;
      targets.set(machineId, entry);
    }
  }
  return targets;
}

function duplicateLabels(targets: Map<string, ChatMachine>): Set<string> {
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const { label } of targets.values()) {
    if (seen.has(label)) repeated.add(label);
    seen.add(label);
  }
  return repeated;
}

function parseConnectionIds(value: unknown): string[] | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.filter((id): id is string => typeof id === "string" && id.trim().length > 0);
}

/** Explain why the selected machine cannot check out repositories or the chosen connection. */
export function checkoutAccessProblem(machine: ChatMachine | undefined, sourceId?: string): string | undefined {
  if (!machine || machine.id === defaultMachine || machine.connectionIds === undefined) return undefined;
  if (!machine.connectionIds.length) return noCheckoutAccess;
  if (sourceId && !machine.connectionIds.includes(sourceId)) {
    return `This machine does not have checkout access to connection ${sourceId}. Choose another machine or pair one with access to this connection.`;
  }
  return undefined;
}

/** Read shared and subscriber or session-user billing choices for the selected machine. */
export async function chatReadiness(
  token: string | undefined, machineId: string, signal: AbortSignal, subscriber?: string,
): Promise<ChatReadiness> {
  const api = new SetupAPI(token, signal, machineId);
  const sessionMode = !token?.trim();
  const accountProof: string | boolean | undefined = sessionMode ? true : subscriber?.trim() || undefined;
  const [shared, account] = await Promise.allSettled([api.listing(), accountProof ? api.listing(accountProof) : []]);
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

/** Decision returned by the auto-select machine pre-prompt endpoint. */
export interface MachineSelectionResult {
  machineId: string;
  reason: string;
}

/** Input passed to the server-side auto-select machine pre-prompt endpoint. */
export interface MachineSelectionInput {
  prompt: string;
  repository?: string;
  customInstructions?: string;
  candidates: readonly MachineSelectionCandidate[];
}

/** Run the pre-prompt on Forge Chat to pick the best eligible machine for a task. */
export async function selectChatMachine(
  token: string | undefined,
  subscriber: string | undefined,
  input: MachineSelectionInput,
  signal: AbortSignal,
): Promise<MachineSelectionResult> {
  const timeout = AbortSignal.timeout(45_000);
  const scope = AbortSignal.any([signal, timeout]);
  const { headers, credentials } = requestAuth(token, token?.trim() ? subscriber : undefined);
  headers.set("Content-Type", "application/json");
  const response = await fetch("/api/chat/v1/chat-machines/select", {
    method: "POST",
    headers,
    body: JSON.stringify({
      prompt: input.prompt,
      repository: input.repository ?? "",
      customInstructions: input.customInstructions ?? "",
      candidates: input.candidates.map(({ machineId, name, client, credentialSource, model }) => ({
        machineId, name, client, credentialSource, model,
      })),
    }),
    signal: scope,
    cache: "no-store",
    credentials,
    redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    throw new ChatRequestError(response.status);
  }
  const data = await response.json() as { machineId?: unknown; reason?: unknown };
  if (typeof data?.machineId !== "string" || !data.machineId.trim()) {
    throw new Error("Invalid machine selection response");
  }
  const reason = typeof data.reason === "string" && data.reason.trim()
    ? data.reason.trim()
    : "Selected automatically based on machine specs.";
  return { machineId: data.machineId, reason };
}

/** Recheck the chosen billing method on the same machine before creating the session. */
export function checkedCreate(
  provider: ChatProvider, token?: string, subscriber?: string, machines?: readonly ChatMachine[],
): ChatProvider["create"] {
  return async (spec, signal) => {
    const sessionMode = !token?.trim();
    const account = spec.credentialSource === "account";
    if (account && !sessionMode && !subscriber) throw new Error(stale);
    const problem = knownCheckoutProblem(spec, machines);
    if (problem) throw new Error(problem);
    const api = new SetupAPI(token, signal, spec.machineId);
    try {
      let accountArg: string | boolean | undefined;
      if (account) accountArg = sessionMode ? true : subscriber;
      const statuses = await api.listing(accountArg);
      const choices = account ? readyClients([], statuses) : readyClients(statuses, []);
      if (!choices.some(({ client, credentialSource }) => client === spec.client && credentialSource === spec.credentialSource)) {
        throw new Error(stale);
      }
      return await provider.create(spec, signal);
    } catch (error) {
      throw translateCreateError(error, spec);
    }
  };
}

function knownCheckoutProblem(spec: NewAgent, machines?: readonly ChatMachine[]): string | undefined {
  if (!machines || spec.workspace?.kind !== "checkout" || !("source" in spec.workspace.repository)) return undefined;
  const machine = machines.find(({ id }) => id === spec.machineId);
  return checkoutAccessProblem(machine, spec.workspace.repository.source);
}

function translateCreateError(error: unknown, spec: NewAgent): unknown {
  if (error instanceof ChatRequestError && (error.code === "checkout_not_configured" || error.code === "checkout_connection_denied")) {
    return error;
  }
  if (setupDenied(error) || error instanceof ChatRequestError && [403, 409, 412, 422].includes(error.status)) {
    return new Error(stale);
  }
  if (error instanceof ChatRequestError && spec.workspace?.kind === "checkout" && isPairedMachineId(spec.machineId)) {
    if (error.status === 400) {
      return new Error(
        "Could not create the chat on this machine (400). Check that the machine has checkout access to this repository’s forge connection and that any model or effort options are valid.",
      );
    }
    if (error.status === 404) {
      return new Error(
        "Could not check out this repository on the selected machine (404). Check that the repository exists and this machine has checkout access to its forge connection.",
      );
    }
  }
  return error;
}
