import { isMachineReady, MachineAPI } from "./machine-api.js";
import type { Machine, MachineEnrollment } from "./machine-api.js";
import { SetupError, setupDenied } from "./setup-api.js";

type Action = "create" | "enable_default" | "retry" | "revoke";

/** Non-secret pairing progress feedback shown after an enrollment code is redeemed. */
export interface PairingNotice {
  machineId: string;
  name: string;
  state: "connecting" | "connected";
}

/** Display status for a machine row, distinguishing initial startup from disconnects. */
export type MachineDisplayState = Machine["state"] | "connecting" | "unknown";

/** Machine directory and any enrollment material held for this visit. */
export interface MachineSetupState {
  machines: Machine[];
  checked: boolean;
  listError?: string;
  working?: Action;
  error?: string;
  enrollment?: { material: MachineEnrollment; name: string };
  connectingIds: readonly string[];
  notice?: PairingNotice;
}

const accessDenied = "Access denied. Check your management operator token.";
const expired = "The enrollment code expired. Retry the pairing to get a new code.";
const failures = {
  create: "Could not add the machine. Check the connection list before trying again.",
  enable_default: "Could not add the built-in server. Check SinterGuild’s connection to the service and try again.",
  retry: "Could not retry the pairing. Check the machine’s current status and try again.",
  revoke: "Could not revoke the pairing. Check the machine’s current status and try again.",
};

/** Coordinate same-origin pairing requests, polling and code expiry for one screen. */
export class MachineSetupSession {
  private readonly scope = new AbortController();
  private readonly api: MachineAPI;
  private state: MachineSetupState = { machines: [], checked: false, connectingIds: [] };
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
    this.state = { ...this.state, connectingIds: [], notice: undefined };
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

  /** Explicitly enable the deployment's built-in server as an active machine. */
  enableDefault(name: string): Promise<boolean> {
    return this.mutate("enable_default", async () => {
      await this.api.enableDefault(name);
    });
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
    return this.mutate("revoke", async () => {
      await this.api.revoke(id);
      this.removeConnecting(id);
    }, id);
  }

  /** Resolve the selected machine only while its connection is confirmed or built-in. */
  connectedMachine(id: string): Machine | undefined {
    if (this.scope.signal.aborted || !this.state.checked || this.state.working) return;
    const machine = this.findMachine(id);
    if (machine && isMachineReady(machine)) return machine;
  }

  private findMachine(id: string): Machine | undefined {
    return this.state.machines.find(({ machineId }) => machineId === id);
  }

  private acceptListing(machines: Machine[]): void {
    const enrolledId = this.state.enrollment?.material.machineId;
    const enrolled = enrolledId ? machines.find(({ machineId }) => machineId === enrolledId) : undefined;
    if (enrolled && enrolled.state !== "waiting") this.clearEnrollment();
    const connectingIds = nextConnecting(machines, this.state.machines, this.state.connectingIds, enrolledId);
    const notice = nextNotice(machines, connectingIds, enrolledId, this.state.notice);
    this.update({ machines, checked: true, listError: undefined, connectingIds, notice });
  }

  private async mutate(action: Action, run: () => Promise<void>, id?: string, withCheckouts = false): Promise<boolean> {
    if (this.state.working || this.scope.signal.aborted) return false;
    this.stopPolling();
    if (id && this.state.enrollment?.material.machineId === id) this.clearEnrollment();
    const clearNotice = !id || this.state.notice?.machineId === id;
    this.update({ working: action, error: undefined, ...(clearNotice ? { notice: undefined } : {}) });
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
    this.removeConnecting(material.machineId);
    if (material.expiresAt <= Date.now()) {
      this.update({ error: expired, notice: undefined });
      return;
    }
    this.update({ enrollment: { material, name }, notice: undefined });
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

  private removeConnecting(id: string): void {
    if (this.state.connectingIds.includes(id)) {
      this.state = { ...this.state, connectingIds: this.state.connectingIds.filter(item => item !== id) };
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

/** Derive the operator-facing status for one machine from the current session state. */
export function machineDisplayState(
  machine: Machine,
  state: Pick<MachineSetupState, "checked" | "connectingIds">,
): MachineDisplayState {
  if (!state.checked) return "unknown";
  if (machine.state === "offline" && state.connectingIds.includes(machine.machineId)) return "connecting";
  return machine.state;
}

function nextConnecting(
  machines: readonly Machine[],
  previous: readonly Machine[],
  connectingIds: readonly string[],
  enrolledId?: string,
): string[] {
  const waiting = new Set(previous.filter(({ state }) => state === "waiting").map(({ machineId }) => machineId));
  const connecting = new Set(connectingIds);
  return machines
    .filter(({ machineId, state }) => state === "offline"
      && (connecting.has(machineId) || waiting.has(machineId) || machineId === enrolledId))
    .map(({ machineId }) => machineId);
}

function nextNotice(
  machines: readonly Machine[],
  connectingIds: readonly string[],
  enrolledId: string | undefined,
  current?: PairingNotice,
): PairingNotice | undefined {
  const enrolled = enrolledId ? machines.find(({ machineId }) => machineId === enrolledId) : undefined;
  if (enrolled && enrolled.state !== "waiting") return enrolledNotice(enrolled);
  if (!current) return undefined;
  const target = machines.find(({ machineId }) => machineId === current.machineId);
  if (!target) return undefined;
  if (target.state === "connected") return { machineId: target.machineId, name: target.name, state: "connected" };
  if (current.state === "connecting" && target.state === "offline" && connectingIds.includes(target.machineId)) {
    return { machineId: target.machineId, name: target.name, state: "connecting" };
  }
  return undefined;
}

function enrolledNotice(machine: Machine): PairingNotice | undefined {
  if (machine.state === "offline") return { machineId: machine.machineId, name: machine.name, state: "connecting" };
  if (machine.state === "connected") return { machineId: machine.machineId, name: machine.name, state: "connected" };
  return undefined;
}

function mutateError(action: Action, error: unknown, withCheckouts: boolean): string {
  if (setupDenied(error)) return accessDenied;
  if (action === "create" && withCheckouts && error instanceof SetupError && error.status === 503) {
    return "Could not add the machine with checkout access. Check that checkout management and proxy access are configured, or pair without checkout access.";
  }
  return failures[action];
}
