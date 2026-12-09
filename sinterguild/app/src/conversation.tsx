import { Button, Menu, SelectField, StatusBadge } from "@r59q/sinterguild-ui/source";
import { useState } from "react";
import type { FormEvent } from "react";
import { chatKey, sameMachine } from "../../../forge-chat/frontend/src/address.js";
import { isTerminal } from "../../../forge-chat/frontend/src/chats.js";
import { chatLabel, stateLabel } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession, OpenSession } from "../../../forge-chat/frontend/src/session.js";
import type { Agent, MetadataPatch } from "../../../forge-chat/frontend/src/types.js";
import { ChatTranscript } from "./chat-transcript.js";

interface ConversationProps {
  session: ChatSession;
  current: OpenSession;
  agent: Agent;
  machine?: string;
}

/** Render the addressed session, its metadata controls and composer. */
export function Conversation({ session, current, agent, machine }: ConversationProps) {
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);
  const [stopping, setStopping] = useState(false);
  const { address, transcript } = current;
  const metadata = session.catalog.metadata.get(chatKey(address));
  const archived = Boolean(metadata?.archived);
  const writable = !session.status && (agent.state === "created" || agent.state === "idle");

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

  const actions = [{
    id: "archive", label: archived ? "Restore" : "Archive", disabled: saving,
    onSelect: () => void patch({ archived: !archived }, archived ? "Chat restored." : "Chat archived."),
  }];
  if (!isTerminal(agent.state)) {
    actions.push({ id: "stop", label: "Stop", disabled: stopping || Boolean(session.status), onSelect: () => void stop() });
  }

  return (
    <>
      <header className="chat-card chat-stack">
        <h2>{chatLabel(agent)}</h2>
        <p>{[machine, agent.model, agent.effort, agent.workspace?.kind].filter(Boolean).join(" · ")}</p>
        <div className="setup-actions">
          <StatusBadge>{stateLabel(agent.state)}</StatusBadge>
          <Menu label="Chat actions" actions={actions} />
        </div>
        <SessionLinks agent={agent} session={session} ids={metadata?.links?.ids ?? []} saving={saving} patch={patch} />
      </header>
      <ChatTranscript session={session} current={current} cursor={transcript.after} />
      <Composer writable={writable} send={text => session.send(address, text)} notify={setNotice} />
      <p role="status">{notice}</p>
    </>
  );
}

function SessionLinks({ agent, session, ids, saving, patch }: Pick<ConversationProps, "agent" | "session"> & {
  ids: string[]; saving: boolean; patch: (value: MetadataPatch, success: string) => Promise<void>;
}) {
  const peers = session.catalog.agents.filter(other => other.id !== agent.id && sameMachine(other, agent));
  const choices = peers.filter(other => !ids.includes(other.id));
  const links = peers.filter(other => ids.includes(other.id));
  return (
    <>
      {links.map(other => (
        <div className="setup-actions" key={other.id}>
          <Button variant="secondary" onClick={() => session.choose(other)}>{chatLabel(other)}</Button>
          <Button variant="secondary" aria-label={`Remove link to ${chatLabel(other)}`} disabled={saving}
            onClick={() => patch({ links: { ids: ids.filter(id => id !== other.id) } }, "Chat link removed.")}>Remove</Button>
        </div>
      ))}
      <SelectField label="Link another chat" value="" disabled={saving || !choices.length}
        onChange={event => patch({ links: { ids: [...ids, event.target.value] } }, "Chat linked.")}>
        <option value="">Choose a chat</option>
        {choices.map(other => <option key={other.id} value={other.id}>{chatLabel(other)}</option>)}
      </SelectField>
    </>
  );
}

interface ComposerProps {
  writable: boolean;
  send: (text: string) => Promise<boolean>;
  notify: (text: string) => void;
}

function Composer({ writable, send, notify }: ComposerProps) {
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
    <form className="chat-stack" onSubmit={submit}>
      <label htmlFor="chat-message">Message</label>
      <textarea className="sg-ui sg-focus sg-field-control" id="chat-message" rows={2} placeholder="Write a message…"
        disabled={!writable} readOnly={sending} value={draft} onChange={event => setDraft(event.target.value)} />
      <Button type="submit" pending={sending} pendingLabel="Sending…" disabled={!writable || !draft.trim()}>Send</Button>
    </form>
  );
}
