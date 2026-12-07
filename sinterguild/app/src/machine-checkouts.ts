import { element } from "../../../forge-chat/frontend/src/dom.js";
import { listConnections, managementTransport } from "./management.js";

interface Connection {
  id: string;
  name?: string;
  status: string;
}

/** Present the explicit set of Connector connections this machine can fetch from. */
export function checkoutScope(operator: string, signal: AbortSignal): HTMLFieldSetElement {
  const details = element("div", "", "Loading forge connections…");
  const scope = element("fieldset", "machine-actions", element("legend", "", "Checkout access"), details);
  void showConnections(details, operator, signal);
  return scope;
}

async function showConnections(details: HTMLElement, operator: string, signal: AbortSignal): Promise<void> {
  try {
    const connections = await listConnections(managementTransport(operator), signal);
    if (signal.aborted) return;
    if (!connections) throw new Error("Management access denied");
    const choices = connections.filter(isAvailable).map(connection => element("li", "", choice(connection)));
    if (choices.length === 0) {
      details.textContent = "No forge connections are available.";
      return;
    }
    details.replaceChildren(element("p", "", "Select the forge connections this machine can fetch from. Leave blank for no checkout access."),
      element("ul", "", ...choices));
  } catch {
    if (!signal.aborted) details.textContent = "Could not load forge connections. Pairing without a selection gives no checkout access.";
  }
}

function isAvailable(value: unknown): value is Connection {
  const { id, name, status } = (value ?? {}) as Connection;
  return status === "ok" && (name === undefined || typeof name === "string")
    && typeof id === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(id);
}

function choice({ id, name }: Connection): HTMLLabelElement {
  const input = element("input", "");
  input.type = "checkbox";
  input.value = id;
  const label = name?.trim() ? `${name} · ${id}` : id;
  return element("label", "", input, ` ${label}`);
}
