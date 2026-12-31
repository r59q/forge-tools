import type { ChatClientChoice, ChatMachine, ChatReadiness, CredentialSource, MachineSpecs } from "../../../forge-chat/frontend/src/types.js";
import { checkoutAccessProblem } from "./chat-machines.js";
import { resolveAgentModelAndEffort } from "./model-selector-state.js";
import type { ModelOption } from "./model-selector-state.js";

/** One eligible machine and credential binding passed to auto-select routing. */
export interface MachineSelectionCandidate {
  machineId: string;
  name: string;
  client: string;
  credentialSource: CredentialSource;
  model: string;
  specs?: MachineSpecs;
}

/** Default editable routing instructions shown when Auto-select machine is enabled. */
export const defaultAutoSelectInstructions =
  "Prefer GPU machines for ML, AI, CUDA, or rendering workloads. Prefer higher CPU cores and available RAM for large builds, tests, or data processing. When specs are equally suitable, prefer subscriptions over API keys.";

const sourcePriority: Record<CredentialSource, number> = {
  account: 0,
  saved: 1,
  environment: 2,
};

const mib = 1024 ** 2;
const gib = 1024 ** 3;

/** Parse and validate optional protojson hardware specifications from a machine record. */
export function parseMachineSpecs(raw: unknown): MachineSpecs | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const item = raw as Record<string, unknown>;
  const cpuCores = parseNonNegativeInt(item.cpuCores, 4096);
  const ramBytes = parseNonNegativeInt(item.ramBytes);
  const ramAvailableBytes = parseNonNegativeInt(item.ramAvailableBytes);
  const gpuAvailable = item.gpuAvailable === true;
  const gpuName = typeof item.gpuName === "string" && item.gpuName.trim() ? item.gpuName.trim().slice(0, 120) : undefined;
  if (!cpuCores && !ramBytes && !ramAvailableBytes && !gpuAvailable) return undefined;
  const specs: MachineSpecs = { gpuAvailable };
  if (cpuCores) specs.cpuCores = cpuCores;
  if (ramBytes) specs.ramBytes = ramBytes;
  if (ramAvailableBytes) specs.ramAvailableBytes = ramAvailableBytes;
  if (gpuAvailable && gpuName) specs.gpuName = gpuName;
  return specs;
}

function parseNonNegativeInt(value: unknown, max = Number.MAX_SAFE_INTEGER): number | undefined {
  if (value === undefined || value === null || value === "") return undefined;
  const num = typeof value === "string" ? Number(value) : value;
  if (typeof num !== "number" || !Number.isFinite(num) || num < 0 || num > max) return undefined;
  return Math.floor(num);
}

/** Format a byte count into a concise binary size label. */
export function formatByteSize(bytes: number): string {
  if (bytes >= gib) return `${(bytes / gib).toFixed(1)} GiB`;
  return `${Math.max(1, Math.round(bytes / mib))} MiB`;
}

/** Format machine specs into individual display chips (cores, RAM available, GPU). */
export function machineSpecBadges(specs?: MachineSpecs): string[] {
  if (!specs) return [];
  const items: string[] = [];
  if (specs.cpuCores) items.push(`${specs.cpuCores} ${specs.cpuCores === 1 ? "core" : "cores"}`);
  if (specs.ramAvailableBytes && specs.ramBytes) {
    items.push(`${formatByteSize(specs.ramAvailableBytes)} / ${formatByteSize(specs.ramBytes)} RAM free`);
  } else if (specs.ramAvailableBytes) {
    items.push(`${formatByteSize(specs.ramAvailableBytes)} RAM free`);
  } else if (specs.ramBytes) {
    items.push(`${formatByteSize(specs.ramBytes)} RAM`);
  }
  if (specs.gpuAvailable) items.push(specs.gpuName ? `GPU: ${specs.gpuName}` : "GPU available");
  else items.push("No GPU");
  return items;
}

/** Format machine specs into a short inline hint for trigger pills. */
export function machineSpecCompact(specs?: MachineSpecs): string {
  if (!specs) return "";
  const parts: string[] = [];
  if (specs.cpuCores) parts.push(`${specs.cpuCores}c`);
  if (specs.ramAvailableBytes) parts.push(formatByteSize(specs.ramAvailableBytes));
  else if (specs.ramBytes) parts.push(formatByteSize(specs.ramBytes));
  if (specs.gpuAvailable) parts.push("GPU");
  return parts.join(" · ");
}

/** Merge ready client choices across all machines for Auto-select model browsing. */
export function mergeMachineReadiness(
  machines: readonly ChatMachine[],
  byMachine: ReadonlyMap<string, ChatReadiness>,
): { clients: ChatClientChoice[]; message: string } {
  const clients: ChatClientChoice[] = [];
  let readyMachines = 0;
  for (const machine of machines) {
    const entry = byMachine.get(machine.id);
    if (!entry) continue;
    if (entry.clients.length) {
      readyMachines += 1;
      clients.push(...entry.clients);
    }
  }
  if (!machines.length) return { clients: [], message: "Add a machine in Setup before creating a chat." };
  if (byMachine.size < machines.length) return { clients, message: "Checking readiness across machines…" };
  if (!clients.length) return { clients: [], message: "Set up an agent client on at least one machine to create a chat." };
  const noun = readyMachines === 1 ? "machine" : "machines";
  return { clients, message: `Auto-select ready across ${readyMachines} ${noun}` };
}

/** Return eligible machines for the chosen model and repository, preferring subscriptions over API keys. */
export function eligibleMachineCandidates(
  machines: readonly ChatMachine[],
  byMachine: ReadonlyMap<string, ChatReadiness>,
  selectedModel: ModelOption | undefined,
  repositorySourceId?: string,
  effort = "",
): MachineSelectionCandidate[] {
  if (!selectedModel) return [];
  const resolved = resolveAgentModelAndEffort(selectedModel, effort);
  const candidates: MachineSelectionCandidate[] = [];
  for (const machine of machines) {
    if (checkoutAccessProblem(machine, repositorySourceId)) continue;
    const readiness = byMachine.get(machine.id);
    if (!readiness) continue;
    const match = bestMachineChoice(readiness.clients, selectedModel, resolved.model);
    if (!match) continue;
    candidates.push({
      machineId: machine.id,
      name: machine.label,
      client: match.client,
      credentialSource: match.credentialSource,
      model: resolved.model,
      ...(machine.specs ? { specs: machine.specs } : {}),
    });
  }
  return candidates;
}

function bestMachineChoice(
  clients: readonly ChatClientChoice[],
  selectedModel: ModelOption,
  resolvedModelId: string,
): ChatClientChoice | undefined {
  const matching = clients
    .filter(choice => choice.client === selectedModel.client && supportsModel(choice, resolvedModelId))
    .sort((a, b) => sourcePriority[a.credentialSource] - sourcePriority[b.credentialSource]);
  return matching[0];
}

function supportsModel(choice: ChatClientChoice, modelId: string): boolean {
  if (!modelId || !choice.models?.length) return true;
  return choice.models.some(m => m.id === modelId);
}

/** Render a concise preview of the machine hardware context injected into the auto-select pre-prompt. */
export function formatPrePromptMachineSummary(machines: readonly ChatMachine[]): string[] {
  return machines.map(machine => {
    const badges = machineSpecBadges(machine.specs);
    return `${machine.label}: ${badges.length ? badges.join(", ") : "specs unavailable"}`;
  });
}
