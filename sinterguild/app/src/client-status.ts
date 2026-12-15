import { billingMethod } from "../../../forge-chat/frontend/src/index.js";
import type { ChatClientChoice, CredentialSource } from "../../../forge-chat/frontend/src/index.js";

/** Clients recognized by the setup API. */
export const clientLabels = { gemini: "Gemini CLI", claude: "Claude Code", codex: "Codex", agy: "Antigravity" };

/** A client identifier used on setup routes. */
export type Client = keyof typeof clientLabels;

/** Public readiness and capabilities reported for a client. */
export interface ClientStatus {
  client: Client;
  state: "ready" | "needs_setup" | "needs_attention";
  source: CredentialSource | "";
  deploymentKey: boolean;
  canSaveKey: boolean;
  canSignIn: boolean;
}

const readinessStates = { ready: "Ready", needs_setup: "Needs setup", needs_attention: "Needs attention" };

/** Describe a listing's readiness and billing method for client setup. */
export function readinessLabel(status?: ClientStatus): string {
  if (!status) return "Unavailable";
  const method = status.source ? billingMethod(status.source) : "No credential method selected";
  return `${readinessStates[status.state]} · ${method}`;
}

/** Validate and project the public listing before using it as readiness. */
export function clientStatuses(body: unknown): ClientStatus[] {
  const { clients } = (body ?? {}) as { clients?: unknown };
  if (!Array.isArray(clients)) throw new Error("Invalid client listing");
  const statuses = clients.map(parseStatus);
  if (new Set(statuses.map(({ client }) => client)).size !== statuses.length) {
    throw new Error("Duplicate client status");
  }
  return statuses;
}

function parseStatus(value: unknown): ClientStatus {
  const { client, source, state, deploymentKey, canSaveKey, canSignIn } = (value ?? {}) as ClientStatus;
  if (typeof client !== "string" || !Object.hasOwn(clientLabels, client) || !["", "environment", "saved", "account"].includes(source)
    || !["ready", "needs_attention", "needs_setup"].includes(state)
    || [deploymentKey, canSaveKey, canSignIn].some(flag => typeof flag !== "boolean")) {
    throw new Error("Invalid client status");
  }
  return { client, source, state, deploymentKey, canSaveKey, canSignIn };
}

/** Return ready billing choices for the corresponding shared and subscriber scopes. */
export function readyClients(shared: ClientStatus[], account: ClientStatus[]): ChatClientChoice[] {
  return [
    ...choices(shared.filter(({ source }) => source !== "account")),
    ...choices(account.filter(({ source }) => source === "account")),
  ];
}

function choices(statuses: ClientStatus[]): ChatClientChoice[] {
  return statuses.flatMap(({ client, source, state }) => state === "ready" && source
    ? [{ client, label: clientLabels[client], credentialSource: source }]
    : []);
}
