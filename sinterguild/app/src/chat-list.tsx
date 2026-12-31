import { Alert, Button, IconPanelLeft, IconPlus, IconX, Separator } from "@r59q/sinterguild-ui/source";
import { chatKey } from "../../../forge-chat/frontend/src/address.js";
import { recentChats, sessionTree } from "../../../forge-chat/frontend/src/chats.js";
import type { SessionNode } from "../../../forge-chat/frontend/src/chats.js";
import { chatLabel, stateLabel } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import type { Agent, ChatAddress } from "../../../forge-chat/frontend/src/types.js";
import { agentStateTone } from "./transcript-model.js";

interface ListProps {
  session: ChatSession;
  machineName: (id?: string) => string | undefined;
  creating: boolean;
  listing: string;
  onNewChat: () => void;
  onSelect: (address: ChatAddress) => void;
  onCloseMobile: () => void;
  onToggleDesktop: () => void;
}

/** Navigate recent, archived and related sessions from a dedicated sidebar rail. */
export function ChatList({
  session, machineName, creating, listing, onNewChat, onSelect, onCloseMobile, onToggleDesktop,
}: ListProps) {
  const { agents, metadata, showArchived } = session.catalog;
  const chats = recentChats(agents, metadata, showArchived);
  const current = session.current?.address;
  const tree = current && sessionTree(agents, current);

  return (
    <nav className="chat-sidebar-inner" aria-label="Chat sessions">
      <SidebarHeader onCloseMobile={onCloseMobile} onToggleDesktop={onToggleDesktop} />
      <Button
        variant={creating ? "primary" : "secondary"}
        className="chat-new-button"
        aria-current={creating ? "page" : undefined}
        onClick={onNewChat}
      >
        <IconPlus />
        <span>New chat</span>
      </Button>
      {listing && <Alert title={listing} />}
      <div className="chat-sidebar-section-head">
        <h2>{showArchived ? "Archived" : "Chats"}</h2>
        <Button type="button" variant="ghost" size="sm" className="h-8 min-h-8 px-2 text-xs" onClick={() => session.toggleArchived()}>
          {showArchived ? "Show active" : "Show archived"}
        </Button>
      </div>
      <Separator />
      <div className="chat-sidebar-scroll">
        <ul className="chat-list">
          {chats.map(agent => (
            <li key={chatKey(agent)}>
              <ThreadRow
                agent={agent}
                machine={machineName(agent.machineId)}
                active={!creating && Boolean(current && chatKey(current) === chatKey(agent))}
                withState
                onSelect={onSelect}
              />
            </li>
          ))}
        </ul>
        {!chats.length && !listing && (
          <p role="status" className="chat-list-empty">
            {showArchived ? "No archived chats." : "No active chats."}
          </p>
        )}
        {tree && tree.children.length > 0 && (
          <section className="chat-session-tree">
            <h2>Session tree</h2>
            <ul className="chat-list">
              <SessionBranch node={tree} current={current} creating={creating} machineName={machineName} onSelect={onSelect} />
            </ul>
          </section>
        )}
      </div>
    </nav>
  );
}

function SidebarHeader({ onCloseMobile, onToggleDesktop }: { onCloseMobile: () => void; onToggleDesktop: () => void }) {
  return (
    <div className="chat-sidebar-header">
      <span className="chat-workspace-heading">Sessions</span>
      <Button variant="ghost" size="icon" className="chat-desktop-only" aria-label="Hide sidebar" onClick={onToggleDesktop}>
        <IconPanelLeft />
      </Button>
      <Button variant="ghost" size="icon" className="chat-mobile-only" aria-label="Close sidebar" onClick={onCloseMobile}>
        <IconX />
      </Button>
    </div>
  );
}

function ThreadRow({
  agent, machine, active, withState = false, onSelect,
}: {
  agent: Agent;
  machine?: string;
  active: boolean;
  withState?: boolean;
  onSelect: (address: ChatAddress) => void;
}) {
  const tone = agentStateTone(agent.state);
  return (
    <button
      type="button"
      className="chat-thread-row sg-focus"
      aria-current={active ? "page" : undefined}
      onClick={() => onSelect(agent)}
    >
      <span className="chat-thread-main">
        <span className="chat-status-dot" data-tone={tone} aria-hidden="true" />
        <span className="chat-thread-title">{chatLabel(agent)}</span>
      </span>
      {(machine || withState) && (
        <span className="chat-thread-meta">
          {machine && (
            <>
              <span className="sr-only"> · </span>
              <span className="chat-thread-machine">{machine}</span>
            </>
          )}
          {withState && (
            <span className="chat-thread-state" data-tone={tone}>
              {stateLabel(agent.state)}
            </span>
          )}
        </span>
      )}
    </button>
  );
}

function SessionBranch({
  node, current, creating, machineName, onSelect,
}: {
  node: SessionNode;
  current?: ChatAddress;
  creating: boolean;
  machineName: (id?: string) => string | undefined;
  onSelect: (address: ChatAddress) => void;
}) {
  const active = !creating && Boolean(current && chatKey(current) === chatKey(node.agent));
  return (
    <li>
      <ThreadRow agent={node.agent} machine={machineName(node.agent.machineId)} active={active} onSelect={onSelect} />
      {node.children.length > 0 && (
        <ul className="chat-tree-children">
          {node.children.map(child => (
            <SessionBranch
              key={chatKey(child.agent)}
              node={child}
              current={current}
              creating={creating}
              machineName={machineName}
              onSelect={onSelect}
            />
          ))}
        </ul>
      )}
    </li>
  );
}
