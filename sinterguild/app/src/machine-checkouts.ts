import { listConnections, managementTransport } from "./management.js";

interface Connection {
  id: string;
  name?: string;
  status: string;
}

/** Read the available Connector choices and retain their IDs for checkout grants. */
export async function listCheckoutChoices(operator: string, signal: AbortSignal): Promise<{ id: string; label: string }[]> {
  const connections = await listConnections(managementTransport(operator), signal);
  if (!connections) throw new Error("Management access denied");
  return connections.filter(isAvailable).map(({ id, name }) => ({
    id,
    label: name?.trim() ? `${name} · ${id}` : id,
  }));
}

function isAvailable(value: unknown): value is Connection {
  const { id, name, status } = (value ?? {}) as Connection;
  return status === "ok" && (name === undefined || typeof name === "string")
    && typeof id === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(id);
}
