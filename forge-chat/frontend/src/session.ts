import { chatKey } from "./address.js";
import { ChatCatalog } from "./chats.js";
import { followChat } from "./live.js";
import { Transcript } from "./transcript.js";
import type { TranscriptChange } from "./transcript.js";
import type { Agent, ChatAddress, ChatNavigation, ChatProvider, InputAnswer, MetadataPatch, NewAgent } from "./types.js";

/** A selected session owns its stream, cursor and pending requests. */
export interface OpenSession {
  address: ChatAddress;
  agent?: Agent;
  transcript: Transcript;
  stream: AbortController;
}

/** Coordinate the catalog, live session and actions for a single authorized workspace. */
export class ChatSession {
  readonly catalog = new ChatCatalog();
  readonly lifetime = new AbortController();
  current?: OpenSession;
  status = "";
  error = "";
  listing = "Loading chats…";
  private unsubscribe?: () => void;
  private timer?: ReturnType<typeof setInterval>;
  private refreshing = false;

  constructor(
    private readonly provider: ChatProvider,
    private readonly navigation: ChatNavigation | undefined,
    private readonly changed: (change?: TranscriptChange) => void,
  ) {}

  /** Restore the bookmark and keep the catalog in sync until disposal. */
  start(): void {
    this.select(this.navigation?.current());
    this.unsubscribe = this.navigation?.subscribe(address => this.select(address));
    void this.refresh();
    this.timer = setInterval(() => void this.refresh(), 4_000);
  }

  /** Cancel streams, polling, navigation listeners and outstanding requests. */
  dispose(): void {
    this.unsubscribe?.();
    clearInterval(this.timer);
    this.lifetime.abort();
    this.current?.stream.abort();
  }

  /** Open a chat and publish its public address in host history. */
  choose({ id, machineId }: ChatAddress): void {
    const address = { id, machineId };
    if (this.select(address)) this.navigation?.push(address);
  }

  /** Show the other archive filter without changing the open session. */
  toggleArchived(): void {
    this.catalog.showArchived = !this.catalog.showArchived;
    this.changed();
  }

  private select(address?: ChatAddress): boolean {
    if (this.lifetime.signal.aborted || !this.catalog.select(address)) return false;
    this.current?.stream.abort();
    this.current = undefined;
    this.error = "";
    this.status = address ? "Opening chat…" : "";
    if (address) this.open(address);
    this.changed();
    return true;
  }

  private open(address: ChatAddress): void {
    const stream = new AbortController();
    const transcript = new Transcript();
    this.current = { address, stream, transcript };
    void followChat(this.provider, address, transcript, stream.signal, {
      event: change => this.changed(change),
      agent: agent => this.accept(agent),
      status: text => {
        this.status = text;
        this.changed();
      },
    });
  }

  private async refresh(): Promise<void> {
    if (this.refreshing) return;
    this.refreshing = true;
    const { signal } = this.lifetime;
    const version = this.catalog.version;
    try {
      const [agents, metadata] = await Promise.all([this.provider.agents(signal), this.provider.metadata(signal)]);
      if (signal.aborted) return;
      this.catalog.replace(agents, metadata, version);
      this.listing = "";
    } catch (error) {
      this.listing = failure(error);
    } finally {
      this.refreshing = false;
      if (!signal.aborted) this.changed();
    }
  }

  /** Create and select a session after the provider accepts the chosen settings. */
  create(spec: NewAgent): Promise<boolean> {
    return this.perform(async signal => {
      const agent = await this.provider.create(spec, signal);
      this.accept(agent);
      this.choose(agent);
    });
  }

  /** Send a message to the addressed session. */
  send(address: ChatAddress, text: string): Promise<boolean> {
    return this.perform(async signal => this.accept(await this.provider.send(address.id, text, signal, address.machineId)), address);
  }

  /** Stop the addressed agent. */
  stop(address: ChatAddress): Promise<boolean> {
    return this.perform(async signal => this.accept(await this.provider.stop(address.id, signal, address.machineId)), address);
  }

  /** Reply to an input request on its owning machine. */
  answer(address: ChatAddress, request: string, reply: InputAnswer): Promise<boolean> {
    return this.perform(async signal => this.accept(await this.provider.answer(address.id, request, reply, signal, address.machineId)),
      address);
  }

  /** Update the session's stored display preferences. */
  patch(address: ChatAddress, value: MetadataPatch): Promise<boolean> {
    return this.perform(async signal => {
      const metadata = await this.provider.update(address.id, value, signal, address.machineId);
      if (signal.aborted) return;
      this.catalog.save(metadata);
      this.changed();
    }, address);
  }

  private async perform(action: (signal: AbortSignal) => Promise<void>, address?: ChatAddress): Promise<boolean> {
    const { signal } = this.lifetime;
    this.error = "";
    this.changed();
    try {
      await action(signal);
      return !signal.aborted;
    } catch (error) {
      if (!signal.aborted && (!address || this.current && chatKey(this.current.address) === chatKey(address))) {
        this.error = failure(error);
        this.changed();
      }
      return false;
    }
  }

  private accept(agent: Agent): void {
    if (this.lifetime.signal.aborted) return;
    this.catalog.accept(agent);
    if (this.current && chatKey(this.current.address) === chatKey(agent)) this.current.agent = this.catalog.active;
    this.changed();
  }
}

function failure(error: unknown): string {
  return error instanceof Error ? error.message : "The chat service could not complete the request.";
}
