import { requestAuth } from "./request-auth.js";
import { SetupError } from "./setup-api.js";

const machinesPath = "/api/setup/v1/machines";
const states = ["waiting", "expired", "offline", "connected", "revoked"] as const;

/** An operator-visible pairing and its authenticated connection state. */
export interface Machine {
  machineId: string;
  name: string;
  state: typeof states[number];
  connectionIds?: readonly string[];
}

/** Setup material produced for the operator by an enrollment service. */
export interface MachineInstructions {
  compose: string;
  commands: string;
  prerequisites: string[];
  sinterGuildUrl: string;
}

/** Private material available only on issuance or retry. */
export interface MachineEnrollment {
  machineId: string;
  enrollmentCode: string;
  expiresAt: number;
  instructions?: MachineInstructions;
}

function isMachineId(id: unknown): id is string {
  return typeof id === "string" && /^[0-9a-f]{32}$/.test(id);
}

function machinePath(id: string): string {
  if (!isMachineId(id)) throw new Error("Invalid machine ID");
  return `${machinesPath}/${id}`;
}

/** Call the operator-only machine enrollment routes. */
export class MachineAPI {
  constructor(private readonly token: string | undefined, private readonly signal: AbortSignal) {}

  /** Read connection states without retrieving enrollment credentials. */
  async list(signal: AbortSignal): Promise<Machine[]> {
    const response = await this.request(machinesPath, "GET", signal);
    const data = await response.json() as { machines?: unknown };
    if (!Array.isArray(data?.machines)) throw new Error("Invalid machine listing");
    const machines = data.machines.map(parseMachine);
    if (new Set(machines.map(({ machineId }) => machineId)).size !== machines.length) {
      throw new Error("Duplicate machine ID");
    }
    return machines;
  }

  /** Register a new machine and issue an enrollment code. */
  async create(name: string, connectionIds: string[] = []): Promise<MachineEnrollment> {
    const body = connectionIds.length ? { name, connectionIds } : { name };
    return parseEnrollment(await this.request(machinesPath, "POST", this.signal, body));
  }

  /** Replace the credentials for a machine that has no live connection. */
  async retry(id: string): Promise<MachineEnrollment> {
    const enrollment = await parseEnrollment(await this.request(machinePath(id) + "/retry", "POST", this.signal));
    if (enrollment.machineId !== id) throw new Error("Mismatched machine ID");
    return enrollment;
  }

  /** Retire the given machine identity. */
  async revoke(id: string): Promise<void> {
    const response = await this.request(machinePath(id), "DELETE", this.signal);
    await response.body?.cancel();
  }

  private async request(
    path: string, method: string, signal: AbortSignal, body?: { name: string; connectionIds?: string[] },
  ): Promise<Response> {
    const { headers, credentials } = requestAuth(this.token);
    if (body) headers.set("Content-Type", "application/json");
    const response = await fetch(path, {
      method, headers, body: JSON.stringify(body), signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
      cache: "no-store", credentials, redirect: "error",
    });
    if (!response.ok) {
      await response.body?.cancel();
      throw new SetupError(response.status);
    }
    return response;
  }
}

function parseMachine(value: unknown): Machine {
  const { machineId, name, state, connectionIds } = (value ?? {}) as Machine;
  if (!isMachineId(machineId) || typeof name !== "string" || !name.trim() || !states.includes(state)) {
    throw new Error("Invalid machine status");
  }
  if (connectionIds !== undefined) {
    if (!Array.isArray(connectionIds) || connectionIds.some(id => typeof id !== "string" || !id.trim())) {
      throw new Error("Invalid machine status");
    }
    return { machineId, name, state, connectionIds };
  }
  return { machineId, name, state };
}

async function parseEnrollment(response: Response): Promise<MachineEnrollment> {
  const data = await response.json() as Omit<MachineEnrollment, "expiresAt"> & { expiresAt: string };
  const { machineId, enrollmentCode, expiresAt, instructions } = data ?? {};
  const expiry = typeof expiresAt === "string" ? Date.parse(expiresAt) : NaN;
  if (!isMachineId(machineId) || typeof enrollmentCode !== "string" || !enrollmentCode.trim() || !Number.isFinite(expiry)) {
    throw new Error("Invalid machine enrollment");
  }
  return { machineId, enrollmentCode, expiresAt: expiry, instructions: parseInstructions(instructions, enrollmentCode) };
}

function parseInstructions(value: unknown, code: string): MachineInstructions | undefined {
  if (value === undefined) return undefined;
  const { compose, commands, prerequisites, sinterGuildUrl } = (value ?? {}) as MachineInstructions;
  if (!Array.isArray(prerequisites) || [compose, commands, ...prerequisites].some(
    item => typeof item !== "string" || !item.trim() || item.includes(code),
  )) {
    throw new Error("Invalid machine instructions");
  }
  return { compose, commands, prerequisites, sinterGuildUrl: parsePublicURL(sinterGuildUrl, code) };
}

function parsePublicURL(value: unknown, code: string): string {
  const url = typeof value === "string" ? URL.parse(value) : null;
  if (!url || !["http:", "https:"].includes(url.protocol) || url.username || url.password || url.search || url.hash
    || url.href.includes(code) || decodeURIComponent(url.pathname).includes(code)) {
    throw new Error("Invalid SinterGuild URL");
  }
  return url.href;
}
