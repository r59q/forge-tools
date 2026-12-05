import { isTerminal } from "./chats.js";
import { ChatMachineOffline, ChatRequestError } from "./provider.js";
import type { Transcript, TranscriptChange } from "./transcript.js";
import type { Agent, ChatAddress, ChatProvider } from "./types.js";

/** Report changes from the current stream to its caller. */
export interface LiveView {
  event(change: TranscriptChange): void;
  agent(agent: Agent): void;
  status(text: string): void;
}

/** Follow a transcript until aborted, deleted, unauthorized, or drained and terminal. */
export async function followChat(
  provider: ChatProvider, { id, machineId }: ChatAddress, transcript: Transcript, signal: AbortSignal, view: LiveView,
): Promise<void> {
  let delay = 500;
  let draining = false;
  let loaded = false;
  while (!signal.aborted) {
    let status = "Reconnecting…";
    try {
      if (!loaded) {
        const agent = await provider.get(id, signal, machineId);
        if (signal.aborted) return;
        view.agent(agent);
        view.status("");
        loaded = true;
      }
      for await (const event of provider.stream(id, transcript.after, signal, machineId)) {
        if (signal.aborted) return;
        delay = 500;
        view.status("");
        const change = transcript.append(event);
        if (change) view.event(change);
      }
      if (signal.aborted) return;
      const agent = await provider.get(id, signal, machineId);
      if (signal.aborted) return;
      view.agent(agent);
      if (isTerminal(agent.state)) {
        if (draining) return;
        // The agent could have become terminal after the old stream ended.
        // Read again with the same cursor to drain any events from that gap.
        draining = true;
        continue;
      }
    } catch (error) {
      if (signal.aborted) return;
      loaded = false;
      if (error instanceof ChatMachineOffline) status = "This machine is offline. Reconnecting…";
      const finalStatus = inaccessible(error);
      if (finalStatus) {
        view.status(finalStatus);
        return;
      }
    }
    view.status(status);
    await pause(delay, signal);
    delay = Math.min(delay * 2, 8_000);
  }
}

function inaccessible(error: unknown): string | undefined {
  if (!(error instanceof ChatRequestError)) return;
  if (error.status === 404) return "This chat is no longer available.";
  if ([401, 403].includes(error.status)) return "Chat access expired.";
}

function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise(resolve => {
    function finish() {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    }

    const timer = setTimeout(finish, ms);
    signal.addEventListener("abort", finish, { once: true });
    if (signal.aborted) finish();
  });
}
