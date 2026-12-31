import { clientLabels } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import { provisionSubscriber, SubscriberProvisionError } from "./invite-api.js";
import { SetupAPI, SetupError, setupDenied } from "./setup-api.js";
import type { KeyAction, ProviderAction, SharedSource, SignInProgress } from "./setup-api.js";
import type { SubscriberAccess } from "./setup-stepper.js";

interface SetupScope {
  operator?: string;
  sessionUserId?: string;
  subscriber?: string;
  machineId?: string;
  bindSubscriber?: (token: string) => void;
}

/** Readiness, progress and feedback for a single client setup screen. */
export interface SetupState {
  shared?: ClientStatus[];
  account: ClientStatus[];
  hasSubscriber: boolean;
  subscriberVerified: boolean;
  subscriberDenied: boolean;
  provisionedToken?: string;
  active?: { client: Client; progress: SignInProgress };
  working?: string;
  feedbackClient?: Client;
  notice?: { title: string; tone: "pending" | "neutral" | "success" | "error" };
  error?: string;
}

/** Map setup state to the subscriber authorization state used by the stepper. */
export function subscriberAccess(state?: Pick<SetupState, "subscriberVerified" | "subscriberDenied">): SubscriberAccess {
  if (state?.subscriberVerified) return "verified";
  return state?.subscriberDenied ? "denied" : "none";
}

const keyFeedback = {
  verify: ["Verifying API key…", "API key verified. Enter it again to save it."],
  save: ["Saving API key…", "API key saved."],
  remove: ["Removing saved API key…", "Saved API key removed."],
} as const;
const providerWork = {
  start: "Starting provider sign-in…",
  complete: "Completing provider sign-in…",
  cancel: "Cancelling provider sign-in…",
  "sign-out": "Signing out of provider account…",
};
const phases = {
  pending: { title: "Provider sign-in is pending.", tone: "pending" },
  completed: { title: "Provider sign-in completed.", tone: "success" },
  cancelled: { title: "Provider sign-in was cancelled.", tone: "neutral" },
  expired: { title: "Provider sign-in expired. Start again to retry.", tone: "error" },
  denied: { title: "The provider denied sign-in. Start again to retry.", tone: "error" },
} as const;

/** Coordinate the setup API and polling for one operator, subscriber and machine. */
export class ClientSetupSession {
  private readonly scope = new AbortController();
  private readonly api: SetupAPI;
  private subscriber?: string;
  private stepScope = new AbortController();
  private runId = 0;
  private state: SetupState;
  private timer?: ReturnType<typeof setTimeout>;
  private poll?: AbortController;

  constructor(private readonly options: SetupScope, private readonly publish: (state: SetupState) => void) {
    const sessionAccount = Boolean(options.sessionUserId);
    this.api = new SetupAPI(sessionAccount ? undefined : options.operator, this.scope.signal, options.machineId);
    this.subscriber = sessionAccount ? undefined : options.subscriber;
    this.state = {
      account: [],
      hasSubscriber: Boolean(options.sessionUserId || options.subscriber),
      subscriberVerified: false,
      subscriberDenied: false,
    };
  }

  /** Abort this screen's requests and stop its polling timer. */
  dispose(): void {
    this.scope.abort();
    this.stepScope.abort();
    this.stopPolling();
    this.subscriber = undefined;
    this.state = { ...this.state, provisionedToken: undefined };
  }

  /** Stop background sign-in polling and cancel in-flight step actions when navigating steps. */
  resetStep(): void {
    this.stopPolling();
    this.stepScope.abort();
    this.stepScope = new AbortController();
    const cancelWork = Boolean(this.state.working && this.state.feedbackClient);
    if (cancelWork) this.runId += 1;
    this.update({
      active: undefined,
      feedbackClient: undefined,
      notice: undefined,
      error: undefined,
      ...(cancelWork ? { working: undefined } : {}),
    });
  }

  /** Read the shared and, when connected, subscriber-specific client listings. */
  async refresh(): Promise<void> {
    if (this.pending) return;
    await this.run("Checking client readiness…", () => this.load());
  }

  /** Verify, save or remove an API key in the selected machine's shared scope. */
  async key(client: Client, action: KeyAction, key?: string): Promise<void> {
    if (this.pending) return;
    const [working, title] = keyFeedback[action];
    await this.run(working, async signal => {
      try {
        await this.api.key(client, action, key, signal);
      } catch (error) {
        if (!signal?.aborted) this.reportError(error, action !== "remove");
        return;
      }
      if (signal?.aborted) return;
      this.update({ notice: { title: `${clientLabels[client]} · ${title}`, tone: "success" } });
      if (action !== "verify") await this.load(signal);
    }, client);
  }

  /** Choose which API key supplies shared billing and reload readiness. */
  async source(client: Client, source: SharedSource): Promise<void> {
    if (this.pending) return;
    await this.run("Changing shared billing method…", async signal => {
      await this.api.source(client, source, signal);
      if (signal?.aborted) return;
      this.update({ notice: { title: `${clientLabels[client]} · Shared billing method updated.`, tone: "success" } });
      await this.load(signal);
    }, client);
  }

  /** Provision and bind a subscriber when none is connected, then load account readiness. */
  async ensureSubscriber(client: Client): Promise<void> {
    if (this.pending || this.state.working || this.scope.signal.aborted) return;
    if (this.options.sessionUserId) {
      if (this.state.subscriberVerified) return;
      await this.run("Checking account readiness…", signal => this.load(signal), client);
      return;
    }
    if (this.subscriber && (this.state.subscriberVerified || this.state.subscriberDenied)) return;
    const working = this.subscriber ? "Checking Forge subscriber…" : "Setting up Forge subscriber…";
    await this.run(working, async signal => {
      if (!this.subscriber) {
        const scope = signal ? AbortSignal.any([signal, this.scope.signal]) : this.scope.signal;
        const { subscriberToken } = await provisionSubscriber(this.options.operator, scope);
        if (signal?.aborted || this.scope.signal.aborted) return;
        this.subscriber = subscriberToken;
        this.options.bindSubscriber?.(subscriberToken);
        this.update({ hasSubscriber: true, provisionedToken: subscriberToken, subscriberDenied: false });
      }
      await this.load(signal);
    }, client);
  }

  /** Advance the provider flow for the verified subscriber or signed-in user. */
  async native(client: Client, action?: ProviderAction, input?: string): Promise<void> {
    const sessionAccount = Boolean(this.options.sessionUserId);
    const subscriber = sessionAccount ? undefined : this.subscriber;
    if ((!sessionAccount && !subscriber) || !this.state.subscriberVerified || this.state.working || this.scope.signal.aborted) return;
    if (this.pending && (this.state.active?.client !== client || (action && action !== "cancel" && action !== "complete"))) return;
    this.stopPolling();
    await this.run(action ? providerWork[action] : "Checking provider sign-in…", async signal => {
      const progress = await this.api.native(client, subscriber, action, signal, input).catch(error => {
        if (!signal?.aborted) this.nativeError(error, client);
        return undefined;
      });
      if (!progress || signal?.aborted || this.scope.signal.aborted) return;
      this.acceptProgress(client, subscriber, progress, action);
      if (progress.phase !== "pending") await this.load(signal);
    }, client);
  }

  private get pending(): boolean {
    return this.state.active?.progress.phase === "pending";
  }

  private async load(signal?: AbortSignal): Promise<void> {
    const sessionAccount = Boolean(this.options.sessionUserId);
    const subscriber = sessionAccount ? undefined : this.subscriber;
    const accountArg: string | boolean | undefined = sessionAccount ? true : subscriber;
    let shared: ClientStatus[] | undefined;
    try {
      shared = await this.api.listing(undefined, signal);
      this.scope.signal.throwIfAborted();
      signal?.throwIfAborted();
      const account = accountArg ? await this.api.listing(accountArg, signal) : [];
      if (signal?.aborted) return;
      this.update({ shared, account, subscriberVerified: Boolean(accountArg), subscriberDenied: false });
    } catch (error) {
      if (signal?.aborted) return;
      const denied = Boolean(accountArg && shared && setupDenied(error));
      this.update({ shared: shared ?? [], account: [], subscriberVerified: false, subscriberDenied: denied });
      throw error;
    }
  }

  private async run(working: string, action: (signal?: AbortSignal) => Promise<void>, feedbackClient?: Client): Promise<void> {
    if (this.state.working || this.scope.signal.aborted) return;
    const id = ++this.runId;
    const stepSignal = feedbackClient ? this.stepScope.signal : undefined;
    this.update({ working, feedbackClient, error: undefined, notice: undefined });
    try {
      await action(stepSignal);
    } catch (error) {
      if (id === this.runId && !stepSignal?.aborted) this.reportError(error);
    } finally {
      if (id === this.runId) this.update({ working: undefined });
    }
  }

  private update(patch: Partial<SetupState>): void {
    if (this.scope.signal.aborted) return;
    this.state = { ...this.state, ...patch };
    this.publish(this.state);
  }

  private acceptProgress(client: Client, subscriber: string | undefined, progress: SignInProgress, action?: ProviderAction): void {
    const status = action === "sign-out" && progress.phase === "cancelled"
      ? { title: "Provider account signed out.", tone: "success" } as const
      : phases[progress.phase];
    this.update({
      active: { client, progress },
      notice: { ...status, title: `${clientLabels[client]} · ${status.title}` },
    });
    if (progress.phase === "pending") {
      this.timer = setTimeout(() => void this.pollProgress(client, subscriber), 2_000);
    }
  }

  private async pollProgress(client: Client, subscriber: string | undefined): Promise<void> {
    const request = this.poll = new AbortController();
    try {
      const progress = await this.api.native(client, subscriber, undefined, request.signal);
      if (request.signal.aborted) return;
      if (progress.phase === "pending") {
        this.acceptProgress(client, subscriber, progress);
        return;
      }
      await this.run("Refreshing client readiness…", async signal => {
        this.acceptProgress(client, subscriber, progress);
        await this.load(signal);
      }, client);
    } catch (error) {
      if (!request.signal.aborted) this.nativeError(error, client);
    } finally {
      if (this.poll === request) this.poll = undefined;
    }
  }

  private stopPolling(): void {
    clearTimeout(this.timer);
    this.poll?.abort();
  }

  private nativeError(error: unknown, client: Client): void {
    if (setupDenied(error)) {
      this.update({ active: undefined, notice: undefined, account: [], subscriberVerified: false, subscriberDenied: true });
    }
    if (error instanceof SetupError && error.status === 501) {
      const canSaveKey = this.state.shared?.find(status => status.client === client)?.canSaveKey ?? false;
      this.update({ active: undefined, notice: undefined, error: signInUnavailable(client, canSaveKey) });
      return;
    }
    const progress = this.state.active?.progress;
    if (progress?.phase === "pending") this.update({ notice: phases.pending });
    this.reportError(error);
  }

  private reportError(error: unknown, keyAction = false): void {
    if (this.options.machineId && error instanceof SetupError && error.status === 503) {
      this.update({
        shared: [], account: [], active: undefined, subscriberVerified: false, notice: undefined, feedbackClient: undefined,
        error: "The machine is disconnected or unavailable. Check machine connections, then refresh readiness.",
      });
      return;
    }
    this.update({ error: errorMessage(error, keyAction) });
  }
}

function signInUnavailable(client: Client, canSaveKey = false): string {
  if (client === "codex") {
    return "Device sign-in is unavailable. Check that device code login is enabled for your ChatGPT account or workspace, or use an API key.";
  }
  if (client === "agy") {
    return canSaveKey
      ? "Antigravity account sign-in is unavailable on this deployment. Set up an API key above."
      : "Antigravity account sign-in is unavailable on this deployment.";
  }
  return "Account sign-in is unavailable. Use an API key for this client.";
}

function errorMessage(error: unknown, keyAction: boolean): string {
  if (error instanceof SubscriberProvisionError) {
    if ([401, 403].includes(error.status)) return "Access denied. Check your management operator access.";
    if (error.status === 503) return "Forge subscriber setup is unavailable right now. Try again.";
    return "Could not set up a Forge subscriber. Try again.";
  }
  if (setupDenied(error)) return "Access denied. Check your management operator or Forge subscriber access.";
  if (error instanceof SetupError && error.status === 501) {
    return "This deployment does not support that setup method. Refresh readiness and try again.";
  }
  if (error instanceof SetupError && keyAction && [400, 422].includes(error.status)) {
    return "The API key was not accepted. Check the key and try again.";
  }
  if (error instanceof SetupError && [400, 404, 409, 422].includes(error.status)) {
    return "That setup change could not be applied. Refresh readiness and try again.";
  }
  return "Could not reach client setup. Try again.";
}
