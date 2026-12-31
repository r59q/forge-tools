import { clientLabels } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";

/** Authentication and billing method for an AI provider. */
export type AuthMethod = "api_key" | "subscription";

/** Subscriber authorization state for subscription method availability. */
export type SubscriberAccess = "none" | "verified" | "denied";

/** Navigation state for the flat AI providers panel (grid or focused provider config). */
export type ProviderSetupState =
  | { view: "list" }
  | { view: "configure"; client: Client; method?: AuthMethod };

/** Scope identity that resets provider selection when changed. */
export interface StepperScope {
  operator?: string;
  sessionUserId?: string;
  machineId?: string;
  subscriber?: string;
}

/** Visual tone for readiness and availability summaries. */
export type SummaryTone = "neutral" | "pending" | "success" | "error";

/** Concise readiness summary for one AI provider card. */
export interface ClientSummary {
  client: Client;
  label: string;
  available: boolean;
  shared?: ClientStatus;
  account?: ClientStatus;
  badge: { label: string; tone: SummaryTone };
}

/** Availability and guidance for a single auth/billing method. */
export interface MethodOption {
  method: AuthMethod;
  title: string;
  supported: boolean;
  available: boolean;
  badge: { label: string; tone: SummaryTone };
  description: string;
  reason?: string;
}

/** Evaluated authentication/billing method options for one AI provider. */
export interface ClientMethods {
  apiKey: MethodOption;
  subscription: MethodOption;
}

const knownClients = Object.keys(clientLabels) as Client[];

const apiKeyDescriptions: Record<Client, string> = {
  gemini: "Verify or save a Google AI Studio API key for shared billing, or use a configured deployment key.",
  claude: "Verify or save an Anthropic API key for shared billing. Choosing an API key is an explicit billing decision.",
  codex: "Verify or save an OpenAI API key for shared API billing.",
  agy: "Verify or save an API key for shared billing.",
};

const subscriptionDescriptions: Record<Client, string> = {
  gemini: "Sign in with your provider account.",
  claude: "Sign in through Claude Code using the operator-provided private terminal.",
  codex: "Sign in with ChatGPT. Enable device code login in ChatGPT security settings or ask your workspace admin.",
  agy: "Sign in with your Antigravity account.",
};

const signInUnavailableBase: Record<Client, string> = {
  gemini: "This deployment has no private Google sign-in channel.",
  claude: "Claude subscription sign-in requires a private terminal running Claude Code. Assisted sign-in is unavailable here.",
  codex: "ChatGPT device sign-in is unavailable on this deployment.",
  agy: "Antigravity account sign-in is unavailable on this deployment.",
};

/** Return the initial provider-grid state. */
export function initialStepperState(): ProviderSetupState {
  return { view: "list" };
}

/** Return true when the active setup scope changed and provider selection should reset. */
export function scopeChanged(previous: StepperScope, next: StepperScope): boolean {
  return previous.operator !== next.operator
    || previous.sessionUserId !== next.sessionUserId
    || previous.machineId !== next.machineId
    || previous.subscriber !== next.subscriber;
}

/** Open configuration for a reported provider with its best default available method. */
export function selectClient(
  client: Client,
  shared?: ClientStatus[],
  account: ClientStatus[] = [],
  subscriber: SubscriberAccess = "none",
): ProviderSetupState {
  const sharedStatus = findClient(client, shared);
  const accountStatus = findClient(client, account);
  if (!sharedStatus && !accountStatus) return { view: "list" };
  const methods = clientMethods(client, sharedStatus, accountStatus, subscriber);
  return { view: "configure", client, method: defaultMethod(methods, accountStatus, subscriber) };
}

/** Switch authentication method on the currently selected provider when available. */
export function selectMethod(
  state: ProviderSetupState,
  method: AuthMethod,
  shared?: ClientStatus[],
  account: ClientStatus[] = [],
  subscriber: SubscriberAccess = "none",
): ProviderSetupState {
  if (state.view !== "configure") return state;
  const methods = clientMethods(
    state.client,
    findClient(state.client, shared),
    findClient(state.client, account),
    subscriber,
  );
  const chosen = method === "api_key" ? methods.apiKey : methods.subscription;
  if (!chosen.available || state.method === method) return state;
  return { view: "configure", client: state.client, method };
}

/** Return to the AI provider grid. */
export function resetToClientSelection(): ProviderSetupState {
  return { view: "list" };
}

/** Reconcile provider config state when refreshed readiness removes a provider or method. */
export function reconcileStepperState(
  state: ProviderSetupState,
  shared?: ClientStatus[],
  account: ClientStatus[] = [],
  subscriber: SubscriberAccess = "none",
): ProviderSetupState {
  if (state.view !== "configure") return state;
  const sharedStatus = findClient(state.client, shared);
  const accountStatus = findClient(state.client, account);
  if (!sharedStatus && !accountStatus) return { view: "list" };
  const methods = clientMethods(state.client, sharedStatus, accountStatus, subscriber);
  const current = methodOptionFor(methods, state.method);
  if (current?.available) return state;
  const fallback = defaultMethod(methods, accountStatus, subscriber);
  return fallback === state.method ? state : { view: "configure", client: state.client, method: fallback };
}

function methodOptionFor(methods: ClientMethods, method?: AuthMethod): MethodOption | undefined {
  if (method === "api_key") return methods.apiKey;
  if (method === "subscription") return methods.subscription;
  return undefined;
}

/** Build concise provider summaries from live shared and account listings. */
export function clientSummaries(
  shared?: ClientStatus[],
  account: ClientStatus[] = [],
  subscriberVerified = false,
): ClientSummary[] {
  return knownClients.map(client => {
    const sharedStatus = findClient(client, shared);
    const accountStatus = subscriberVerified ? findClient(client, account) : undefined;
    const available = Boolean(sharedStatus || accountStatus);
    return {
      client,
      label: clientLabels[client],
      available,
      shared: sharedStatus,
      account: accountStatus,
      badge: clientBadge(sharedStatus, accountStatus),
    };
  });
}

/** Evaluate API key and subscription availability and guidance for one provider. */
export function clientMethods(
  client: Client,
  shared?: ClientStatus,
  account?: ClientStatus,
  subscriber: SubscriberAccess = "none",
): ClientMethods {
  return {
    apiKey: apiKeyOption(client, shared),
    subscription: subscriptionOption(client, shared, account, subscriber),
  };
}

/** Return concise guidance text for subscription setup. */
export function subscriptionGuidance(client: Client): string {
  return subscriptionDescriptions[client];
}

function defaultMethod(
  methods: ClientMethods,
  account?: ClientStatus,
  subscriber: SubscriberAccess = "none",
): AuthMethod | undefined {
  if (subscriber === "verified" && account?.state === "ready" && methods.subscription.available) {
    return "subscription";
  }
  if (methods.apiKey.available) return "api_key";
  if (methods.subscription.available) return "subscription";
  return undefined;
}

function findClient(client: Client, statuses?: ClientStatus[]): ClientStatus | undefined {
  return statuses?.find(status => status.client === client);
}

function clientBadge(shared?: ClientStatus, account?: ClientStatus): { label: string; tone: SummaryTone } {
  if (!shared && !account) return { label: "Unavailable", tone: "neutral" };
  if (shared?.state === "ready" || account?.state === "ready") return { label: "Ready", tone: "success" };
  if (shared?.state === "needs_attention" || account?.state === "needs_attention") {
    return { label: "Needs attention", tone: "error" };
  }
  return { label: "Needs setup", tone: "pending" };
}

function apiKeyOption(client: Client, shared?: ClientStatus): MethodOption {
  const supported = Boolean(shared?.canSaveKey);
  const ready = shared?.state === "ready" && (shared.source === "saved" || shared.source === "environment");
  const badge = methodBadge(ready, supported, shared?.state === "needs_attention");
  const reason = supported ? undefined : apiKeyUnavailableReason(Boolean(shared?.deploymentKey));
  return {
    method: "api_key",
    title: "API key",
    supported,
    available: supported,
    badge,
    description: apiKeyDescriptions[client],
    ...(reason ? { reason } : {}),
  };
}

function subscriptionOption(
  client: Client,
  shared?: ClientStatus,
  account?: ClientStatus,
  subscriber: SubscriberAccess = "none",
): MethodOption {
  const supported = Boolean((account ?? shared)?.canSignIn);
  const available = supported && subscriber !== "denied";
  const badge = subscriptionBadge(supported, subscriber, account);
  const reason = subscriptionUnavailableReason(client, supported, subscriber, Boolean(shared?.canSaveKey));
  return {
    method: "subscription",
    title: "Subscription",
    supported,
    available,
    badge,
    description: subscriptionDescriptions[client],
    ...(reason ? { reason } : {}),
  };
}

function methodBadge(ready: boolean, available: boolean, needsAttention: boolean): { label: string; tone: SummaryTone } {
  if (ready) return { label: "Ready", tone: "success" };
  if (!available) return { label: "Unavailable", tone: "neutral" };
  if (needsAttention) return { label: "Needs attention", tone: "error" };
  return { label: "Available", tone: "neutral" };
}

function subscriptionBadge(
  supported: boolean,
  subscriber: SubscriberAccess,
  account?: ClientStatus,
): { label: string; tone: SummaryTone } {
  if (!supported) return { label: "Unavailable", tone: "neutral" };
  if (subscriber === "denied") return { label: "Subscriber required", tone: "error" };
  if (subscriber === "none") return { label: "Available", tone: "neutral" };
  const ready = account?.state === "ready" && account.source === "account";
  return methodBadge(ready, true, account?.state === "needs_attention");
}

function apiKeyUnavailableReason(deploymentKey: boolean): string {
  if (deploymentKey) {
    return "API key setup is unavailable on this deployment. A deployment API key is already configured.";
  }
  return "API key setup is unavailable on this deployment.";
}

function subscriptionUnavailableReason(
  client: Client,
  supported: boolean,
  subscriber: SubscriberAccess,
  canSaveKey: boolean,
): string | undefined {
  if (!supported) return signInUnavailableText(client, canSaveKey);
  if (subscriber === "denied") {
    return "The connected Forge subscriber was not accepted. Reconnect or disconnect it in Subscriber access.";
  }
  return undefined;
}

function signInUnavailableText(client: Client, canSaveKey: boolean): string {
  const base = signInUnavailableBase[client];
  if (!canSaveKey) return base;
  if (client === "codex") return `${base} Use an OpenAI API key for Codex.`;
  return `${base} Set up an API key instead.`;
}
