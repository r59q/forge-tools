import { Alert, Button, IconSparkles } from "@r59q/sinterguild-ui/source";
import { useCallback, useState } from "react";
import type { FormEvent } from "react";
import type { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import { AgentOptionsPanel, CreationComposer, ReadinessRow } from "./chat-creation-controls.js";
import type { ComposerPanel } from "./chat-creation-controls.js";
import { buildNewAgent, resolveTargetMachine, useCreationTargets } from "./chat-creation-state.js";
import type { CreationChoices, CreationPhase } from "./chat-creation-state.js";
import { ChatRepositoryPicker } from "./chat-repository-picker.js";
import { MachinePickerPanel } from "./machine-picker.js";
import { ModelSelectorPanel } from "./model-selector.js";
import { loadChatPreferences } from "./settings-state.js";

interface CreationProps extends CreationChoices {
  session: ChatSession;
  error: string;
  canReturn: boolean;
  onReturn: () => void;
  onCreated: (routingNotice?: string) => void;
}

/** Center-stage new-chat canvas modeled after modern coding-agent composers. */
export function ChatCreation({
  loadRepositories, machines, session, error, canReturn, onReturn, onCreated,
}: CreationProps) {
  const [initialPrefs] = useState(() => loadChatPreferences());
  const [machine, setMachine] = useState(machines.choices.length === 1 ? machines.choices[0]!.id : "");
  const [autoSelect, setAutoSelect] = useState(initialPrefs.autoSelectMachine);
  const [customInstructions, setCustomInstructions] = useState(initialPrefs.autoSelectInstructions);
  const [routingError, setRoutingError] = useState("");
  const [revision, refresh] = useState(0);
  const [activePanel, setActivePanel] = useState<ComposerPanel>("none");
  const [prompt, setPrompt] = useState("");
  const [phase, setPhase] = useState<CreationPhase>("idle");

  const pending = phase !== "idle";
  const targets = useCreationTargets(machines, loadRepositories, machine, autoSelect, revision, prompt, pending);
  const hasMachines = machines.choices.length > 0;
  const closeMenus = useCallback(() => setActivePanel("none"), []);

  function openPanel(next: Exclude<ComposerPanel, "none">) {
    if (next === "repo") targets.repos.ensureLoaded();
    setActivePanel(next);
  }

  function closePanel(panel: Exclude<ComposerPanel, "none">) {
    setActivePanel(current => current === panel ? "none" : current);
  }

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const { models, repos, candidates, canCreate } = targets;
    if (!canCreate || !repos.selected || !models.selected) return;
    setRoutingError("");
    const initialMessage = prompt.trim();
    const resolved = await resolveTargetMachine({
      autoSelect, machine, selectedModel: models.selected, candidates, initialMessage,
      repositoryPath: repos.selected.path, customInstructions, machines, setPhase, setRoutingError,
    });
    if (!resolved) return;
    setPhase("creating");
    const spec = buildNewAgent(
      models.selected, resolved.machineId, resolved.credentialSource, repos.selected, models.effort, models.askPermission,
    );
    const ok = await session.create(spec);
    if (ok && initialMessage && session.current) await session.send(session.current.address, initialMessage);
    setPhase("idle");
    if (!ok) return;
    setPrompt("");
    closeMenus();
    onCreated(resolved.notice);
  }

  const panels = buildComposerPanels({
    targets, machines: machines.choices, machine, autoSelect, customInstructions, pending,
    onAutoSelect: enabled => { setAutoSelect(enabled); setRoutingError(""); targets.models.clearSelection(); },
    onCustomInstructions: setCustomInstructions,
    onSelectMachine: next => { setAutoSelect(false); setRoutingError(""); targets.models.reset(); setMachine(next); closeMenus(); },
    onClose: closeMenus,
  });

  return (
    <div className="chat-creation-stage">
      <CreationHero canReturn={canReturn} onReturn={onReturn} />
      <CreationAlerts hasMachines={hasMachines} error={routingError || error} checkoutIssue={targets.checkoutIssue} />
      <CreationComposer
        hasMachines={hasMachines} selectedMachine={targets.selectedMachine} autoSelect={autoSelect}
        selectedModel={targets.models.selected} modelCount={targets.models.options.length} effort={targets.models.effort}
        selectedRepository={targets.repos.selected} prompt={prompt} pending={pending}
        pendingLabel={phase === "selecting" ? "Selecting machine…" : "Creating chat…"}
        canCreate={targets.canCreate} activePanel={activePanel} askPermission={targets.models.askPermission}
        modelContent={panels.model} repoContent={panels.repo} machineContent={panels.machine} optionsContent={panels.options}
        onPrompt={setPrompt} onOpenPanel={openPanel} onClosePanel={closePanel} onEffort={targets.models.setEffort} onSubmit={create}
      />
      {hasMachines && (
        <ReadinessRow
          message={targets.readinessMessage}
          disabled={(!autoSelect && !machine) || pending}
          onRefresh={() => { targets.models.clearSelection(); refresh(revision + 1); }}
        />
      )}
    </div>
  );
}

interface ComposerPanelArgs {
  targets: ReturnType<typeof useCreationTargets>;
  machines: CreationChoices["machines"]["choices"];
  machine: string;
  autoSelect: boolean;
  customInstructions: string;
  pending: boolean;
  onAutoSelect: (enabled: boolean) => void;
  onCustomInstructions: (value: string) => void;
  onSelectMachine: (id: string) => void;
  onClose: () => void;
}

function buildComposerPanels({
  targets, machines, machine, autoSelect, customInstructions, pending,
  onAutoSelect, onCustomInstructions, onSelectMachine, onClose,
}: ComposerPanelArgs) {
  const model = targets.models.options.length > 0 ? (
    <ModelSelectorPanel
      options={targets.models.options}
      selectedKey={targets.models.selected?.key ?? ""}
      query={targets.models.query}
      onQuery={targets.models.setQuery}
      onSelect={option => { targets.models.choose(option); onClose(); }}
      onClose={onClose}
    />
  ) : undefined;
  const machinePanel = machines.length > 0 ? (
    <MachinePickerPanel
      machines={machines}
      selectedId={machine}
      autoSelect={autoSelect}
      customInstructions={customInstructions}
      onAutoSelect={onAutoSelect}
      onCustomInstructions={onCustomInstructions}
      onSelect={onSelectMachine}
      onClose={onClose}
    />
  ) : undefined;
  const repo = (
    <ChatRepositoryPicker
      repoState={targets.repos.state}
      machine={targets.selectedMachine}
      selectedKey={targets.repos.selectedKey}
      selectedRepository={targets.repos.selected}
      query={targets.repos.query}
      onQuery={targets.repos.setQuery}
      onSelect={targets.repos.setSelectedKey}
      onReload={targets.repos.reload}
      onClose={onClose}
    />
  );
  const options = targets.models.selected?.client === "claude" ? (
    <AgentOptionsPanel askPermission={targets.models.askPermission} disabled={pending} onChange={targets.models.setAskPermission} />
  ) : undefined;
  return { model, machine: machinePanel, repo, options };
}

function CreationHero({ canReturn, onReturn }: { canReturn: boolean; onReturn: () => void }) {
  return (
    <>
      {canReturn && (
        <div className="chat-creation-back">
          <Button variant="ghost" size="sm" onClick={onReturn}>Back to chat</Button>
        </div>
      )}
      <header className="chat-creation-hero">
        <div className="chat-creation-emblem" aria-hidden="true">
          <IconSparkles className="h-5 w-5" />
        </div>
        <h2>Start a new chat</h2>
        <p>Pick a repository and model to launch an isolated worktree session.</p>
      </header>
    </>
  );
}

function CreationAlerts({
  hasMachines, error, checkoutIssue,
}: {
  hasMachines: boolean;
  error: string;
  checkoutIssue?: string;
}) {
  return (
    <>
      {!hasMachines && (
        <Alert title="No machines are configured yet. Open Setup to add a machine before creating a chat." />
      )}
      {error && <Alert tone="error" title={error} />}
      {checkoutIssue && <Alert tone="error" title={checkoutIssue} />}
    </>
  );
}
