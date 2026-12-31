import { defaultMachine, isPairedMachineId } from "./address.js";
import type { Agent, ChatAddress, ChatMetadata, ChatProvider, TranscriptEvent } from "./types.js";

const errorMessages: Record<string, string> = {
  checkout_not_configured:
    "This machine does not have checkout access configured. Pair it with forge connection access to create repository chats.",
  checkout_connection_denied:
    "This machine does not have checkout access to this repository’s forge connection.",
};

/** An HTTP status returned by forge-chat. */
export class ChatRequestError extends Error {
  constructor(readonly status: number, readonly code?: string) {
    super(code && Object.hasOwn(errorMessages, code) ? errorMessages[code]! : `Chat request failed (${status})`);
  }
}

/** The addressed worker has no live connection. */
export class ChatMachineOffline extends Error {
  constructor() {
    super("This machine is offline.");
  }
}

async function errorCode(response: Response): Promise<string | undefined> {
  if (!response.headers.get("Content-Type")?.startsWith("application/json")) return undefined;
  const body = await response.json().catch(() => undefined) as { code?: unknown } | undefined;
  return typeof body?.code === "string" ? body.code : undefined;
}

/** Recognize Forge Chat's offline response. Callers should discard its body. */
export async function machineOffline(response: Response): Promise<boolean> {
  return response.status === 503 && await errorCode(response) === "machine_offline";
}

/** Configure the service address and optional browser-facing bearer token. */
export interface HTTPOptions {
  baseURL?: string;
  /** Optional bearer token provider. Omit or return empty string to authenticate with same-origin cookies. */
  token?: () => string;
  /** Optional subscriber proof for agent requests, including transcript streams. */
  subscriberToken?: () => string;
  /** Paired machines to include in agent and metadata listings alongside the configured upstream. */
  machineIds?: readonly string[];
  /** Include the built-in default upstream in agent and metadata listings (defaults to true). */
  includeDefault?: boolean;
}

/** Create a data source for forge-chat's REST and NDJSON API. */
export function httpChat(options: HTTPOptions): ChatProvider {
  const request = chatRequest(options);
  const machines = [
    ...(options.includeDefault === false ? [] : [undefined]),
    ...new Set(options.machineIds),
  ];
  const agents = "/agents";
  const metadata = "/chat-metadata";
  const agentPath = (id: string) => agents + "/" + encodeURIComponent(id);
  const json = async <T>(path: string, signal: AbortSignal, machineId?: string, method?: string, body?: unknown): Promise<T> =>
    (await request(path, signal, machineId, method, body)).json();
  const entry = async <T extends ChatAddress>(
    path: string, signal: AbortSignal, machineId?: string, method?: string, body?: unknown,
  ): Promise<T> => addressed(await json<T>(path, signal, machineId, method, body), machineId);

  return {
    agents: signal => listAcross(machines, async machine =>
      (await json<{ agents?: Agent[] }>(agents, signal, machine)).agents ?? []),
    metadata: signal => listAcross(machines, async machine =>
      (await json<{ chats?: ChatMetadata[] }>(metadata, signal, machine)).chats ?? []),
    create({ machineId, ...body }, signal) {
      return entry(agents, signal, machineId, "POST", body);
    },
    get: (id, signal, machine) => entry(agentPath(id), signal, machine),
    send: (id, text, signal, machine) => entry(agentPath(id) + "/messages", signal, machine, "POST", { text }),
    answer: (id, requestId, body, signal, machine) =>
      entry(agentPath(id) + "/inputs/" + encodeURIComponent(requestId), signal, machine, "POST", body),
    stop: (id, signal, machine) => entry(agentPath(id) + "/stop", signal, machine, "POST", {}),
    update: (id, body, signal, machine) => entry(metadata + "/" + encodeURIComponent(id), signal, machine, "PATCH", body),
    async *stream(id, after, signal, machine) {
      const response = await request(agentPath(id) + "/stream?after=" + encodeURIComponent(after), signal, machine);
      if (!response.body) throw new Error("The service did not return a transcript stream");
      yield* readEvents(response.body);
    },
  };
}

function buildChatHeaders(options: HTTPOptions, path: string, hasBody: boolean): Headers {
  const headers = new Headers();
  const token = options.token?.().trim();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  const subscriber = path.startsWith("/agents") && options.subscriberToken?.().trim();
  if (subscriber) headers.set("X-Forge-Subscriber-Token", subscriber);
  if (hasBody) headers.set("Content-Type", "application/json");
  return headers;
}

function chatRequest(options: HTTPOptions) {
  const base = (options.baseURL ?? "").replace(/\/$/, "");
  return async (path: string, signal: AbortSignal, machineId?: string, method = "GET", body?: unknown): Promise<Response> => {
    const headers = buildChatHeaders(options, path, body !== undefined);
    const response = await fetch(base + machinePath(machineId) + path, {
      method, headers, signal, body: JSON.stringify(body),
      credentials: "same-origin", redirect: "error", cache: "no-store",
    });
    if (!response.ok) {
      const code = [400, 404, 503].includes(response.status) ? await errorCode(response) : undefined;
      if (!response.bodyUsed) await response.body?.cancel();
      if (response.status === 503 && code === "machine_offline") throw new ChatMachineOffline();
      throw new ChatRequestError(response.status, code && Object.hasOwn(errorMessages, code) ? code : undefined);
    }
    return response;
  };
}

function machinePath(machineId: string | undefined): string {
  if (machineId === undefined || machineId === defaultMachine) return "/v1";
  if (!isPairedMachineId(machineId)) throw new Error("Invalid chat machine ID");
  return "/v1/chat-machines/" + machineId;
}

function addressed<T extends ChatAddress>(entry: T, machineId: string | undefined): T {
  const result = { ...entry };
  if (isPairedMachineId(machineId)) result.machineId = machineId;
  else delete result.machineId;
  return result;
}

async function listAcross<T extends ChatAddress>(
  machines: readonly (string | undefined)[], list: (machine: string | undefined) => Promise<T[]>,
): Promise<T[]> {
  const results = await Promise.allSettled(machines.map(async machine => (await list(machine)).map(entry => addressed(entry, machine))));
  const available = results.filter(result => result.status === "fulfilled");
  const first = results[0];
  if (!available.length && first?.status === "rejected") throw first.reason;
  return available.flatMap(result => result.value);
}

/** Decode complete NDJSON records, including records split across network chunks. */
export async function* readEvents(body: ReadableStream<Uint8Array<ArrayBuffer>>): AsyncGenerator<TranscriptEvent> {
  const reader = body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let pending = "";
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;

      const lines = (pending + decoder.decode(value, { stream: true })).split("\n");
      pending = lines.pop() ?? "";
      for (const line of lines) {
        if (line.trim()) yield parseEvent(line);
      }
    }
    // A cut mid-record must reconnect from the last complete sequence.
    if ((pending + decoder.decode()).trim()) throw new Error("Incomplete transcript record");
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

function parseEvent(line: string): TranscriptEvent {
  const { event } = JSON.parse(line) as { event?: TranscriptEvent };
  if (!event || typeof event.seq !== "string" || !/^\d{1,19}$/.test(event.seq)) {
    throw new Error("Invalid transcript record");
  }
  return event;
}
