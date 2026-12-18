import { listConnectionListing, managementTransport } from "./management.js";

interface Connection {
  id: string;
  name?: string;
  status: string;
}

/** A forge connection eligible for a paired machine checkout grant. */
export interface CheckoutChoice {
  id: string;
  label: string;
}

/** Available checkout connection choices and whether the deployment proxy is configured. */
export interface CheckoutChoicesResult {
  choices: CheckoutChoice[];
  proxyConfigured?: boolean;
}

/** Read the available Connector choices and retain their IDs for checkout grants. */
export async function listCheckoutChoices(operator: string | undefined, signal: AbortSignal): Promise<CheckoutChoicesResult> {
  const listing = await listConnectionListing(managementTransport(operator), signal);
  if (!listing) throw new Error("Management access denied");
  const choices = listing.connections.filter(isAvailable).map(({ id, name }) => ({
    id,
    label: name?.trim() ? `${name} · ${id}` : id,
  }));
  return { choices, proxyConfigured: listing.machineCheckoutProxyConfigured };
}

function isAvailable(value: unknown): value is Connection {
  const { id, name, status } = (value ?? {}) as Connection;
  return status === "ok" && (name === undefined || typeof name === "string")
    && typeof id === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(id);
}
