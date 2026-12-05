import { chatKey, sameMachine } from "./address.js";
import { ChatView } from "./chat-view.js";
import { ChatCatalog } from "./chats.js";
import { createForm } from "./create.js";
import { element } from "./dom.js";
import { followChat } from "./live.js";
import { Sidebar } from "./sidebar.js";
import { Transcript } from "./transcript.js";
import { TranscriptView } from "./transcript-view.js";
import type { Agent, ChatAddress, ChatNavigation, ChatOptions, ChatProvider, MetadataPatch } from "./types.js";

interface ActiveChat {
  address: ChatAddress;
  view: ChatView;
  stream: AbortController;
}

export class ChatPanel {
  readonly element: HTMLElement;
  private readonly abort = new AbortController();
  private readonly error = element("p", "chat-error");
  private readonly catalogError = element("p", "chat-error");
  private readonly status = element("p", "stream-state");
  private readonly main = element("main", "chat-main");
  private readonly body = element("div", "chat-body");
  private readonly sidebar: Sidebar;
  private readonly timer: ReturnType<typeof setInterval>;
  private readonly catalog = new ChatCatalog();
  private readonly navigation?: ChatNavigation;
  private readonly unsubscribe?: () => void;
  private readonly machineName: (agent: Agent) => string | undefined;
  private active?: ActiveChat;
  private refreshing = false;
  private catalogKey = "";

  constructor(private readonly provider: ChatProvider, options: ChatOptions) {
    this.navigation = options.navigation;
    this.machineName = agent => agent.machineId
      ? options.machines?.choices.find(({ id }) => id === agent.machineId)?.label ?? agent.machineId
      : undefined;
    const create = createForm(spec => this.perform(async signal => {
      const agent = await provider.create(spec, signal);
      this.accept(agent);
      this.choose(agent);
    }), options, this.abort.signal);
    this.sidebar = new Sidebar(create, address => this.choose(address), () => {
      this.catalog.showArchived = !this.catalog.showArchived;
      this.renderCatalog();
    }, this.machineName);
    this.error.setAttribute("role", "alert");
    this.catalogError.setAttribute("role", "status");
    this.body.append(element("p", "empty-chat", "Select a chat or start a new one."));
    this.status.setAttribute("role", "status");
    this.main.append(this.catalogError, this.error, this.status, this.body);
    this.element = element("div", "forge-chat", this.sidebar.element, this.main);
    this.select(this.navigation?.current());
    this.unsubscribe = this.navigation?.subscribe(address => this.select(address));
    this.renderCatalog();
    void this.refresh();
    this.timer = setInterval(() => void this.refresh(), 4_000);
  }

  dispose(): void {
    this.unsubscribe?.();
    clearInterval(this.timer);
    this.abort.abort();
    this.active?.stream.abort();
    this.element.remove();
  }

  private choose({ id, machineId }: ChatAddress): void {
    const address = { id, machineId };
    if (this.select(address)) this.navigation?.push(address);
  }

  private select(address?: ChatAddress): boolean {
    if (this.abort.signal.aborted || !this.catalog.select(address)) return false;
    this.active?.stream.abort();
    this.active = undefined;
    this.error.textContent = "";
    this.status.textContent = address ? "Opening chat…" : "";
    this.body.replaceChildren();
    if (address) this.open(address);
    else this.body.append(element("p", "empty-chat", "Select a chat or start a new one."));
    this.renderCatalog();
    return true;
  }

  private open(address: ChatAddress): void {
    const { id, machineId } = address;
    const stream = new AbortController();
    const transcript = new Transcript();
    const display = new TranscriptView(transcript, (requestId, answer) => this.perform(async signal => {
      this.accept(await this.provider.answer(id, requestId, answer, signal, machineId));
    }, address));
    const choose = (target: string) => this.choose({ id: target, machineId });
    const view = new ChatView(display.element,
      text => this.perform(async signal => this.accept(await this.provider.send(id, text, signal, machineId)), address),
      target => this.perform(async signal => this.accept(await this.provider.stop(target, signal, machineId)), address),
      (target, value) => this.patch({ id: target, machineId }, value),
      choose);
    this.active = { view, stream, address };
    void followChat(this.provider, address, transcript, stream.signal, {
      event: change => display.render(change),
      agent: current => this.accept(current),
      status: text => { this.status.textContent = text; },
    });
  }

  private async refresh(): Promise<void> {
    if (this.refreshing || this.abort.signal.aborted) return;
    this.refreshing = true;
    const version = this.catalog.version;
    try {
      const [agents, metadata] = await Promise.all([
        this.provider.agents(this.abort.signal), this.provider.metadata(this.abort.signal),
      ]);
      if (this.abort.signal.aborted) return;
      this.catalogError.textContent = "";
      this.catalog.replace(agents, metadata, version);
      this.renderCatalog();
    } catch (error) {
      if (!this.abort.signal.aborted) this.catalogError.textContent = failure(error);
    } finally {
      this.refreshing = false;
    }
  }

  private async perform(action: (signal: AbortSignal) => Promise<void>, address?: ChatAddress): Promise<boolean> {
    this.error.textContent = "";
    try {
      await action(this.abort.signal);
      return !this.abort.signal.aborted;
    } catch (error) {
      if (!this.abort.signal.aborted && this.isCurrent(address)) this.error.textContent = failure(error);
      return false;
    }
  }

  private isCurrent(address?: ChatAddress): boolean {
    if (!address) return true;
    return this.active !== undefined && chatKey(this.active.address) === chatKey(address);
  }

  private patch(address: ChatAddress, value: MetadataPatch): Promise<boolean> {
    return this.perform(async signal => {
      const metadata = await this.provider.update(address.id, value, signal, address.machineId);
      if (signal.aborted) return;
      this.catalog.save(metadata);
      this.renderCatalog();
    }, address);
  }

  private accept(agent: Agent): void {
    if (this.abort.signal.aborted) return;
    this.catalog.accept(agent);
    this.renderCatalog();
  }

  private renderCatalog(): void {
    const { active: agent, agents, metadata, showArchived } = this.catalog;
    const key = JSON.stringify([agents, [...metadata.values()], this.active?.address, showArchived]);
    if (key === this.catalogKey) return;
    this.catalogKey = key;
    this.sidebar.render(this.catalog);
    if (!this.active || !agent) return;
    const { view } = this.active;
    const preferences = metadata.get(chatKey(agent));
    view.renderHeader(agent, preferences, this.machineName(agent));
    view.renderLinks(agent, preferences, agents.filter(candidate => sameMachine(candidate, agent)));
    if (!this.body.contains(view.element)) this.body.replaceChildren(view.element);
  }
}

function failure(error: unknown): string {
  return error instanceof Error ? error.message : "The chat service could not complete the request.";
}
