import type { ChatAddress } from "./types.js";

/** The chat directory ID for the configured upstream. */
export const defaultMachine = "default";

/** Report whether the value is a paired machine's public identifier. */
export function isPairedMachineId(id: unknown): id is string {
  return typeof id === "string" && /^[0-9a-f]{32}$/.test(id);
}

export function chatKey({ id, machineId }: ChatAddress): string {
  return machineId && machineId !== defaultMachine ? `${machineId}/${id}` : id;
}

export function sameMachine(a: ChatAddress, b: ChatAddress): boolean {
  return (a.machineId ?? defaultMachine) === (b.machineId ?? defaultMachine);
}
