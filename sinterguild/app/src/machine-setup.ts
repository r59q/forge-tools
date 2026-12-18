import { MachineAPI } from "./machine-api.js";
import type { Machine, MachineEnrollment } from "./machine-api.js";
import { SetupError, setupDenied } from "./setup-api.js";

type Action = "create" | "retry" | "revoke";

/** Machine directory and any enrollment material held for this visit. */
export interface MachineSetupState {
  machines: Machine[];
  checked: boolean;
  listError?: string;
  working?: Action;
  error?: string;
  enrollment?: { material: MachineEnrollment; name: string };
}

const accessDenied = "Access denied. Check your management operator token.";
const expired = "The enrollment code expired. Retry the pairing to get a new code.";
const failures = {
  create: "Could not add the machine. Check the connection list before trying again.",
  retry: "Could not retry the pairing. Check the machine’s current status and try again.",
  revoke: "Could not revoke the pairing. Check the machine’s current status and try again.",
};

/** Coordinate same-origin pairing requests, polling and code expiry for one screen. */
export class MachineSetupSession {
  private readonly scope = new AbortController();
  private readonly api: MachineAPI;
  private state: MachineSetupState = { machines: [], checked: false };
  private poll?: AbortController;
  private timer?: ReturnType<typeof setTimeout>;
  private expiry?: ReturnType<typeof setTimeout>;

  constructor(operator: string | undefined, private readonly publish: (state: MachineSetupState) => void) {
    this.api = new MachineAPI(operator, this.scope.signal);
  }

  /** Cancel requests and discard private material when the screen closes. */
  dispose(): void {
    this.scope.abort();
    this.stopPolling();
    this.clearEnrollment();
  }

  /** Read the machine directory and keep it current while the screen is open. */
  async refresh(): Promise<void> {
    if (this.state.working || this.scope.signal.aborted || this.poll) return;
    clearTimeout(this.timer);
    const poll = this.poll = new AbortController();
    try {
      const machines = await this.api.list(poll.signal);
      if (poll.signal.aborted) return;
      this.acceptListing(machines);
    } catch (error) {
      if (poll.signal.aborted) return;
      this.update({ checked: false, listError: setupDenied(error) ? accessDenied
        : "Could not check the machine connection. Check SinterGuild’s connection to the service. Checking again shortly." });
    } finally {
      if (!poll.signal.aborted) {
        this.poll = undefined;
        this.timer = setTimeout(() => void this.refresh(), 2_000);
      }
    }
  }

  /** Add a machine with checkout access limited to the selected connection IDs. */
  create(name: string, connectionIds: string[]): Promise<boolean> {
    return this.mutate("create", async () => {
      this.showEnrollment(await this.api.create(name, connectionIds), name);
    }, undefined, connectionIds.length > 0);
  }

  /** Issue a replacement code for a machine without a live connection. */
  retry(id: string): Promise<boolean> {
    const machine = this.findMachine(id);
    if (!machine || !canRetry(machine)) return Promise.resolve(false);
    return this.mutate("retry", async () => {
      this.showEnrollment(await this.api.retry(id), machine.name);
    }, id);
  }

  /** Retire a pairing and discard its setup material. */
  revoke(id: string): Promise<boolean> {
    const machine = this.findMachine(id);
    if (!machine || machine.state === "revoked") return Promise.resolve(false);
    return this.mutate("revoke", () => this.api.revoke(id), id);
  }

  /** Resolve the selected machine only while its connection is confirmed. */
  connectedMachine(id: string): Machine | undefined {
    if (this.scope.signal.aborted || !this.state.checked || this.state.working) return;
    const machine = this.findMachine(id);
    if (machine?.state === "connected") return machine;
  }

  private findMachine(id: string): Machine | undefined {
    return this.state.machines.find(({ machineId }) => machineId === id);
  }

  private acceptListing(machines: Machine[]): void {
    const id = this.state.enrollment?.material.machineId;
    const enrolled = machines.find(({ machineId }) => machineId === id);
    if (enrolled && enrolled.state !== "waiting") this.clearEnrollment();
    this.update({ machines, checked: true, listError: undefined });
  }

  private async mutate(action: Action, run: () => Promise<void>, id?: string, withCheckouts = false): Promise<boolean> {
    if (this.state.working || this.scope.signal.aborted) return false;
    this.stopPolling();
    if (id && this.state.enrollment?.material.machineId === id) this.clearEnrollment();
    this.update({ working: action, error: undefined });
    try {
      await run();
      return !this.scope.signal.aborted;
    } catch (error) {
      this.update({ error: mutateError(action, error, withCheckouts) });
      return false;
    } finally {
      this.update({ working: undefined, checked: false, listError: undefined });
      void this.refresh();
    }
  }

  private stopPolling(): void {
    clearTimeout(this.timer);
    this.poll?.abort();
    this.poll = undefined;
  }

  private showEnrollment(material: MachineEnrollment, name: string): void {
    if (this.scope.signal.aborted) return;
    this.clearEnrollment();
    if (material.expiresAt <= Date.now()) {
      this.update({ error: expired });
      return;
    }
    this.update({ enrollment: { material, name } });
    this.scheduleExpiry(material.expiresAt);
  }

  private scheduleExpiry(expiresAt: number): void {
    const remaining = expiresAt - Date.now();
    if (remaining <= 0) {
      this.clearEnrollment();
      this.update({ error: expired });
      return;
    }
    this.expiry = setTimeout(() => this.scheduleExpiry(expiresAt), Math.min(remaining, 2_147_483_647));
  }

  private clearEnrollment(): void {
    clearTimeout(this.expiry);
    if (this.state.enrollment) {
      this.state = { ...this.state, enrollment: undefined };
    }
  }

  private update(patch: Partial<MachineSetupState>): void {
    if (this.scope.signal.aborted) return;
    this.state = { ...this.state, ...patch };
    this.publish(this.state);
  }
}

/** Whether the current status permits replacing a machine's pairing. */
export function canRetry({ state }: Machine): boolean {
  return state === "waiting" || state === "expired" || state === "offline";
}

function mutateError(action: Action, error: unknown, withCheckouts: boolean): string {
  if (setupDenied(error)) return accessDenied;
  if (action === "create" && withCheckouts && error instanceof SetupError && error.status === 503) {
    return "Could not add the machine with checkout access. Check that checkout management and proxy access are configured, or pair without checkout access.";
  }
  return failures[action];
}
