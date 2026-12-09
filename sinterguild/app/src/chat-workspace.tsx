import { Alert, Button } from "@r59q/sinterguild-ui/source";
import { useEffect, useReducer, useState } from "react";
import { chatKey } from "../../../forge-chat/frontend/src/address.js";
import { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import type { ChatOptions, ChatProvider, SelectedRepository } from "../../../forge-chat/frontend/src/types.js";
import type { AccessAction } from "./access-form.js";
import { ChatCreation } from "./chat-creation.js";
import { ChatList } from "./chat-list.js";
import { chatNavigation } from "./chat-navigation.js";
import { Conversation } from "./conversation.js";

/** Authorized data source, creation choices and access handoffs for the chat workspace. */
export interface ChatWorkspaceOptions {
  provider: ChatProvider;
  repositories: readonly SelectedRepository[];
  machines: NonNullable<ChatOptions["machines"]>;
  actions: readonly AccessAction[];
}

/** Render the repository chat workspace for the current access context. */
export function ChatWorkspace({ options }: { options: ChatWorkspaceOptions }) {
  const [session, setSession] = useState<ChatSession>();
  const [, redraw] = useReducer(revision => revision + 1, 0);
  useEffect(() => {
    const model = new ChatSession(options.provider, chatNavigation, redraw);
    setSession(model);
    model.start();
    return () => model.dispose();
  }, [options]);

  if (!session) return <Alert title="Opening workspace…" tone="pending" />;
  const { current, catalog, listing, error, status } = session;
  const agent = catalog.active ?? current?.agent;
  const name = (id?: string) => id && (options.machines.choices.find(machine => machine.id === id)?.label ?? id);
  return (
    <main className="chat-workspace">
      <header className="chat-bar">
        <h1>Chat workspace</h1>
        <div className="setup-actions">{options.actions.map(({ label, open }) =>
          <Button key={label} variant="secondary" onClick={open}>{label}</Button>)}</div>
      </header>
      <div className="chat-layout">
        <aside className="sidebar chat-stack">
          <ChatCreation repositories={options.repositories} machines={options.machines} session={session} />
          {listing && <Alert title={listing} />}
          <ChatList session={session} machineName={name} />
        </aside>
        <section className="chat-stack" aria-label="Conversation">
          {error && <Alert title={error} tone="error" />}
          {status && <Alert title={status} />}
          {!current && <Alert title="Select a chat or start a new one." />}
          {current && agent && <Conversation key={chatKey(current.address)} session={session} current={current}
            agent={agent} machine={name(agent.machineId)} />}
        </section>
      </div>
    </main>
  );
}
