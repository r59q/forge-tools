import { button, element, field, submit } from "../../../forge-chat/frontend/src/dom.js";
import { MachineAPI } from "./machine-api.js";
import type { Machine, MachineEnrollment } from "./machine-api.js";
import { machineInstructions } from "./machine-instructions.js";
import { checkoutScope } from "./machine-checkouts.js";
import { setupDenied } from "./setup-api.js";

interface MachineOptions {
  operator: string;
  back: () => void;
  openSetup: (machine: Machine) => void;
}

const connection = {
  waiting: ["Waiting for machine", "Start the worker and wait for it to authenticate."],
  expired: ["Pairing expired", "Retry to generate a fresh enrollment code."],
  offline: ["Disconnected", "The worker enrolled but has no live connection. Check its service and network, or retry to pair it again."],
  connected: ["Connected", "Check client readiness in this machine’s client setup."],
  revoked: ["Pairing revoked", "Add a new machine to pair a replacement."],
} as const;

/** Present pairing tools and track connection separately from client setup. */
export function mountMachines(root: HTMLElement, options: MachineOptions): () => void {
  const view = new MachineView(options);
  root.replaceChildren(view.element);
  void view.refresh();
  return () => view.dispose();
}

class MachineView {
  private readonly scope = new AbortController();
  private readonly api: MachineAPI;
  private readonly name = element("input", "");
  private readonly createButton = submit("Generate instructions");
  private readonly checkouts: HTMLFieldSetElement;
  private readonly list = element("div", "machine-list");
  private readonly instructions = element("div", "");
  private readonly status = element("p", "");
  private readonly error = element("p", "chat-error");
  private machines: Machine[] = [];
  private checked = false;
  private busy = false;
  private poll?: AbortController;
  private timer?: ReturnType<typeof setTimeout>;
  private enrollment?: { id: string; scope: AbortController; expiry: ReturnType<typeof setTimeout> };
  readonly element: HTMLElement;

  constructor(private readonly options: MachineOptions) {
    this.api = new MachineAPI(options.operator, this.scope.signal);
    this.checkouts = checkoutScope(options.operator, this.scope.signal);
    this.status.setAttribute("role", "status");
    this.status.textContent = "Checking machine status…";
    this.error.setAttribute("role", "alert");
    this.element = element("main", "client-setup", element("h1", "", "Add a machine"), this.form(),
      button("Back to client setup", options.back), this.error, this.instructions,
      element("h2", "", "Machine connections"), this.status, this.list);
  }

  dispose(): void {
    this.scope.abort();
    this.stopPolling();
    this.clearEnrollment();
  }

  async refresh(): Promise<void> {
    if (this.busy || this.scope.signal.aborted) return;
    const poll = new AbortController();
    this.poll = poll;
    try {
      const machines = await this.api.list(poll.signal);
      if (poll.signal.aborted) return;
      this.updateStatus(machines);
    } catch (error) {
      if (poll.signal.aborted) return;
      this.checked = false;
      this.status.textContent = setupDenied(error)
        ? "Access denied. Check your management operator token."
        : "Could not check the machine connection. Check SinterGuild’s connection to the service. Checking again shortly.";
      this.renderMachines();
    } finally {
      if (!poll.signal.aborted) this.timer = setTimeout(() => void this.refresh(), 2_000);
    }
  }

  private updateStatus(machines: Machine[]): void {
    const changed = !this.checked || JSON.stringify(machines) !== JSON.stringify(this.machines);
    this.checked = true;
    this.machines = machines;
    const enrolled = machines.find(({ machineId }) => machineId === this.enrollment?.id);
    if (enrolled && enrolled.state !== "waiting") this.clearEnrollment();
    const status = machines.length ? "" : "No machines have been added.";
    if (this.status.textContent !== status) this.status.textContent = status;
    if (changed) this.renderMachines();
  }

  private form(): HTMLFormElement {
    this.name.required = true;
    this.name.autocomplete = "off";
    const form = element("form", "machine-create", field("Machine name", this.name), this.checkouts, this.createButton);
    form.autocomplete = "off";
    form.addEventListener("submit", event => {
      event.preventDefault();
      const name = this.name.value.trim();
      if (!name || [...name].length > 80 || /\p{Cc}/u.test(this.name.value)) {
        this.error.textContent = "Enter a machine name of 1–80 characters without control characters.";
        return;
      }
      void this.mutate("create", async () => {
        const connections = [...this.checkouts.querySelectorAll<HTMLInputElement>("input:checked")].map(input => input.value);
        const enrollment = await this.api.create(name, connections);
        if (this.scope.signal.aborted) return;
        this.name.value = "";
        for (const input of this.checkouts.querySelectorAll<HTMLInputElement>("input:checked")) input.checked = false;
        this.showEnrollment(enrollment, name);
      });
    });
    return form;
  }

  private renderMachines(): void {
    const rows = this.machines.map(machine => this.machineRow(machine));
    this.list.replaceChildren(...rows);
  }

  private machineRow(machine: Machine): HTMLElement {
    const { machineId, name, state } = machine;
    const [label, detail] = connection[state];
    const row = element("section", "machine-row", element("h3", "", name), element("small", "", machineId),
      element("p", "", this.checked ? label : "Status unavailable"));
    if (this.checked) row.append(element("p", "", detail));
    const actions = element("div", "setup-actions");
    if (state === "connected" && this.checked) {
      actions.append(button("Open client setup", () => this.options.openSetup(machine), "primary"));
    }
    if (state === "waiting" || state === "expired" || state === "offline") {
      actions.append(button("Retry pairing", () => void this.mutate("retry", async () => {
        this.showEnrollment(await this.api.retry(machineId), name);
      }, machineId)));
    }
    if (state !== "revoked") {
      actions.append(button("Revoke pairing", () => {
        if (window.confirm(`Revoke pairing for ${name} (${machineId})?`)) {
          void this.mutate("revoke", () => this.api.revoke(machineId), machineId);
        }
      }));
    }
    const controls = element("fieldset", "machine-actions", actions);
    controls.disabled = this.busy;
    row.append(controls);
    return row;
  }

  private async mutate(action: "create" | "retry" | "revoke", run: () => Promise<void>, id?: string): Promise<void> {
    if (this.busy || this.scope.signal.aborted) return;
    this.stopPolling();
    if (id && this.enrollment?.id === id) this.clearEnrollment();
    this.busy = this.name.disabled = this.createButton.disabled = true;
    this.checkouts.disabled = true;
    this.error.textContent = "";
    this.renderMachines();
    try {
      await run();
    } catch (error) {
      if (this.scope.signal.aborted) return;
      const messages = {
        create: "Could not add the machine. Check the connection list before trying again.",
        retry: "Could not retry the pairing. Check the machine’s current status and try again.",
        revoke: "Could not revoke the pairing. Check the machine’s current status and try again.",
      };
      this.error.textContent = setupDenied(error) ? "Access denied. Check your management operator token." : messages[action];
    } finally {
      if (!this.scope.signal.aborted) this.afterMutation();
    }
  }

  private afterMutation(): void {
    this.busy = this.name.disabled = this.createButton.disabled = false;
    this.checkouts.disabled = false;
    this.checked = false;
    this.status.textContent = this.enrollment ? "Waiting for machine" : "Checking machine status…";
    this.renderMachines();
    void this.refresh();
  }

  private stopPolling(): void {
    this.poll?.abort();
    clearTimeout(this.timer);
  }

  private showEnrollment(enrollment: MachineEnrollment, name: string): void {
    if (this.scope.signal.aborted) return;
    const remaining = enrollment.expiresAt - Date.now();
    if (remaining <= 0) {
      this.error.textContent = "The enrollment code expired. Retry the pairing to get a new code.";
      return;
    }
    this.clearEnrollment();
    const scope = new AbortController();
    const expiry = setTimeout(() => {
      this.clearEnrollment();
      this.error.textContent = "The enrollment code expired. Retry the pairing to get a new code.";
    }, Math.min(remaining, 2_147_483_647));
    this.enrollment = { id: enrollment.machineId, scope, expiry };
    this.instructions.replaceChildren(machineInstructions(enrollment, name, window.location.origin, scope.signal));
  }

  private clearEnrollment(): void {
    if (!this.enrollment) return;
    this.enrollment.scope.abort();
    clearTimeout(this.enrollment.expiry);
    this.enrollment = undefined;
    this.instructions.replaceChildren();
  }
}
