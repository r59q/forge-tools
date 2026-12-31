import { isPairedMachineId } from "../../../forge-chat/frontend/src/index.js";
import { clientLabels } from "./client-status.js";
import type { Client } from "./client-status.js";
import { defaultMachineId } from "./machine-api.js";
import { requestAuth } from "./request-auth.js";

/** Installed version and runtime update status for one CLI on a machine. */
export interface ClientCLIStatus {
  client: Client;
  version: string;
  bundledVersion?: string;
  managed: boolean;
  updating: boolean;
  canUpdate: boolean;
  error?: string;
}

const supportedClients = new Set<string>(Object.keys(clientLabels));

/** Return the human-readable provider name for a CLI client identifier. */
export function cliDisplayName(client: Client): string {
  return clientLabels[client];
}

/** Format a CLI version string consistently for display. */
export function cliVersionLabel(version: string): string {
  const trimmed = version.trim();
  if (!trimmed) return "Version unknown";
  return /^v?\d/.test(trimmed) && !trimmed.startsWith("v") ? `v${trimmed}` : trimmed;
}

/** Parse and validate one CLI status record returned by Forge Chat. */
export function parseClientCLI(raw: unknown): ClientCLIStatus | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const item = raw as Record<string, unknown>;
  if (typeof item.client !== "string" || !supportedClients.has(item.client)) return undefined;
  const version = typeof item.version === "string" ? item.version.trim().slice(0, 64) : "";
  const bundled = typeof item.bundledVersion === "string" && item.bundledVersion.trim()
    ? item.bundledVersion.trim().slice(0, 64)
    : undefined;
  const error = typeof item.error === "string" && item.error.trim()
    ? item.error.trim().slice(0, 240)
    : undefined;
  return {
    client: item.client as Client,
    version,
    ...(bundled ? { bundledVersion: bundled } : {}),
    managed: item.managed === true,
    updating: item.updating === true,
    canUpdate: item.canUpdate === true,
    ...(error ? { error } : {}),
  };
}

/** Parse a CLI listing payload into validated status entries. */
export function parseClientCLIList(raw: unknown): ClientCLIStatus[] {
  if (!raw || typeof raw !== "object") return [];
  const clients = (raw as { clients?: unknown }).clients;
  if (!Array.isArray(clients)) return [];
  return clients.map(parseClientCLI).filter((item): item is ClientCLIStatus => item !== undefined);
}

function cliBasePath(machineId?: string): string {
  if (!machineId) return "/api/setup/v1/cli";
  if (machineId !== defaultMachineId && !isPairedMachineId(machineId)) throw new Error("Invalid machine ID");
  return `/api/setup/v1/chat-machines/${machineId}/cli`;
}

/** Fetch installed CLI versions for a machine, returning undefined if the host does not support CLI management. */
export async function listMachineCLIs(
  operator: string | undefined,
  machineId: string | undefined,
  signal: AbortSignal,
): Promise<ClientCLIStatus[] | undefined> {
  const scope = AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
  const { headers, credentials } = requestAuth(operator);
  const response = await fetch(cliBasePath(machineId), {
    headers, signal: scope, cache: "no-store", credentials, redirect: "error",
  });
  if (response.status === 404 || response.status === 501) {
    await response.body?.cancel();
    return undefined;
  }
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error(`Could not load provider CLI versions (${response.status}).`);
  }
  return parseClientCLIList(await response.json());
}

/** Trigger an asynchronous CLI update for one provider on a machine. */
export async function updateMachineCLI(
  operator: string | undefined,
  machineId: string | undefined,
  client: Client,
  signal: AbortSignal,
): Promise<ClientCLIStatus> {
  const scope = AbortSignal.any([signal, AbortSignal.timeout(20_000)]);
  const { headers, credentials } = requestAuth(operator);
  const response = await fetch(`${cliBasePath(machineId)}/${client}/update`, {
    method: "POST", headers, signal: scope, cache: "no-store", credentials, redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error(`Could not start update for ${cliDisplayName(client)} (${response.status}).`);
  }
  const parsed = parseClientCLI(await response.json());
  if (!parsed) throw new Error("Invalid CLI update response.");
  return parsed;
}

/** Revert one provider CLI back to its image-bundled version on a machine. */
export async function resetMachineCLI(
  operator: string | undefined,
  machineId: string | undefined,
  client: Client,
  signal: AbortSignal,
): Promise<ClientCLIStatus> {
  const scope = AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
  const { headers, credentials } = requestAuth(operator);
  const response = await fetch(`${cliBasePath(machineId)}/${client}`, {
    method: "DELETE", headers, signal: scope, cache: "no-store", credentials, redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error(`Could not reset ${cliDisplayName(client)} (${response.status}).`);
  }
  const parsed = parseClientCLI(await response.json());
  if (!parsed) throw new Error("Invalid CLI reset response.");
  return parsed;
}
