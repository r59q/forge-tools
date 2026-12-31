import { ChatPanel } from "./panel.js";
import type { ChatOptions, ChatProvider } from "./types.js";

export { defaultMachine, isPairedMachineId } from "./address.js";
export { ChatMachineOffline, ChatRequestError, httpChat, machineOffline } from "./provider.js";
export { billingMethod } from "./credentials.js";
export type { HTTPOptions } from "./provider.js";
export type {
  Agent, ChatAddress, ChatClientChoice, ChatMachine, ChatMetadata, ChatNavigation, ChatOptions, ChatProvider, ChatReadiness,
  ClientModelInfo, CredentialSource, InputAnswer,
  IslandPosition, MachineSpecs, MetadataPatch, NewAgent,
  Repository, SelectedRepository, TranscriptEvent,
} from "./types.js";

/** Mount an embeddable chat into an existing element and return its cleanup function. */
export function mountChat(host: HTMLElement, provider: ChatProvider, options: ChatOptions = {}): () => void {
  const chat = new ChatPanel(provider, options);
  host.replaceChildren(chat.element);
  return () => chat.dispose();
}
