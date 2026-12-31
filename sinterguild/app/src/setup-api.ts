import { defaultMachine, isPairedMachineId, machineOffline } from "../../../forge-chat/frontend/src/index.js";
import { clientStatuses } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import { requestAuth } from "./request-auth.js";

/** An operator action on the saved key for a client. */
export type KeyAction = "verify" | "save" | "remove";

/** The API key source to use for shared billing. */
export type SharedSource = "saved" | "environment";

/** An explicit action on the connected subscriber's provider session. */
export type ProviderAction = "start" | "complete" | "cancel" | "sign-out";

/** An HTTP failure from the setup service. Response details are kept out of the UI. */
export class SetupError extends Error {
  constructor(readonly status: number, readonly offline = false) {
    super(offline ? "This machine is offline." : `Setup request failed (${status})`);
  }
}

/** Safe provider-native sign-in progress for the current subscriber. */
export interface SignInProgress {
  phase: "pending" | "completed" | "cancelled" | "expired" | "denied";
  instruction?: string;
  acceptsInput?: boolean;
}

/** Call the same-origin, write-only client setup API. */
export class SetupAPI {
  private readonly path: string;

  constructor(private readonly token?: string, private readonly signal?: AbortSignal, machineId?: string) {
    if (machineId !== undefined && machineId !== defaultMachine && !isPairedMachineId(machineId)) {
      throw new Error("Invalid setup machine ID");
    }
    const machine = isPairedMachineId(machineId) ? `/chat-machines/${machineId}` : "";
    this.path = `/api/setup/v1${machine}/clients`;
  }

  /** Read shared readiness or, with subscriber proof or session account mode, account readiness. */
  async listing(subscriber?: string | boolean, signal?: AbortSignal): Promise<ClientStatus[]> {
    const proof = typeof subscriber === "string" ? subscriber.trim() : "";
    const account = subscriber === true || Boolean(proof);
    const path = account ? "?source=account" : "";
    const response = await this.request(path, "GET", { subscriber: proof || undefined, signal });
    return clientStatuses(await response.json());
  }

  /** Verify, save or remove an API key without returning credential material. */
  async key(client: Client, action: KeyAction, key?: string, signal?: AbortSignal): Promise<void> {
    const routes = { verify: ["/key/verify", "POST"], save: ["/key", "PUT"], remove: ["/key", "DELETE"] } as const;
    const [path, method] = routes[action];
    const response = await this.request(`/${client}${path}`, method, { body: key === undefined ? undefined : { key }, signal });
    await response.body?.cancel();
  }

  /** Set the effective shared credential method. */
  async source(client: Client, source: SharedSource, signal?: AbortSignal): Promise<void> {
    const response = await this.request(`/${client}/source`, "PUT", { body: { source }, signal });
    await response.body?.cancel();
  }

  /** Advance the provider flow or read its current progress. */
  async native(
    client: Client, subscriber: string | undefined, action?: ProviderAction, signal?: AbortSignal, input?: string,
  ): Promise<SignInProgress> {
    const suffix = action ? `/${action}` : "";
    const body = action === "complete" ? { input: input ?? "" } : undefined;
    const response = await this.request(`/${client}/sign-in${suffix}`, action ? "POST" : "GET", { subscriber, body, signal });
    const { phase, instruction, acceptsInput } = await response.json() as SignInProgress;
    if (!["pending", "completed", "cancelled", "expired", "denied"].includes(phase)) {
      throw new Error("Invalid sign-in progress");
    }
    if (phase !== "pending") return { phase };
    return {
      phase,
      ...(typeof instruction === "string" ? { instruction } : {}),
      ...(acceptsInput === true ? { acceptsInput: true } : {}),
    };
  }

  private async request(path: string, method: string, options: RequestOptions): Promise<Response> {
    const { headers, credentials } = requestAuth(this.token, options.subscriber);
    if (options.body) headers.set("Content-Type", "application/json");
    // Allow time for the CLI's 20-second device prompt and the providers' 10-second readiness checks.
    const signals = [options.signal, this.signal, AbortSignal.timeout(30_000)].filter(signal => signal !== undefined);
    const response = await fetch(this.path + path, {
      method, headers, body: JSON.stringify(options.body), signal: AbortSignal.any(signals),
      cache: "no-store", credentials, redirect: "error",
    });
    if (!response.ok) {
      const offline = await machineOffline(response);
      if (!response.bodyUsed) await response.body?.cancel();
      throw new SetupError(response.status, offline);
    }
    return response;
  }
}

interface RequestOptions {
  subscriber?: string;
  body?: { key: string } | { source: string } | { input: string };
  signal?: AbortSignal;
}

/** Report whether setup rejected the caller's authority. */
export function setupDenied(error: unknown): boolean {
  return error instanceof SetupError && [401, 403].includes(error.status);
}
