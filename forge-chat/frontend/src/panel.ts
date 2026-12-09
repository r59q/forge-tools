import { chatKey, sameMachine } from "./address.js";
import { ChatView } from "./chat-view.js";
import { createForm } from "./create.js";
import { element } from "./dom.js";
import { ChatSession } from "./session.js";
import type { OpenSession } from "./session.js";
import { Sidebar } from "./sidebar.js";
import type { TranscriptChange } from "./transcript.js";
import { TranscriptView } from "./transcript-view.js";
import type { Agent, ChatOptions, ChatProvider } from "./types.js";

export class ChatPanel {
  readonly element: HTMLElement;
  private readonly error = element("p", "chat-error");
  private readonly catalogError = element("p", "chat-error");
  private readonly status = element("p", "stream-state");
  private readonly body = element("div", "chat-body");
  private readonly sidebar: Sidebar;
  private readonly session: ChatSession;
  private readonly machineName: (agent: Agent) => string | undefined;
  private opened?: OpenSession;
  private display?: TranscriptView;
  private view?: ChatView;
  private catalogKey = "";

  constructor(provider: ChatProvider, options: ChatOptions) {
    this.session = new ChatSession(provider, options.navigation, change => this.render(change));
    this.machineName = agent => agent.machineId
      ? options.machines?.choices.find(({ id }) => id === agent.machineId)?.label ?? agent.machineId
      : undefined;
    const create = createForm(spec => this.session.create(spec), options, this.session.lifetime.signal);
    this.sidebar = new Sidebar(create, address => this.session.choose(address), () => this.session.toggleArchived(), this.machineName);
    this.error.setAttribute("role", "alert");
    this.catalogError.setAttribute("role", "status");
    this.status.setAttribute("role", "status");
    this.body.append(element("p", "empty-chat", "Select a chat or start a new one."));
    const main = element("main", "chat-main", this.catalogError, this.error, this.status, this.body);
    this.element = element("div", "forge-chat", this.sidebar.element, main);
    this.render();
    this.session.start();
  }

  dispose(): void {
    this.session.dispose();
    this.element.remove();
  }

  private render(change?: TranscriptChange): void {
    const { current, catalog, status, error, listing } = this.session;
    if (current !== this.opened) this.open(current);
    if (change) {
      this.display?.render(change);
      return;
    }
    this.error.textContent = error;
    this.catalogError.textContent = listing;
    this.status.textContent = status;
    const { active, agents, metadata, showArchived } = catalog;
    const key = JSON.stringify([agents, [...metadata.values()], current?.address, showArchived]);
    if (key === this.catalogKey) return;
    this.catalogKey = key;
    this.sidebar.render(catalog);
    if (!active || !this.view) return;
    const preferences = metadata.get(chatKey(active));
    this.view.renderHeader(active, preferences, this.machineName(active));
    this.view.renderLinks(active, preferences, agents.filter(candidate => sameMachine(candidate, active)));
    if (!this.body.contains(this.view.element)) this.body.replaceChildren(this.view.element);
  }

  private open(current?: OpenSession): void {
    this.opened = current;
    this.body.replaceChildren();
    if (!current) {
      this.body.append(element("p", "empty-chat", "Select a chat or start a new one."));
      this.view = this.display = undefined;
      return;
    }
    const { address, transcript } = current;
    this.display = new TranscriptView(transcript, (id, reply) => this.session.answer(address, id, reply));
    this.view = new ChatView(this.display.element,
      text => this.session.send(address, text),
      () => this.session.stop(address),
      (_, patch) => this.session.patch(address, patch),
      id => this.session.choose({ ...address, id }));
  }
}
