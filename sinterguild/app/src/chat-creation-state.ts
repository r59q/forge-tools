import { useEffect, useState } from "react";
import type { ChatReadiness, CredentialSource, NewAgent } from "../../../forge-chat/frontend/src/types.js";
import type { RepositoryIdentity } from "../../connection/src/repositories.js";
import { checkoutAccessProblem } from "./chat-machines.js";
import { repositoryKey } from "./chat-repositories.js";
import type { ChatRepositoryListing } from "./chat-repositories.js";
import type { RepoPickerState } from "./chat-repository-picker.js";
import type { ChatWorkspaceOptions } from "./chat-workspace.js";
import {
  defaultAutoSelectInstructions,
  eligibleMachineCandidates,
  mergeMachineReadiness,
} from "./machine-specs.js";
import { buildModelOptions, resolveAgentModelAndEffort, resolveSelectedModel } from "./model-selector-state.js";
import type { ModelOption } from "./model-selector-state.js";

/** Subset of workspace options needed by the new-chat composer. */
export type CreationChoices = Pick<ChatWorkspaceOptions, "machines" | "loadRepositories">;

/** Phase of the new-chat submission flow. */
export type CreationPhase = "idle" | "selecting" | "creating";

function useReadiness(machines: CreationChoices["machines"], id: string, revision: number, enabled: boolean): ChatReadiness {
  const [loaded, setLoaded] = useState<{ id: string; revision: number; result: ChatReadiness }>();
  useEffect(() => {
    if (!enabled || !id) return;
    const controller = new AbortController();
    void machines.readiness(id, controller.signal).catch(() => ({
      clients: [], message: "Could not check client readiness. Try refreshing.",
    })).then(result => {
      if (!controller.signal.aborted) setLoaded({ id, revision, result });
    });
    return () => controller.abort();
  }, [machines, id, revision, enabled]);
  if (!enabled) return { clients: [], message: "" };
  if (loaded?.id === id && loaded.revision === revision) return loaded.result;
  return { clients: [], message: id ? "Checking client readiness…" : "Choose a machine to check client readiness." };
}

function useAllReadiness(machines: CreationChoices["machines"], revision: number, enabled: boolean): ReadonlyMap<string, ChatReadiness> {
  const [loaded, setLoaded] = useState<{ revision: number; map: Map<string, ChatReadiness> }>();
  useEffect(() => {
    if (!enabled || !machines.choices.length) return;
    const controller = new AbortController();
    void Promise.all(machines.choices.map(async choice => {
      const result = await machines.readiness(choice.id, controller.signal).catch((): ChatReadiness => ({
        clients: [], message: "Could not check client readiness.",
      }));
      return [choice.id, result] as const;
    })).then(entries => {
      if (!controller.signal.aborted) setLoaded({ revision, map: new Map(entries) });
    });
    return () => controller.abort();
  }, [machines, revision, enabled]);
  return enabled && loaded?.revision === revision ? loaded.map : new Map();
}

function useChatRepositories(
  loadRepositories: CreationChoices["loadRepositories"], enabled: boolean, attempt: number,
): RepoPickerState {
  const [loaded, setLoaded] = useState<{ loader: CreationChoices["loadRepositories"]; attempt: number; result: ChatRepositoryListing }>();
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void loadRepositories(controller.signal).catch((): ChatRepositoryListing => ({ state: "failed" })).then(result => {
      if (!controller.signal.aborted) setLoaded({ loader: loadRepositories, attempt, result });
    });
    return () => controller.abort();
  }, [loadRepositories, enabled, attempt]);
  if (!enabled) return { state: "idle" };
  if (loaded?.loader === loadRepositories && loaded.attempt === attempt) return loaded.result;
  return { state: "loading" };
}

/** Build the agent creation spec for the chosen model, machine, and repository. */
export function buildNewAgent(
  selected: ModelOption,
  machine: string,
  credentialSource: CredentialSource,
  repository: RepositoryIdentity,
  effort: string,
  askPermission: boolean,
): NewAgent {
  const resolved = resolveAgentModelAndEffort(selected, effort);
  const spec: NewAgent = {
    client: selected.client,
    credentialSource,
    machineId: machine,
    model: resolved.model,
    effort: resolved.effort,
    workspace: { kind: "checkout", repository: { source: repository.sourceId, path: repository.path } },
  };
  if (selected.client === "claude" && askPermission) spec.policy = { mode: "read_only", ask: true };
  return spec;
}

/** State hook managing the selected model, search query, effort, and permissions. */
export function useModelSelection(clients: ChatReadiness["clients"]) {
  const [selectedKey, setSelectedKey] = useState("");
  const [query, setQuery] = useState("");
  const [effort, setEffort] = useState("");
  const [askPermission, setAskPermission] = useState(false);

  const options = buildModelOptions(clients);
  const selected = resolveSelectedModel(options, selectedKey);
  const activeEffort = selected?.efforts.includes(effort) ? effort : "";

  function choose(option: ModelOption) {
    setSelectedKey(option.key);
    setEffort("");
    if (option.client !== "claude") setAskPermission(false);
    setQuery("");
  }

  function reset() {
    setSelectedKey("");
    setQuery("");
    setEffort("");
    setAskPermission(false);
  }

  return {
    options, selected, query, setQuery, effort: activeEffort, setEffort,
    askPermission, setAskPermission, choose, reset, clearSelection: () => setSelectedKey(""),
  };
}

/** State hook managing lazy repository loading and selection. */
export function useRepositorySelection(loadRepositories: CreationChoices["loadRepositories"]) {
  const [loaded, setLoaded] = useState(false);
  const [attempt, reload] = useState(0);
  const [selectedKey, setSelectedKey] = useState("");
  const [query, setQuery] = useState("");
  const state = useChatRepositories(loadRepositories, loaded, attempt);
  const repositories = state.state === "ready" ? state.repositories : [];
  const selected = repositories.find(repo => repositoryKey(repo) === selectedKey);
  return {
    state, selectedKey, setSelectedKey, selected, query, setQuery,
    ensureLoaded: () => setLoaded(true),
    reload: () => { setLoaded(true); reload(count => count + 1); },
  };
}

function computeCheckoutIssue(
  autoSelect: boolean,
  selectedMachine: CreationChoices["machines"]["choices"][number] | undefined,
  repoSourceId: string | undefined,
  hasModel: boolean,
  allReadyLoaded: boolean,
  candidateCount: number,
): string | undefined {
  if (!autoSelect) return checkoutAccessProblem(selectedMachine, repoSourceId);
  if (repoSourceId && hasModel && allReadyLoaded && candidateCount === 0) {
    return "No machine has both checkout access to this repository and the selected model ready.";
  }
  return undefined;
}

/** Compute the footer readiness status message for manual or auto-select mode. */
export function computeReadinessMessage(
  autoSelect: boolean,
  needsAutoPrompt: boolean,
  autoMessage: string,
  manualMessage: string,
): string {
  if (needsAutoPrompt) return "Describe your task above so auto-select can choose the best machine.";
  if (autoSelect) return autoMessage;
  return manualMessage;
}

/** Combined hook computing readiness, models, repositories, and eligible auto-select candidates. */
export function useCreationTargets(
  machines: CreationChoices["machines"],
  loadRepositories: CreationChoices["loadRepositories"],
  machine: string,
  autoSelect: boolean,
  revision: number,
  prompt: string,
  pending: boolean,
) {
  const manualReadiness = useReadiness(machines, machine, revision, !autoSelect);
  const allReadiness = useAllReadiness(machines, revision, autoSelect);
  const autoMerged = mergeMachineReadiness(machines.choices, allReadiness);
  const clients = autoSelect ? autoMerged.clients : manualReadiness.clients;
  const models = useModelSelection(clients);
  const repos = useRepositorySelection(loadRepositories);
  const selectedMachine = !autoSelect ? machines.choices.find(({ id }) => id === machine) : undefined;
  const candidates = autoSelect
    ? eligibleMachineCandidates(machines.choices, allReadiness, models.selected, repos.selected?.sourceId, models.effort)
    : [];
  const checkoutIssue = computeCheckoutIssue(
    autoSelect, selectedMachine, repos.selected?.sourceId, Boolean(models.selected),
    allReadiness.size >= machines.choices.length, candidates.length,
  );
  const needsAutoPrompt = autoSelect && candidates.length > 1 && !prompt.trim();
  const hasTarget = !autoSelect || candidates.length > 0;
  const canCreate = Boolean(repos.selected && models.selected && !checkoutIssue && !pending && !needsAutoPrompt && hasTarget);
  const readinessMessage = computeReadinessMessage(autoSelect, needsAutoPrompt, autoMerged.message, manualReadiness.message);
  return { models, repos, selectedMachine, candidates, checkoutIssue, canCreate, readinessMessage };
}

/** Resolve the target machine and credential source, running the auto-select pre-prompt when needed. */
export async function resolveTargetMachine({
  autoSelect, machine, selectedModel, candidates, initialMessage, repositoryPath, customInstructions,
  machines, setPhase, setRoutingError,
}: {
  autoSelect: boolean;
  machine: string;
  selectedModel: ModelOption;
  candidates: ReturnType<typeof eligibleMachineCandidates>;
  initialMessage: string;
  repositoryPath: string;
  customInstructions: string;
  machines: CreationChoices["machines"];
  setPhase: (phase: CreationPhase) => void;
  setRoutingError: (message: string) => void;
}): Promise<{ machineId: string; credentialSource: CredentialSource; notice?: string } | undefined> {
  if (!autoSelect) return { machineId: machine, credentialSource: selectedModel.credentialSource };
  if (!candidates.length) {
    setRoutingError("No eligible machines are ready for this model and repository.");
    return undefined;
  }
  if (candidates.length === 1 || !machines.selectMachine) {
    const only = candidates[0]!;
    return {
      machineId: only.machineId,
      credentialSource: only.credentialSource,
      notice: `Auto-selected ${only.name}: Only eligible machine for this repository and model.`,
    };
  }
  setPhase("selecting");
  try {
    const controller = new AbortController();
    const custom = customInstructions.trim() === defaultAutoSelectInstructions ? "" : customInstructions.trim();
    const decision = await machines.selectMachine({
      prompt: initialMessage, repository: repositoryPath, customInstructions: custom, candidates,
    }, controller.signal);
    const chosen = candidates.find(c => c.machineId === decision.machineId) ?? candidates[0]!;
    return {
      machineId: chosen.machineId,
      credentialSource: chosen.credentialSource,
      notice: `Auto-selected ${chosen.name}: ${decision.reason}`,
    };
  } catch {
    setPhase("idle");
    setRoutingError("Could not auto-select a machine. Try again or pick a machine manually.");
    return undefined;
  }
}
