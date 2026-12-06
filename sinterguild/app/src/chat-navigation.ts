import { defaultMachine, isPairedMachineId } from "../../../forge-chat/frontend/src/index.js";
import type { ChatAddress, ChatNavigation } from "../../../forge-chat/frontend/src/index.js";

const agentId = /^[A-Za-z0-9_-]{1,64}$/;

/** Decode the public identifiers from a chat bookmark. */
export function readChatAddress(hash: string): ChatAddress | undefined {
  const [route, machine, id, ...extra] = hash.split("/");
  if (route !== "#chat" || extra.length || !id || !agentId.test(id)) return undefined;
  if (machine === defaultMachine) return { id };
  if (isPairedMachineId(machine)) return { id, machineId: machine };
}

/** Store only the chat identity in the browser's fragment and history. */
export const chatNavigation: ChatNavigation = {
  current: () => readChatAddress(location.hash),
  push({ id, machineId = defaultMachine }) {
    if (!agentId.test(id) || (machineId !== defaultMachine && !isPairedMachineId(machineId))) return;
    const hash = `#chat/${machineId}/${id}`;
    if (location.hash !== hash) history.pushState(null, "", hash);
  },
  subscribe(open) {
    const restore = () => open(this.current());
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  },
};
