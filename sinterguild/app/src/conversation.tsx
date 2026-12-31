import {
  Alert, Button, Dialog, IconArrowUp, IconLink, IconPanelLeft, IconSquare, Menu,
  PromptInput, PromptInputFooter, PromptInputSubmit, PromptInputTextarea, PromptInputTools,
  SelectField, StatusBadge,
} from "@r59q/sinterguild-ui/source";
import type { MenuAction } from "@r59q/sinterguild-ui/source";
import { useState } from "react";
import type { FormEvent } from "react";
import { chatKey, sameMachine } from "../../../forge-chat/frontend/src/address.js";
import { isTerminal } from "../../../forge-chat/frontend/src/chats.js";
import { chatLabel, stateLabel } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession, OpenSession } from "../../../forge-chat/frontend/src/session.js";
import type { Agent, MetadataPatch } from "../../../forge-chat/frontend/src/types.js";
import { ChatTranscript } from "./chat-transcript.js";
import { agentStateTone } from "./transcript-model.js";

interface ConversationProps {
  session: ChatSession;
  current: OpenSession;
  agent: Agent;
  machine?: string;
  initialNotice?: string;
  sidebarHidden?: boolean;
  onShowSidebar?: () => void;
}

/** Render the active conversation header, AI Elements transcript stream, and bottom prompt input. */
export function Conversation({
  session, current, agent, machine, initialNotice = "", sidebarHidden, onShowSidebar,
}: ConversationProps) {
  const [notice, setNotice] = useState<string | undefined>(undefined);
  const [saving, setSaving] = useState(false);
  const [stopping, setStopping] = useState(false);
  const { address, transcript } = current;
  const metadata = session.catalog.metadata.get(chatKey(address));
  const archived = Boolean(metadata?.archived);
  const writable = !session.status && (agent.state === "created" || agent.state === "idle");
  const running = !session.status && agent.state === "running";

  async function patch(value: MetadataPatch, success: string) {
    setNotice("");
    setSaving(true);
    if (await session.patch(address, value)) setNotice(success);
    setSaving(false);
  }

  async function stop() {
    setNotice("Stopping…");
    setStopping(true);
    setNotice(await session.stop(address) ? "Stop requested." : "");
    setStopping(false);
  }

  const actions = buildChatActions(archived, agent.state, saving, stopping, Boolean(session.status), patch, stop);

  return (
    <div className="chat-conversation">
      <ConversationHeader
        agent={agent}
        machine={machine}
        session={session}
        links={metadata?.links?.ids ?? []}
        actions={actions}
        saving={saving}
        sidebarHidden={sidebarHidden}
        onShowSidebar={onShowSidebar}
        patch={patch}
      />
      <ConversationStatus error={session.error} status={session.status} notice={notice ?? initialNotice} />
      <ChatTranscript session={session} current={current} cursor={transcript.after} />
      <div className="chat-composer-dock">
        <Composer
          writable={writable}
          running={running}
          stopping={stopping}
          state={agent.state}
          onStop={() => void stop()}
          send={text => session.send(address, text)}
          notify={setNotice}
        />
      </div>
    </div>
  );
}

function buildChatActions(
  archived: boolean,
  state: string,
  saving: boolean,
  stopping: boolean,
  offline: boolean,
  patch: (value: MetadataPatch, success: string) => Promise<void>,
  stop: () => Promise<void>,
): MenuAction[] {
  const actions: MenuAction[] = [{
    id: "archive",
    label: archived ? "Restore" : "Archive",
    disabled: saving,
    onSelect: () => void patch({ archived: !archived }, archived ? "Chat restored." : "Chat archived."),
  }];
  if (!isTerminal(state)) {
    actions.push({ id: "stop", label: "Stop", disabled: stopping || offline, onSelect: () => void stop() });
  }
  return actions;
}

function ConversationHeader({
  agent, machine, session, links, actions, saving, sidebarHidden, onShowSidebar, patch,
}: {
  agent: Agent;
  machine?: string;
  session: ChatSession;
  links: string[];
  actions: readonly MenuAction[];
  saving: boolean;
  sidebarHidden?: boolean;
  onShowSidebar?: () => void;
  patch: (value: MetadataPatch, success: string) => Promise<void>;
}) {
  const subtitle = [machine, agent.model, agent.effort, agent.workspace?.kind].filter(Boolean).join(" · ");
  return (
    <header className="chat-conv-header">
      <div className="chat-conv-identity">
        {sidebarHidden && onShowSidebar && (
          <Button variant="ghost" size="icon" className="chat-desktop-only" aria-label="Show sidebar" onClick={onShowSidebar}>
            <IconPanelLeft />
          </Button>
        )}
        <div className="chat-conv-titles">
          <h2>{chatLabel(agent)}</h2>
          {subtitle && <p>{subtitle}</p>}
        </div>
      </div>
      <div className="chat-conv-controls">
        <StatusBadge tone={agentStateTone(agent.state)}>{stateLabel(agent.state)}</StatusBadge>
        <LinkedChatsDialog agent={agent} session={session} ids={links} saving={saving} patch={patch} />
        <Menu label="Chat actions" actions={actions} />
      </div>
    </header>
  );
}

function ConversationStatus({ error, status, notice }: { error: string; status: string; notice: string }) {
  if (!error && !status && !notice) return null;
  return (
    <div className="chat-status-strip">
      {error && <Alert title={error} tone="error" />}
      {status && <Alert title={status} tone="pending" />}
      {notice && <p role="status" className="chat-notice">{notice}</p>}
    </div>
  );
}

function LinkedChatsDialog({
  agent, session, ids, saving, patch,
}: Pick<ConversationProps, "agent" | "session"> & {
  ids: string[];
  saving: boolean;
  patch: (value: MetadataPatch, success: string) => Promise<void>;
}) {
  const peers = session.catalog.agents.filter(other => other.id !== agent.id && sameMachine(other, agent));
  const choices = peers.filter(other => !ids.includes(other.id));
  const links = peers.filter(other => ids.includes(other.id));
  if (!peers.length && !links.length) return null;

  return (
    <Dialog
      trigger={
        <Button variant="ghost" size="sm" aria-label={links.length ? `Linked chats (${links.length})` : "Linked chats"}>
          <IconLink className="h-3.5 w-3.5" />
          <span>{links.length ? `Links (${links.length})` : "Links"}</span>
        </Button>
      }
      title="Linked chats"
      description="Connect related sessions running on the same machine."
    >
      <div className="setup-fields">
        {links.length > 0 ? (
          <div className="setup-fields">
            {links.map(other => (
              <div className="account-identity-row" key={other.id}>
                <div className="setup-actions">
                  <Button variant="secondary" size="sm" onClick={() => session.choose(other)}>{chatLabel(other)}</Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label={`Remove link to ${chatLabel(other)}`}
                    disabled={saving}
                    onClick={() => void patch({ links: { ids: ids.filter(id => id !== other.id) } }, "Chat link removed.")}
                  >
                    Remove
                  </Button>
                </div>
              </div>
            ))}
          </div>
        ) : (
          <p className="setup-hint">No chats linked yet.</p>
        )}
        <SelectField
          label="Link another chat"
          value=""
          disabled={saving || !choices.length}
          onChange={event => void patch({ links: { ids: [...ids, event.target.value] } }, "Chat linked.")}
        >
          <option value="">Choose a chat</option>
          {choices.map(other => <option key={other.id} value={other.id}>{chatLabel(other)}</option>)}
        </SelectField>
      </div>
    </Dialog>
  );
}

interface ComposerProps {
  writable: boolean;
  running: boolean;
  stopping: boolean;
  state: string;
  onStop: () => void;
  send: (text: string) => Promise<boolean>;
  notify: (text: string) => void;
}

function Composer({ writable, running, stopping, state, onStop, send, notify }: ComposerProps) {
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!draft.trim() || !writable || sending) return;
    notify("");
    setSending(true);
    if (await send(draft.trim())) {
      setDraft("");
      notify("Message sent.");
    }
    setSending(false);
  }

  return (
    <PromptInput onSubmit={submit} className="chat-composer-card">
      <PromptInputTextarea
        id="chat-message"
        label="Message"
        rows={2}
        placeholder={composerPlaceholder(writable, state)}
        disabled={!writable}
        readOnly={sending}
        submitOnEnter={writable && Boolean(draft.trim()) && !sending}
        value={draft}
        onChange={event => setDraft(event.currentTarget.value)}
      />
      <PromptInputFooter>
        <PromptInputTools>
          <span className="chat-composer-hint">
            {writable ? "Enter to send · Shift+Enter for new line" : stateLabel(state)}
          </span>
        </PromptInputTools>
        <div className="chat-composer-actions">
          {running && (
            <Button variant="secondary" size="sm" disabled={stopping} onClick={onStop}>
              <IconSquare className="h-3.5 w-3.5" />
              <span>Stop</span>
            </Button>
          )}
          <PromptInputSubmit pending={sending} pendingLabel="Sending…" disabled={!writable || !draft.trim()}>
            <IconArrowUp />
            <span>Send</span>
          </PromptInputSubmit>
        </div>
      </PromptInputFooter>
    </PromptInput>
  );
}

function composerPlaceholder(writable: boolean, state: string): string {
  if (writable) return "Write a message…";
  if (state === "running") return "Agent is working…";
  if (state === "waiting_input") return "Reply to the pending prompt above…";
  if (state === "stopped" || state === "failed") return "This session has ended.";
  return "Waiting for session…";
}
