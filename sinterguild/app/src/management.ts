import { requestAuth } from "./request-auth.js";

/** Scope an operator bearer or browser session cookie to the same-origin management gateway. */
export function managementTransport(token?: string, signal?: AbortSignal): typeof fetch {
  return (path, options) => {
    const auth = requestAuth(token);
    const headers = new Headers(options?.headers);
    const bearer = auth.headers.get("Authorization");
    if (bearer) headers.set("Authorization", bearer);
    const requestSignal = options?.signal;
    return fetch("/api/management" + path, {
      ...options, headers, credentials: auth.credentials, redirect: "error",
      signal: signal && requestSignal ? AbortSignal.any([signal, requestSignal]) : signal ?? requestSignal,
    });
  };
}

/** Public forge connection details reported by management. */
export interface ForgeConnection {
  id: string;
  name?: string;
  forge?: string;
  host?: string;
  status?: string;
}

/** Connections and optional machine checkout proxy readiness reported by management. */
export interface ConnectionListing {
  connections: ForgeConnection[];
  machineCheckoutProxyConfigured?: boolean;
}

/** Read forge connections and machine checkout proxy readiness from management. */
export async function listConnectionListing(
  managementFetch: typeof fetch, signal?: AbortSignal,
): Promise<ConnectionListing | undefined> {
  const timeout = AbortSignal.timeout(10_000);
  const reply = await managementFetch("/v1/connections", { signal: signal ? AbortSignal.any([signal, timeout]) : timeout });
  if (!reply.ok) {
    await reply.body?.cancel();
    if ([401, 403].includes(reply.status)) return;
    throw new Error("Management unavailable");
  }
  const listing = await reply.json();
  if (!Array.isArray(listing?.connections)) throw new Error("Invalid connection listing");
  const machineCheckoutProxyConfigured = typeof listing.machineCheckoutProxyConfigured === "boolean"
    ? listing.machineCheckoutProxyConfigured : undefined;
  return { connections: listing.connections.map(readConnection), machineCheckoutProxyConfigured };
}

/** Authenticate an operator and check whether any forge connections exist. */
export async function listConnections(managementFetch: typeof fetch, signal?: AbortSignal): Promise<ForgeConnection[] | undefined> {
  return (await listConnectionListing(managementFetch, signal))?.connections;
}

function readConnection(entry: unknown): ForgeConnection {
  if (typeof entry !== "object" || entry === null) return { id: "" };
  const record = entry as Record<string, unknown>;
  return {
    id: readString(record.id) ?? "",
    name: readString(record.name),
    forge: readString(record.forge),
    host: readString(record.host),
    status: readString(record.status),
  };
}

function readString(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value : undefined;
}
