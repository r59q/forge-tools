import { Button, TextField } from "@r59q/sinterguild-ui/source";
import { memo, useLayoutEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { messageParts } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession, OpenSession } from "../../../forge-chat/frontend/src/session.js";
import type { Activity, Transcript } from "../../../forge-chat/frontend/src/transcript.js";
import type { InputAnswer, TranscriptEvent } from "../../../forge-chat/frontend/src/types.js";

interface TranscriptProps {
  session: ChatSession;
  current: OpenSession;
  cursor: string;
}

/** Display streamed blocks, keeping the reader's scroll position when reviewing earlier events. */
export const ChatTranscript = memo(function ChatTranscript({ session, current, cursor }: TranscriptProps) {
  const region = useRef<HTMLElement>(null);
  const follow = useRef(true);
  const { transcript } = current;
  useLayoutEffect(() => {
    if (follow.current && region.current) region.current.scrollTop = region.current.scrollHeight;
  }, [cursor]);

  return (
    <section aria-label="Transcript" tabIndex={0} className="transcript chat-stack sg-focus" ref={region}
      onScroll={({ currentTarget: el }) => { follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 64; }}>
      {!transcript.blocks.length && <p role="status">No messages yet.</p>}
      <div role="log" aria-label="Chat events" className="chat-stack">
        {transcript.blocks.map(block => {
          if ("entries" in block) return <ActivityGroup key={block.entries[0]!.seq} entries={block.entries} transcript={transcript}
            title={block.title} count={block.entries.length} />;
          const pending = Boolean(block.requestId && transcript.pending.get(block.requestId) === block);
          return <EventCard key={block.seq} event={block} pending={pending} session={session} current={current}
            repeat={block.kind === "result" && transcript.repeatsMessage(block)} />;
        })}
      </div>
    </section>
  );
});

const ActivityGroup = memo(function ActivityGroup(
  { entries, title, transcript, count }: Activity & { transcript: Transcript; count: number },
) {
  return (
    <details className="chat-card">
      <summary>{title}</summary>
      <ol aria-label={`Activity, ${count} events`}>{entries.map(event => (
        <li key={event.seq}><strong>{transcript.title(event)}</strong>
          {(event.input || event.text) && <pre>{event.input || event.text}</pre>}
          {event.usage && <p>{event.usage.inputTokens ?? "0"} input · {event.usage.outputTokens ?? "0"} output · {
            event.usage.cachedTokens ?? "0"} cached</p>}
          {event.truncated && <small>Truncated by forge-agents</small>}
        </li>
      ))}</ol>
    </details>
  );
});

function eventLabel(event: TranscriptEvent) {
  switch (event.kind) {
    case "message": return event.role === "user" ? "You" : "Agent";
    case "input_request": return event.requestKind === "permission" ? `Permission request · ${event.toolName || "Tool"}` : "Question";
    case "input_answer": return "Your answer";
    case "result": return `Turn ${event.turn} · ${event.status || "ended"}`;
    case "error": return "Error";
    default: return event.kind.replaceAll("_", " ");
  }
}

const EventCard = memo(function EventCard({ event, pending, session, current, repeat }: Pick<TranscriptProps, "session" | "current"> & {
  event: TranscriptEvent; pending: boolean; repeat: boolean;
}) {
  let text = event.text ?? "";
  if (event.kind === "input_answer" && !text) text = event.allow ? "Allowed" : "Denied";
  return (
    <article className="chat-card chat-stack" data-role={event.role}>
      <h3>{eventLabel(event)}</h3>
      {text && !repeat && <p className="message-text">{messageParts(text).map((part, i) => typeof part === "string" ? part :
        <a key={i} href={part.href} target="_blank" rel="noopener noreferrer">{part.label}</a>)}</p>}
      {event.input && <pre>{event.input}</pre>}
      {event.requestId && pending && <RequestForm permission={event.requestKind === "permission"}
        answer={reply => session.answer(current.address, event.requestId!, reply)} />}
    </article>
  );
});

function RequestForm({ permission, answer }: { permission: boolean; answer: (reply: InputAnswer) => Promise<boolean> }) {
  const [waiting, setWaiting] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (waiting) return;
    const text = String(new FormData(event.currentTarget).get("reply") ?? "").trim();
    if (!permission && !text) return;
    const submitter = (event.nativeEvent as SubmitEvent).submitter;
    const allow = permission && submitter instanceof HTMLButtonElement && submitter.value === "allow";
    let reply: InputAnswer = { text };
    if (permission) reply = allow ? { allow } : { allow, text };
    setWaiting(true);
    if (!await answer(reply)) setWaiting(false);
  }

  return (
    <form onSubmit={submit} className="chat-stack">
      <TextField name="reply" label={permission ? "Denial reason (optional)" : "Answer"} required={!permission} readOnly={waiting} />
      <div className="setup-actions">
        <Button type="submit" disabled={waiting}>{permission ? "Deny" : "Answer"}</Button>
        {permission && <Button type="submit" variant="secondary" value="allow" disabled={waiting}>Allow</Button>}
      </div>
    </form>
  );
}
