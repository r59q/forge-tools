/** A forge repository is identified by its connection source and repository path. */
export type Repository = { source: string; path: string } | { localPath: string };

/** A selected forge repository supplied by the chat host. */
export interface SelectedRepository {
  sourceId: string;
  path: string;
}

/** The credential source used for billing an agent turn. */
export type CredentialSource = "environment" | "saved" | "account";

/** One model reported by a configured agent client. */
export interface ClientModelInfo {
  id: string;
  displayName: string;
  description?: string;
  efforts?: readonly string[];
  defaultEffort?: string;
}

/** A client and credential method available for new chats. */
export interface ChatClientChoice {
  client: string;
  label: string;
  credentialSource: CredentialSource;
  models?: readonly ClientModelInfo[];
}

/** A stable chat identity. An omitted machine ID selects the configured upstream. */
export interface ChatAddress {
  id: string;
  machineId?: string;
}

/** Hardware resources observed on a machine. */
export interface MachineSpecs {
  cpuCores?: number;
  ramBytes?: number;
  ramAvailableBytes?: number;
  gpuAvailable?: boolean;
  gpuName?: string;
}

/** A destination offered in New chat. The configured upstream has ID "default". */
export interface ChatMachine {
  id: string;
  label: string;
  /** Approved forge connection IDs for paired machine checkouts. Omitted when unrestricted or unknown. */
  connectionIds?: readonly string[];
  /** Live hardware resources reported when the machine is reachable. */
  specs?: MachineSpecs;
}

/** Readiness for the selected machine and the host's current subscriber. */
export interface ChatReadiness {
  clients: readonly ChatClientChoice[];
  message: string;
}

/** Connect the active chat to host navigation. */
export interface ChatNavigation {
  current(): ChatAddress | undefined;
  push(address: ChatAddress): void;
  subscribe(open: (address?: ChatAddress) => void): () => void;
}

/** Configure how new chats choose their workspace and client. */
export interface ChatOptions {
  /** Limit new workspaces to these forge repositories. Omit for manual workspace entry. */
  repositories?: readonly SelectedRepository[];
  /** Ready client and credential pairs. Omit for the standalone client defaults. */
  clients?: readonly ChatClientChoice[];
  /** Offer machine selection and load clients for the chosen machine. */
  machines?: {
    choices: readonly ChatMachine[];
    readiness: (machineId: string, signal: AbortSignal) => Promise<ChatReadiness>;
  };
  /** Restore and publish the selected chat address. */
  navigation?: ChatNavigation;
}

/** The conversation information returned by forge-agents. */
export interface Agent extends ChatAddress {
  client: string;
  model: string;
  effort: string;
  parent: string;
  state: string;
  turns: number;
  updatedAt: string;
  workspace?: { kind: string; checkout?: string } | null;
}

/** The settings for a new conversation. An omitted workspace is a scratch directory. */
export interface NewAgent {
  /** Route creation to this machine. Omit for the configured upstream. */
  machineId?: string;
  client: string;
  credentialSource?: CredentialSource;
  model?: string;
  effort?: string;
  workspace?: { kind: "checkout"; repository: Repository };
  policy?: { mode: "read_only"; ask: boolean };
}

/** A stored forge-agents transcript event. Protobuf encodes int64 sequences as strings. */
export interface TranscriptEvent {
  seq: string;
  time: string;
  turn: number;
  kind: string;
  role?: string;
  text?: string;
  toolId?: string;
  toolName?: string;
  input?: string;
  isError?: boolean;
  requestId?: string;
  requestKind?: string;
  allow?: boolean;
  status?: string;
  truncated?: boolean;
  usage?: { inputTokens?: string; outputTokens?: string; cachedTokens?: string; costUsd?: number } | null;
}

/** A reply to a question or a decision on a permission request. */
export interface InputAnswer {
  text?: string;
  allow?: boolean;
}

/** Coordinates stored for a future island view. */
export interface IslandPosition {
  x: number;
  y: number;
  z: number;
}

/** Display preferences owned by forge-chat for one conversation. */
export interface ChatMetadata extends ChatAddress {
  archived?: boolean;
  links?: { ids?: string[] } | null;
  islandPosition?: IslandPosition | null;
}

/** An independent update to one or more display preferences. */
export type MetadataPatch = Omit<ChatMetadata, keyof ChatAddress>;

/** Data source for an embedded chat. Implementations should honor cancellation. */
export interface ChatProvider {
  agents(signal: AbortSignal): Promise<Agent[]>;
  metadata(signal: AbortSignal): Promise<ChatMetadata[]>;
  create(spec: NewAgent, signal: AbortSignal): Promise<Agent>;
  get(id: string, signal: AbortSignal, machineId?: string): Promise<Agent>;
  send(id: string, text: string, signal: AbortSignal, machineId?: string): Promise<Agent>;
  answer(id: string, requestId: string, answer: InputAnswer, signal: AbortSignal, machineId?: string): Promise<Agent>;
  stop(id: string, signal: AbortSignal, machineId?: string): Promise<Agent>;
  update(id: string, patch: MetadataPatch, signal: AbortSignal, machineId?: string): Promise<ChatMetadata>;
  stream(id: string, after: string, signal: AbortSignal, machineId?: string): AsyncIterable<TranscriptEvent>;
}
