import { button, element } from "../../../forge-chat/frontend/src/dom.js";
import { clientLabels, readyClients } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import type { Machine } from "./machine-api.js";
import { SetupAPI, SetupError, setupDenied } from "./setup-api.js";
import type { SignInProgress } from "./setup-api.js";
import { clientCard } from "./setup-view.js";

interface SetupOptions {
  operator: string;
  subscriber?: string;
  onboarding: boolean;
  machine?: Machine;
  openMachines: () => void;
  createInvite: () => void;
  connectSubscriber: () => void;
  disconnectSubscriber: () => void;
  changeOperator: () => void;
  back: () => void;
}

const phases = {
  pending: "Provider sign-in is pending.",
  completed: "Provider sign-in completed.",
  cancelled: "Provider sign-in was cancelled.",
  expired: "Provider sign-in expired. Start again to retry.",
  denied: "The provider denied sign-in. Start again to retry.",
};

/** Present the client setup screen for a management operator. */
export function mountClientSetup(root: HTMLElement, options: SetupOptions): () => void {
  const view = new ClientSetup(options);
  root.replaceChildren(view.element);
  void view.refresh();
  return () => view.dispose();
}

class ClientSetup {
  private readonly scope = new AbortController();
  private readonly api: SetupAPI;
  private readonly cards = element("div", "setup-clients");
  private readonly actions = element("div", "setup-actions");
  private readonly notice = element("p", "", "");
  private readonly error = element("p", "chat-error");
  readonly element: HTMLElement;
  private shared: ClientStatus[] = [];
  private account: ClientStatus[] = [];
  private active?: { client: Client; progress: SignInProgress };
  private timer?: ReturnType<typeof setTimeout>;
  private busy = false;
  private subscriberVerified = false;

  constructor(private readonly options: SetupOptions) {
    this.api = new SetupAPI(options.operator, this.scope.signal, options.machine?.machineId);
    this.notice.setAttribute("role", "status");
    this.error.setAttribute("role", "alert");
    this.element = element("main", "client-setup", element("h1", "", "Set up agent clients"));
    if (options.machine) {
      this.element.append(element("p", "", `Client readiness for ${options.machine.name}`), element("small", "", options.machine.machineId));
    }
    this.element.append(this.actions, this.notice, this.error, this.cards);
  }

  dispose(): void {
    this.scope.abort();
    clearTimeout(this.timer);
  }

  async refresh(): Promise<void> {
    await this.run(() => this.load());
  }

  private async load(): Promise<void> {
    this.subscriberVerified = false;
    this.shared = [];
    this.account = [];
    const shared = await this.api.listing();
    this.scope.signal.throwIfAborted();
    this.shared = shared;
    if (this.options.subscriber) {
      const account = await this.api.listing(this.options.subscriber);
      this.scope.signal.throwIfAborted();
      this.account = account;
      this.subscriberVerified = true;
    }
  }

  private async run(action: () => Promise<void>, keyAction = false, poll = false): Promise<boolean> {
    if (this.busy || this.scope.signal.aborted) return false;
    this.busy = true;
    if (!poll) {
      this.error.textContent = "";
      this.notice.textContent = "";
      this.render();
    }
    try {
      await action();
      return !this.scope.signal.aborted;
    } catch (error) {
      if (!this.scope.signal.aborted) this.reportError(error, keyAction);
      return false;
    } finally {
      this.busy = false;
      if (!this.scope.signal.aborted && !poll) this.render();
    }
  }

  private reportError(error: unknown, keyAction: boolean): void {
    if (this.options.machine && error instanceof SetupError && error.status === 503) {
      this.shared = this.account = [];
      this.active = undefined;
      this.subscriberVerified = false;
      this.notice.textContent = "";
      this.error.textContent = "The machine is disconnected or unavailable. Check machine connections, then refresh readiness.";
      return;
    }
    this.error.textContent = errorMessage(error, keyAction);
  }

  private async key(client: Client, action: "verify" | "save" | "remove", key?: string): Promise<void> {
    const success = await this.run(() => this.api.key(client, action, key), action !== "remove");
    if (!success) return;
    if (action !== "verify") await this.refresh();
    if (this.scope.signal.aborted) return;
    const messages = { verify: "API key verified. Enter it again to save it.", save: "API key saved.", remove: "Saved API key removed." };
    this.notice.textContent = `${clientLabels[client]} · ${messages[action]}`;
  }

  private async source(client: Client, value: "saved" | "environment"): Promise<void> {
    if (await this.run(() => this.api.source(client, value))) await this.refresh();
  }

  private async native(client: Client, action?: "start" | "cancel" | "sign-out", poll = false): Promise<void> {
    const subscriber = this.options.subscriber;
    if (!subscriber || !this.subscriberVerified || this.busy || this.scope.signal.aborted) return;
    clearTimeout(this.timer);
    const previous = this.active?.progress;
    const ok = await this.run(async () => {
      let progress: SignInProgress;
      try {
        progress = await this.api.native(client, subscriber, action);
      } catch (error) {
        if (setupDenied(error)) this.active = undefined;
        if (!(error instanceof SetupError && error.status === 501)) throw error;
        this.active = undefined;
        this.error.textContent = client === "codex"
          ? "Device sign-in is unavailable. Check that device code login is enabled for your ChatGPT account or workspace, or use an API key."
          : "Account sign-in is unavailable. Use an API key for this client.";
        return;
      }
      this.scope.signal.throwIfAborted();
      this.active = { client, progress };
      if (progress.phase !== "pending") await this.load();
    }, false, poll);
    if (this.scope.signal.aborted) return;
    this.finishNative(previous, ok);
  }

  private finishNative(previous: SignInProgress | undefined, ok: boolean): void {
    const active = this.active;
    if (active?.progress.phase !== previous?.phase || active?.progress.instruction !== previous?.instruction) {
      this.notice.textContent = active ? `${clientLabels[active.client]} · ${phases[active.progress.phase]}` : "";
      this.render();
    }
    if (!ok || active?.progress.phase !== "pending") return;
    this.timer = setTimeout(() => void this.native(active.client, undefined, true), 2_000);
  }

  private render(): void {
    const pending = this.active?.progress.phase === "pending";
    this.renderActions(!!pending);
    const cards = Object.keys(clientLabels).map(name => {
      const client = name as Client;
      const progress = this.active?.client === client ? this.active.progress : undefined;
      const card = clientCard({
        client, progress, hasSubscriber: this.subscriberVerified, canEdit: !pending,
        shared: this.shared.find(status => status.client === client),
        account: this.account.find(status => status.client === client),
        key: (action, key) => void this.key(client, action, key),
        source: value => void this.source(client, value),
        native: action => void this.native(client, action),
      });
      const fieldset = element("fieldset", "card-fields", card);
      fieldset.disabled = this.busy;
      return fieldset;
    });
    this.cards.replaceChildren(...cards);
  }

  private renderActions(pending: boolean): void {
    const { subscriber, onboarding, back, createInvite, connectSubscriber, disconnectSubscriber, changeOperator } = this.options;
    const refresh = button("Refresh readiness", () => void this.refresh());
    const subscriberAction = subscriber
      ? button("Disconnect Forge subscriber", disconnectSubscriber)
      : button("Connect Forge subscriber", connectSubscriber);
    const next = button(onboarding ? "Continue to chat sign-in" : "Back to chats", back, "primary");
    const invite = button("Create subscriber invite", createInvite);
    const operator = button("Change operator token", changeOperator);
    next.disabled = this.busy || onboarding && !readyClients(this.shared, this.account).length;
    invite.disabled = operator.disabled = subscriberAction.disabled = this.busy;
    refresh.disabled = this.busy || pending;
    const machines = button(this.options.machine ? "Back to machines" : "Add a machine", this.options.openMachines);
    if (this.options.machine) this.actions.replaceChildren(machines, refresh, subscriberAction, invite, operator);
    else this.actions.replaceChildren(next, machines, refresh, subscriberAction, invite, operator);
  }
}

function errorMessage(error: unknown, keyAction: boolean): string {
  if (setupDenied(error)) return "Access denied. Check your management operator or Forge subscriber access.";
  if (error instanceof SetupError && keyAction && [400, 422].includes(error.status)) {
    return "The API key was not accepted. Check the key and try again.";
  }
  if (error instanceof SetupError && [400, 404, 409, 422].includes(error.status)) {
    return "That setup change could not be applied. Refresh readiness and try again.";
  }
  return "Could not reach client setup. Try again.";
}
