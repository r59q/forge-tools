import { clientLabels } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import { SetupAPI, SetupError, setupDenied } from "./setup-api.js";
import type { KeyAction, ProviderAction, SharedSource, SignInProgress } from "./setup-api.js";

interface SetupScope {
  operator: string;
  subscriber?: string;
  machineId?: string;
}

/** Readiness, progress and feedback for a single client setup screen. */
export interface SetupState {
  shared?: ClientStatus[];
  account: ClientStatus[];
  subscriberVerified: boolean;
  active?: { client: Client; progress: SignInProgress };
  working?: string;
  feedbackClient?: Client;
  notice?: { title: string; tone: "pending" | "neutral" | "success" | "error" };
  error?: string;
}

const keyFeedback = {
  verify: ["Verifying API key…", "API key verified. Enter it again to save it."],
  save: ["Saving API key…", "API key saved."],
  remove: ["Removing saved API key…", "Saved API key removed."],
} as const;
const providerWork = {
  start: "Starting provider sign-in…",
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
  private state: SetupState = { account: [], subscriberVerified: false };
  private timer?: ReturnType<typeof setTimeout>;
  private poll?: AbortController;

  constructor(private readonly options: SetupScope, private readonly publish: (state: SetupState) => void) {
    this.api = new SetupAPI(options.operator, this.scope.signal, options.machineId);
  }

  /** Abort this screen's requests and stop its polling timer. */
  dispose(): void {
    this.scope.abort();
    this.stopPolling();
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
    await this.run(working, async () => {
      try {
        await this.api.key(client, action, key);
      } catch (error) {
        this.reportError(error, action !== "remove");
        return;
      }
      this.update({ notice: { title: `${clientLabels[client]} · ${title}`, tone: "success" } });
      if (action !== "verify") await this.load();
    }, client);
  }

  /** Choose which API key supplies shared billing and reload readiness. */
  async source(client: Client, source: SharedSource): Promise<void> {
    if (this.pending) return;
    await this.run("Changing shared billing method…", async () => {
      await this.api.source(client, source);
      this.update({ notice: { title: `${clientLabels[client]} · Shared billing method updated.`, tone: "success" } });
      await this.load();
    }, client);
  }

  /** Advance the provider flow for the verified subscriber or check its progress. */
  async native(client: Client, action?: ProviderAction): Promise<void> {
    const { subscriber } = this.options;
    if (!subscriber || !this.state.subscriberVerified || this.state.working || this.scope.signal.aborted) return;
    if (this.pending && (this.state.active?.client !== client || action && action !== "cancel")) return;
    this.stopPolling();
    await this.run(action ? providerWork[action] : "Checking provider sign-in…", async () => {
      const progress = await this.api.native(client, subscriber, action).catch(error => this.nativeError(error, client));
      if (!progress || this.scope.signal.aborted) return;
      this.acceptProgress(client, subscriber, progress, action);
      if (progress.phase !== "pending") await this.load();
    }, client);
  }

  private get pending(): boolean {
    return this.state.active?.progress.phase === "pending";
  }

  private async load(): Promise<void> {
    const { subscriber } = this.options;
    let shared: ClientStatus[] = [];
    try {
      shared = await this.api.listing();
      this.scope.signal.throwIfAborted();
      const account = subscriber ? await this.api.listing(subscriber) : [];
      this.update({ shared, account, subscriberVerified: Boolean(subscriber) });
    } catch (error) {
      this.update({ shared, account: [], subscriberVerified: false });
      throw error;
    }
  }

  private async run(working: string, action: () => Promise<void>, feedbackClient?: Client): Promise<void> {
    if (this.state.working || this.scope.signal.aborted) return;
    this.update({ working, feedbackClient, error: undefined, notice: undefined });
    try {
      await action();
    } catch (error) {
      this.reportError(error);
    } finally {
      this.update({ working: undefined });
    }
  }

  private update(patch: Partial<SetupState>): void {
    if (this.scope.signal.aborted) return;
    this.state = { ...this.state, ...patch };
    this.publish(this.state);
  }

  private acceptProgress(client: Client, subscriber: string, progress: SignInProgress, action?: ProviderAction): void {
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

  private async pollProgress(client: Client, subscriber: string): Promise<void> {
    const request = this.poll = new AbortController();
    try {
      const progress = await this.api.native(client, subscriber, undefined, request.signal);
      if (request.signal.aborted) return;
      if (progress.phase === "pending") {
        this.acceptProgress(client, subscriber, progress);
        return;
      }
      await this.run("Refreshing client readiness…", async () => {
        this.acceptProgress(client, subscriber, progress);
        await this.load();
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
      this.update({ active: undefined, notice: undefined, account: [], subscriberVerified: false });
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
