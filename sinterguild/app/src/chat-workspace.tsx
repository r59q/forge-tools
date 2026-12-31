import { Alert, Button, IconPanelLeft, IconPlus, IconSparkles } from "@r59q/sinterguild-ui/source";
import { useEffect, useReducer, useRef, useState } from "react";
import { chatKey } from "../../../forge-chat/frontend/src/address.js";
import { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import type { ChatAddress, ChatOptions, ChatProvider } from "../../../forge-chat/frontend/src/types.js";
import type { AccessAction } from "./access-form.js";
import { ChatCreation } from "./chat-creation.js";
import { ChatList } from "./chat-list.js";
import type { MachineSelectionInput, MachineSelectionResult } from "./chat-machines.js";
import { chatNavigation } from "./chat-navigation.js";
import type { ChatRepositoryListing } from "./chat-repositories.js";
import { Conversation } from "./conversation.js";

/** Authorized data source, creation choices and access handoffs for the chat workspace. */
export interface ChatWorkspaceOptions {
  provider: ChatProvider;
  loadRepositories: (signal: AbortSignal) => Promise<ChatRepositoryListing>;
  machines: NonNullable<ChatOptions["machines"]> & {
    selectMachine?: (input: MachineSelectionInput, signal: AbortSignal) => Promise<MachineSelectionResult>;
  };
  actions: readonly AccessAction[];
}

/** Render the repository chat workspace with a collapsible thread rail and centered creation flow. */
export function ChatWorkspace({ options }: { options: ChatWorkspaceOptions }) {
  const [session, setSession] = useState<ChatSession>();
  const [, redraw] = useReducer(revision => revision + 1, 0);
  const [composingNew, setComposingNew] = useState(false);
  const [routingNotice, setRoutingNotice] = useState("");
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [sidebarHidden, setSidebarHidden] = useState(false);
  const previousAddress = useRef("");

  useEffect(() => {
    const model = new ChatSession(options.provider, chatNavigation, redraw);
    setSession(model);
    model.start();
    return () => model.dispose();
  }, [options]);

  const currentKey = session?.current ? chatKey(session.current.address) : "";
  useEffect(() => {
    if (currentKey && currentKey !== previousAddress.current) setComposingNew(false);
    previousAddress.current = currentKey;
  }, [currentKey]);

  if (!session) {
    return <main className="chat-loading"><Alert title="Opening workspace…" tone="pending" /></main>;
  }

  const machineName = (id?: string) => id && (options.machines.choices.find(machine => machine.id === id)?.label ?? id);
  const showingCreation = !session.current || composingNew;
  const openNewChat = () => { setComposingNew(true); setDrawerOpen(false); };
  const selectChat = (target: ChatAddress) => {
    setComposingNew(false);
    setRoutingNotice("");
    setDrawerOpen(false);
    session.choose(target);
  };

  return (
    <main className="chat-workspace" data-sidebar-hidden={sidebarHidden ? "true" : undefined}>
      <h1 className="sr-only">Chat workspace</h1>
      {options.actions.length > 0 && <WorkspaceUtilityBar actions={options.actions} />}
      <div className="chat-shell">
        {drawerOpen && (
          <button type="button" className="chat-drawer-backdrop" aria-label="Close chat sidebar" onClick={() => setDrawerOpen(false)} />
        )}
        <aside className="sidebar chat-sidebar" data-open={drawerOpen ? "true" : undefined}>
          <ChatList
            session={session}
            machineName={machineName}
            creating={showingCreation}
            listing={session.listing}
            onNewChat={openNewChat}
            onSelect={selectChat}
            onCloseMobile={() => setDrawerOpen(false)}
            onToggleDesktop={() => setSidebarHidden(true)}
          />
        </aside>
        <WorkspaceCanvas
          options={options}
          session={session}
          machineName={machineName}
          showingCreation={showingCreation}
          routingNotice={routingNotice}
          drawerOpen={drawerOpen}
          sidebarHidden={sidebarHidden}
          onToggleDrawer={() => setDrawerOpen(open => !open)}
          onShowSidebar={() => setSidebarHidden(false)}
          onNewChat={openNewChat}
          onFinishCreation={notice => {
            if (notice !== undefined) setRoutingNotice(notice);
            setComposingNew(false);
          }}
        />
      </div>
    </main>
  );
}

interface CanvasProps {
  options: ChatWorkspaceOptions;
  session: ChatSession;
  machineName: (id?: string) => string | undefined;
  showingCreation: boolean;
  routingNotice: string;
  drawerOpen: boolean;
  sidebarHidden: boolean;
  onToggleDrawer: () => void;
  onShowSidebar: () => void;
  onNewChat: () => void;
  onFinishCreation: (notice?: string) => void;
}

function WorkspaceCanvas({
  options, session, machineName, showingCreation, routingNotice, drawerOpen, sidebarHidden,
  onToggleDrawer, onShowSidebar, onNewChat, onFinishCreation,
}: CanvasProps) {
  const { current, catalog, error, status } = session;
  const agent = catalog.active ?? current?.agent;
  const mobileTitle = !showingCreation && agent ? "Conversation" : "SinterGuild";

  return (
    <section className="chat-main" aria-label="Conversation">
      <MobileTopBar
        title={mobileTitle}
        drawerOpen={drawerOpen}
        showNewAction={!showingCreation}
        onToggleDrawer={onToggleDrawer}
        onNewChat={onNewChat}
      />
      {showingCreation || !current ? (
        <div className="chat-creation-scroll">
          {sidebarHidden && (
            <div className="chat-creation-bar">
              <Button variant="ghost" size="sm" className="chat-desktop-only" aria-label="Show sidebar" onClick={onShowSidebar}>
                <IconPanelLeft />
                <span>Chats</span>
              </Button>
            </div>
          )}
          <ChatCreation
            loadRepositories={options.loadRepositories}
            machines={options.machines}
            session={session}
            error={error}
            canReturn={Boolean(current && agent)}
            onReturn={() => onFinishCreation()}
            onCreated={notice => onFinishCreation(notice ?? "")}
          />
        </div>
      ) : (
        <ActiveConversation
          session={session}
          current={current}
          agent={agent}
          machine={machineName(agent?.machineId)}
          initialNotice={routingNotice}
          error={error}
          status={status}
          sidebarHidden={sidebarHidden}
          onShowSidebar={onShowSidebar}
          onNewChat={onNewChat}
        />
      )}
    </section>
  );
}

function WorkspaceUtilityBar({ actions }: { actions: readonly AccessAction[] }) {
  return (
    <header className="chat-utility-bar">
      <div className="chat-utility-brand">
        <IconSparkles className="h-4 w-4 text-primary" />
        <span>SinterGuild</span>
      </div>
      <div className="setup-actions">
        {actions.map(({ label, open }) => (
          <Button key={label} variant="secondary" size="sm" onClick={open}>{label}</Button>
        ))}
      </div>
    </header>
  );
}

function MobileTopBar({
  title, drawerOpen, showNewAction, onToggleDrawer, onNewChat,
}: {
  title: string;
  drawerOpen: boolean;
  showNewAction: boolean;
  onToggleDrawer: () => void;
  onNewChat: () => void;
}) {
  return (
    <div className="chat-mobile-bar">
      <Button variant="ghost" size="icon" aria-label="Chat sessions" aria-expanded={drawerOpen} onClick={onToggleDrawer}>
        <IconPanelLeft />
      </Button>
      <span className="chat-mobile-title">{title}</span>
      {showNewAction ? (
        <Button variant="ghost" size="icon" aria-label="Start new chat" onClick={onNewChat}>
          <IconPlus />
        </Button>
      ) : (
        <span className="chat-mobile-spacer" aria-hidden="true" />
      )}
    </div>
  );
}

function ActiveConversation({
  session, current, agent, machine, initialNotice, error, status, sidebarHidden, onShowSidebar, onNewChat,
}: {
  session: ChatSession;
  current: NonNullable<ChatSession["current"]>;
  agent: ChatSession["catalog"]["active"];
  machine?: string;
  initialNotice: string;
  error: string;
  status: string;
  sidebarHidden: boolean;
  onShowSidebar: () => void;
  onNewChat: () => void;
}) {
  if (!agent) {
    return (
      <div className="chat-unavailable">
        {error && <Alert title={error} tone="error" />}
        {status && <Alert title={status} />}
        <Button variant="secondary" onClick={onNewChat}>Start a new chat</Button>
      </div>
    );
  }
  return (
    <Conversation
      key={chatKey(current.address)}
      session={session}
      current={current}
      agent={agent}
      machine={machine}
      initialNotice={initialNotice}
      sidebarHidden={sidebarHidden}
      onShowSidebar={onShowSidebar}
    />
  );
}
