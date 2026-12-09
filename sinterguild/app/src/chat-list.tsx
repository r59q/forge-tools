import { Button, StatusBadge } from "@r59q/sinterguild-ui/source";
import { chatKey } from "../../../forge-chat/frontend/src/address.js";
import { recentChats, sessionTree } from "../../../forge-chat/frontend/src/chats.js";
import type { SessionNode } from "../../../forge-chat/frontend/src/chats.js";
import { chatLabel, stateLabel } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import type { Agent } from "../../../forge-chat/frontend/src/types.js";

interface ListProps {
  session: ChatSession;
  machineName: (id?: string) => string | undefined;
}

/** Navigate recent, archived and related sessions by their full address. */
export function ChatList({ session, machineName }: ListProps) {
  const { agents, metadata, showArchived } = session.catalog;
  const chats = recentChats(agents, metadata, showArchived);
  const current = session.current?.address;
  const tree = current && sessionTree(agents, current);

  function row(agent: Agent, withState = false) {
    return (
      <Button variant="secondary" aria-current={current && chatKey(current) === chatKey(agent) ? "page" : undefined}
        onClick={() => session.choose(agent)}>
        {[chatLabel(agent), machineName(agent.machineId)].filter(Boolean).join(" · ")}
        {withState && <StatusBadge>{stateLabel(agent.state)}</StatusBadge>}
      </Button>
    );
  }

  function branch({ agent, children }: SessionNode) {
    return <li key={chatKey(agent)}>{row(agent)}{children.length > 0 && <ul>{children.map(branch)}</ul>}</li>;
  }

  return (
    <nav className="chat-stack" aria-label="Chat sessions">
      <div className="chat-bar"><h2>Chats</h2>
        <Button variant="secondary" onClick={() => session.toggleArchived()}>{showArchived ? "Show active" : "Show archived"}</Button>
      </div>
      <ul className="chat-list">{chats.map(agent => <li key={chatKey(agent)}>{row(agent, true)}</li>)}</ul>
      {!chats.length && !session.listing && <p role="status">{showArchived ? "No archived chats." : "No active chats."}</p>}
      {tree && tree.children.length > 0 && <section><h2>Session tree</h2><ul>{branch(tree)}</ul></section>}
    </nav>
  );
}
