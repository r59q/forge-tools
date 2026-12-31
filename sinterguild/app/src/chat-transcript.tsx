import {
  Alert, Button, Confirmation, ConfirmationActions, ConfirmationBody, Conversation, ConversationContent,
  ConversationEmptyState, IconSparkles, Message, MessageActions, MessageContent, MessageCopyAction,
  MessageResponse, Reasoning, TextField, Tool, Trace, UsageSummary,
} from "@r59q/sinterguild-ui/source";
import { memo, useState } from "react";
import type { FormEvent } from "react";
import type { ChatSession, OpenSession } from "../../../forge-chat/frontend/src/session.js";
import type { Activity, Transcript } from "../../../forge-chat/frontend/src/transcript.js";
import type { InputAnswer, TranscriptEvent } from "../../../forge-chat/frontend/src/types.js";
import { buildTrace, groupTranscriptTurns, visibleResultNote } from "./transcript-model.js";
import type { TraceItem, TurnGroup, TurnUsage } from "./transcript-model.js";

interface TranscriptProps {
  session: ChatSession;
  current: OpenSession;
  cursor: string;
}

/** Display streamed messages, collapsible traces, hover-revealed token usage, and approval prompts. */
export const ChatTranscript = memo(function ChatTranscript({ session, current, cursor }: TranscriptProps) {
  const { transcript } = current;
  const turns = groupTranscriptTurns(transcript.blocks, transcript);

  return (
    <Conversation cursor={cursor} label="Transcript">
      <ConversationContent>
        {!turns.length && (
          <ConversationEmptyState
            icon={<IconSparkles />}
            title="No messages yet."
            description="Send a message below to get started in this worktree."
          />
        )}
        {turns.map(group => (
          <TurnGroupView
            key={group.key}
            group={group}
            transcript={transcript}
            session={session}
            current={current}
          />
        ))}
      </ConversationContent>
    </Conversation>
  );
});

function TurnGroupView({
  group, transcript, session, current,
}: Pick<TranscriptProps, "session" | "current"> & { group: TurnGroup; transcript: Transcript }) {
  const unanchoredUsage = group.usage && !group.usageAnchorSeq ? group.usage : undefined;
  const standaloneUsage = Boolean(unanchoredUsage && !group.blocks.length);

  return (
    <div className="chat-turn" data-turn={group.turn}>
      {group.blocks.map(block => {
        if ("entries" in block) {
          return (
            <TraceBlock
              key={block.entries[0]!.seq}
              activity={block}
              transcript={transcript}
              count={block.entries.length}
            />
          );
        }
        const pending = Boolean(block.requestId && transcript.pending.get(block.requestId) === block);
        const usage = group.usageAnchorSeq === block.seq ? group.usage : undefined;
        return (
          <EventItem
            key={block.seq}
            event={block}
            pending={pending}
            session={session}
            current={current}
            repeat={block.kind === "result" && transcript.repeatsMessage(block)}
            usage={usage}
          />
        );
      })}
      {unanchoredUsage && (
        <UsageSummary
          inputTokens={unanchoredUsage.inputTokens}
          outputTokens={unanchoredUsage.outputTokens}
          cachedTokens={unanchoredUsage.cachedTokens}
          costUsd={unanchoredUsage.costUsd}
          className={standaloneUsage ? undefined : "chat-turn-usage"}
        />
      )}
    </div>
  );
}

const TraceBlock = memo(function TraceBlock(
  { activity, transcript }: { activity: Activity; transcript: Transcript; count: number },
) {
  const trace = buildTrace(activity, transcript);
  if (!trace.items.length) return null;
  return (
    <Trace summary={trace.summary} status={trace.status} count={trace.stepCount}>
      {trace.items.map(item => <TraceStepView key={item.key} item={item} />)}
    </Trace>
  );
});

function TraceStepView({ item }: { item: TraceItem }) {
  switch (item.kind) {
    case "reasoning":
      return <Reasoning text={item.text} />;
    case "tool":
      return (
        <Tool
          name={item.name}
          preview={item.preview}
          status={item.status}
          input={item.input}
          output={item.output}
          truncated={item.truncated}
        />
      );
    case "note":
      return <Reasoning title={item.title} text={item.text ?? ""} />;
  }
}

const EventItem = memo(function EventItem({
  event, pending, session, current, repeat, usage,
}: Pick<TranscriptProps, "session" | "current"> & {
  event: TranscriptEvent;
  pending: boolean;
  repeat: boolean;
  usage?: TurnUsage;
}) {
  if (event.kind === "message") return <ChatMessageItem event={event} usage={usage} />;
  if (event.kind === "input_request") {
    return <InputRequestItem event={event} pending={pending} session={session} current={current} />;
  }
  if (event.kind === "input_answer") return <InputAnswerItem event={event} />;
  if (event.kind === "result") return <ResultItem event={event} repeat={repeat} usage={usage} />;
  if (event.kind === "error") {
    return <Alert tone="error" title="Error">{event.text && <p className="message-text">{event.text}</p>}</Alert>;
  }
  if (!event.text && !event.input) return null;
  return (
    <Message from="assistant">
      <MessageContent from="assistant">
        <MessageResponse text={event.text ?? event.input ?? ""} />
      </MessageContent>
    </Message>
  );
});

function ChatMessageItem({ event, usage }: { event: TranscriptEvent; usage?: TurnUsage }) {
  const text = event.text ?? "";
  if (!text && !event.input) return null;
  const from = event.role === "user" ? "user" : "assistant";
  const showCopy = from === "assistant" && Boolean(text);
  return (
    <Message from={from}>
      <MessageContent from={from}>
        {text && <MessageResponse text={text} plain={from === "user"} />}
        {event.input && <pre className="chat-event-pre">{event.input}</pre>}
      </MessageContent>
      {(showCopy || usage) && (
        <MessageActions className="gap-x-3 gap-y-1">
          {showCopy && <MessageCopyAction text={text} />}
          {usage && <HoverUsage usage={usage} />}
        </MessageActions>
      )}
    </Message>
  );
}

function HoverUsage({ usage }: { usage: TurnUsage }) {
  return (
    <UsageSummary
      inputTokens={usage.inputTokens}
      outputTokens={usage.outputTokens}
      cachedTokens={usage.cachedTokens}
      costUsd={usage.costUsd}
      className="chat-turn-usage"
    />
  );
}

function InputRequestItem({
  event, pending, session, current,
}: Pick<TranscriptProps, "session" | "current"> & { event: TranscriptEvent; pending: boolean }) {
  const permission = event.requestKind === "permission";
  const title = permission ? `Permission request · ${event.toolName || "Tool"}` : "Question";
  return (
    <Confirmation title={title} status={pending ? "pending" : "answered"} badgeLabel={pending ? "Action required" : "Resolved"}>
      <ConfirmationBody>
        {event.text && <MessageResponse text={event.text} />}
        {event.input && <pre className="chat-event-pre">{event.input}</pre>}
        {event.requestId && pending && (
          <RequestForm
            permission={permission}
            answer={reply => session.answer(current.address, event.requestId!, reply)}
          />
        )}
      </ConfirmationBody>
    </Confirmation>
  );
}

function InputAnswerItem({ event }: { event: TranscriptEvent }) {
  const text = event.text?.trim() ?? "";
  if (event.allow !== undefined) {
    const decision = event.allow ? "Allowed" : "Denied";
    return (
      <Confirmation title="Permission decision" status={event.allow ? "allowed" : "denied"} badgeLabel={decision}>
        {text && <ConfirmationBody><p className="message-text">{text}</p></ConfirmationBody>}
      </Confirmation>
    );
  }
  const reply = text || "Answered";
  return (
    <Message from="user">
      <MessageContent from="user">
        <MessageResponse text={reply} plain />
      </MessageContent>
    </Message>
  );
}

function ResultItem({ event, repeat, usage }: { event: TranscriptEvent; repeat: boolean; usage?: TurnUsage }) {
  const note = visibleResultNote(event, repeat);
  if (!note) return null;
  if (note.tone === "error") return <Alert tone="error" title={note.text} />;
  return (
    <Message from="assistant">
      <MessageContent from="assistant">
        <MessageResponse text={note.text} />
      </MessageContent>
      {usage && (
        <MessageActions className="gap-x-3 gap-y-1">
          <HoverUsage usage={usage} />
        </MessageActions>
      )}
    </Message>
  );
}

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
    <form onSubmit={submit} className="setup-fields">
      <TextField
        name="reply"
        label={permission ? "Denial reason (optional)" : "Answer"}
        required={!permission}
        readOnly={waiting}
      />
      <ConfirmationActions>
        {permission && <Button type="submit" value="allow" disabled={waiting}>Allow</Button>}
        <Button type="submit" variant={permission ? "secondary" : "primary"} disabled={waiting}>
          {permission ? "Deny" : "Answer"}
        </Button>
      </ConfirmationActions>
    </form>
  );
}
