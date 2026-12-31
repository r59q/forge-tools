import { billingMethod } from "../../../forge-chat/frontend/src/index.js";
import type { ChatClientChoice, ClientModelInfo, CredentialSource } from "../../../forge-chat/frontend/src/index.js";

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
  models?: readonly ClientModelInfo[];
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
  const { client, source, state, deploymentKey, canSaveKey, canSignIn, models } = (value ?? {}) as ClientStatus;
  if (typeof client !== "string" || !Object.hasOwn(clientLabels, client) || !["", "environment", "saved", "account"].includes(source)
    || !["ready", "needs_attention", "needs_setup"].includes(state)
    || [deploymentKey, canSaveKey, canSignIn].some(flag => typeof flag !== "boolean")) {
    throw new Error("Invalid client status");
  }
  const parsedModels = parseModels(models);
  return parsedModels
    ? { client, source, state, deploymentKey, canSaveKey, canSignIn, models: parsedModels }
    : { client, source, state, deploymentKey, canSaveKey, canSignIn };
}

function parseModels(raw: unknown): ClientModelInfo[] | undefined {
  if (raw === undefined) return undefined;
  if (!Array.isArray(raw)) throw new Error("Invalid client models");
  const parsed = raw.map(parseModel);
  return parsed.length ? parsed : undefined;
}

function parseModel(raw: unknown): ClientModelInfo {
  const item = (raw ?? {}) as Record<string, unknown>;
  const id = typeof item.id === "string" ? item.id.trim() : "";
  if (!id) throw new Error("Invalid client model");
  const displayName = typeof item.displayName === "string" && item.displayName.trim() ? item.displayName.trim() : id;
  const model: ClientModelInfo = { id, displayName };
  if (typeof item.description === "string" && item.description.trim()) model.description = item.description.trim();
  if (Array.isArray(item.efforts)) {
    const efforts = item.efforts.filter((e): e is string => typeof e === "string" && e.trim().length > 0).map(e => e.trim());
    if (efforts.length) model.efforts = efforts;
  }
  if (typeof item.defaultEffort === "string" && item.defaultEffort.trim()) {
    model.defaultEffort = item.defaultEffort.trim();
  }
  return model;
}

/** Return ready billing choices for the corresponding shared and subscriber scopes. */
export function readyClients(shared: ClientStatus[], account: ClientStatus[]): ChatClientChoice[] {
  return [
    ...choices(shared.filter(({ source }) => source !== "account")),
    ...choices(account.filter(({ source }) => source === "account")),
  ];
}

function choices(statuses: ClientStatus[]): ChatClientChoice[] {
  return statuses.flatMap(({ client, source, state, models }) => {
    if (state !== "ready" || !source) return [];
    return [models?.length
      ? { client, label: clientLabels[client], credentialSource: source, models }
      : { client, label: clientLabels[client], credentialSource: source }];
  });
}
