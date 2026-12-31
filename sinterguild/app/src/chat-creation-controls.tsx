import {
  Button, Checkbox, IconArrowUp, IconBrain, IconCheck, IconChevronDown, IconFolderGit, IconRefresh, IconSliders,
  Label, Popover, PopoverContent, PopoverTrigger,
  PromptInput, PromptInputFooter, PromptInputSubmit, PromptInputTextarea, PromptInputTools, Separator,
} from "@r59q/sinterguild-ui/source";
import { useId } from "react";
import type { ButtonHTMLAttributes, FormEvent, ReactNode, Ref } from "react";
import type { ChatMachine } from "../../../forge-chat/frontend/src/types.js";
import type { RepositoryIdentity } from "../../connection/src/repositories.js";
import { MachineTriggerPill } from "./machine-picker.js";
import { formatEffortLabel } from "./model-selector-state.js";
import type { ModelOption } from "./model-selector-state.js";
import { ModelTriggerPill } from "./model-selector.js";

/** Identifier for the currently open composer dropdown popover. */
export type ComposerPanel = "none" | "model" | "effort" | "repo" | "machine" | "options";

/** Props for the center-stage prompt composer used when starting a new chat. */
export interface CreationComposerProps {
  hasMachines: boolean;
  selectedMachine?: ChatMachine;
  autoSelect: boolean;
  selectedModel?: ModelOption;
  modelCount: number;
  effort: string;
  selectedRepository?: RepositoryIdentity;
  prompt: string;
  pending: boolean;
  pendingLabel: string;
  canCreate: boolean;
  activePanel: ComposerPanel;
  askPermission: boolean;
  modelContent?: ReactNode;
  repoContent?: ReactNode;
  machineContent?: ReactNode;
  optionsContent?: ReactNode;
  onPrompt: (value: string) => void;
  onOpenPanel: (panel: Exclude<ComposerPanel, "none">) => void;
  onClosePanel: (panel: Exclude<ComposerPanel, "none">) => void;
  onEffort: (value: string) => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}

function ToolbarPopover({
  open, onOpenChange, align = "start", size = "md", trigger, content,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  align?: "start" | "end";
  size?: "sm" | "md";
  trigger: ReactNode;
  content?: ReactNode;
}) {
  return (
    <Popover open={open && Boolean(content)} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      {content && (
        <PopoverContent align={align} className="chat-popover-content" data-size={size}>
          {content}
        </PopoverContent>
      )}
    </Popover>
  );
}

/** Render the unified PromptInput composer with trigger-anchored shadcn Popover dropdowns. */
export function CreationComposer({
  hasMachines, selectedMachine, autoSelect, selectedModel, modelCount, effort, selectedRepository, prompt, pending,
  pendingLabel, canCreate, activePanel, askPermission, modelContent, repoContent, machineContent, optionsContent,
  onPrompt, onOpenPanel, onClosePanel, onEffort, onSubmit,
}: CreationComposerProps) {
  const efforts = selectedModel?.efforts ?? [];
  const disabled = pending || !hasMachines;
  const bindPanel = (panel: Exclude<ComposerPanel, "none">) => (open: boolean) => {
    if (open) onOpenPanel(panel);
    else onClosePanel(panel);
  };

  return (
    <div className="chat-composer-shell">
      <PromptInput onSubmit={onSubmit} className="chat-creation-composer">
        <PromptInputTextarea
          label="Initial prompt"
          rows={3}
          placeholder={autoSelect
            ? "Describe your task so auto-select can pick the best machine…"
            : "What would you like to work on? Leave blank to open a session first…"}
          disabled={disabled}
          submitOnEnter={canCreate}
          value={prompt}
          onChange={event => onPrompt(event.currentTarget.value)}
        />
        <PromptInputFooter>
          <PromptInputTools>
            <ToolbarPopover
              open={activePanel === "model"} onOpenChange={bindPanel("model")} content={modelContent}
              trigger={<ModelTriggerPill selected={selectedModel} count={modelCount} open={activePanel === "model"} disabled={disabled} />}
            />
            {efforts.length > 0 && (
              <EffortDropdown
                efforts={efforts} defaultEffort={selectedModel?.defaultEffort ?? ""} value={effort}
                open={activePanel === "effort"} disabled={pending} onOpenChange={bindPanel("effort")}
                onChange={next => { onEffort(next); onClosePanel("effort"); }}
              />
            )}
            <ToolbarPopover
              open={activePanel === "repo"} onOpenChange={bindPanel("repo")} content={repoContent}
              trigger={<RepositoryTriggerPill selected={selectedRepository} open={activePanel === "repo"} disabled={disabled} />}
            />
            {hasMachines && (
              <ToolbarPopover
                open={activePanel === "machine"} onOpenChange={bindPanel("machine")} content={machineContent}
                trigger={<MachineTriggerPill selected={selectedMachine} autoSelect={autoSelect} open={activePanel === "machine"} disabled={pending} />}
              />
            )}
            {selectedModel?.client === "claude" && (
              <ToolbarPopover
                open={activePanel === "options"} onOpenChange={bindPanel("options")} align="end" size="sm" content={optionsContent}
                trigger={<OptionsTriggerPill active={askPermission} open={activePanel === "options"} disabled={disabled} />}
              />
            )}
          </PromptInputTools>
          <PromptInputSubmit disabled={!canCreate} pending={pending} pendingLabel={pendingLabel}>
            <IconArrowUp />
            <span>{prompt.trim() ? "Start chat" : "Create chat"}</span>
          </PromptInputSubmit>
        </PromptInputFooter>
      </PromptInput>
    </div>
  );
}

interface EffortDropdownProps {
  efforts: readonly string[];
  defaultEffort: string;
  value: string;
  open: boolean;
  disabled: boolean;
  onOpenChange: (open: boolean) => void;
  onChange: (value: string) => void;
}

function EffortDropdown({ efforts, defaultEffort, value, open, disabled, onOpenChange, onChange }: EffortDropdownProps) {
  const defaultLabel = defaultEffort ? `Default (${formatEffortLabel(defaultEffort)})` : "Default effort";
  const currentLabel = value ? formatEffortLabel(value) : defaultLabel;

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="chat-pill sg-focus"
          data-selected={value ? "true" : undefined}
          aria-label={`Effort: ${currentLabel}`}
          aria-expanded={open}
          aria-haspopup="listbox"
          disabled={disabled}
        >
          <IconBrain className="h-4 w-4 shrink-0 text-primary" />
          <span className="chat-pill-label">{currentLabel}</span>
          <IconChevronDown className="chat-pill-arrow h-3.5 w-3.5 shrink-0 opacity-70" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="chat-popover-content" data-size="sm">
        <section className="chat-picker-panel chat-effort-panel setup-fields" aria-label="Reasoning effort">
          <h3 className="chat-picker-title">Reasoning effort</h3>
          <Separator />
          <div className="chat-effort-list" role="listbox" aria-label="Effort">
            <EffortOptionRow label={defaultLabel} active={value === ""} onSelect={() => onChange("")} />
            {efforts.map(level => (
              <EffortOptionRow
                key={level}
                label={formatEffortLabel(level)}
                active={value === level}
                onSelect={() => onChange(level)}
              />
            ))}
          </div>
        </section>
      </PopoverContent>
    </Popover>
  );
}

function EffortOptionRow({ label, active, onSelect }: { label: string; active: boolean; onSelect: () => void }) {
  return (
    <button
      type="button"
      role="option"
      aria-selected={active}
      className="chat-model-option sg-focus"
      data-selected={active ? "true" : undefined}
      onClick={onSelect}
    >
      <span className="chat-model-option-title">{label}</span>
      {active && <IconCheck className="chat-model-option-check" />}
    </button>
  );
}

interface RepositoryTriggerProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> {
  ref?: Ref<HTMLButtonElement>;
  selected?: RepositoryIdentity;
  open: boolean;
}

function RepositoryTriggerPill({ ref, selected, open, disabled, className = "", ...props }: RepositoryTriggerProps) {
  return (
    <button
      ref={ref}
      type="button"
      className={`chat-pill sg-focus ${className}`.trim()}
      data-selected={selected ? "true" : undefined}
      aria-expanded={open}
      aria-haspopup="dialog"
      disabled={disabled}
      {...props}
    >
      <IconFolderGit className="h-4 w-4 shrink-0 text-primary" />
      <span className="chat-pill-label">{selected ? selected.path : "Select repository"}</span>
      <IconChevronDown className="chat-pill-arrow h-3.5 w-3.5 shrink-0 opacity-70" />
    </button>
  );
}

interface OptionsTriggerProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> {
  ref?: Ref<HTMLButtonElement>;
  active: boolean;
  open: boolean;
}

function OptionsTriggerPill({ ref, active, open, disabled, className = "", ...props }: OptionsTriggerProps) {
  return (
    <button
      ref={ref}
      type="button"
      className={`chat-pill sg-focus ${className}`.trim()}
      data-selected={active ? "true" : undefined}
      aria-expanded={open}
      aria-haspopup="dialog"
      disabled={disabled}
      {...props}
    >
      <IconSliders className="h-4 w-4 shrink-0 text-primary" />
      <span>Agent options</span>
    </button>
  );
}

/** Display current machine readiness with a quick refresh button. */
export function ReadinessRow({ message, disabled, onRefresh }: { message: string; disabled: boolean; onRefresh: () => void }) {
  return (
    <div className="chat-readiness-row">
      <p role="status" className="chat-readiness-text">{message}</p>
      <Button variant="ghost" size="sm" disabled={disabled} onClick={onRefresh}>
        <IconRefresh className="h-3.5 w-3.5" />
        <span>Refresh machine readiness</span>
      </Button>
    </div>
  );
}

/** Render Claude tool-permission options inside the composer dropdown using shadcn Checkbox. */
export function AgentOptionsPanel({
  askPermission, disabled, onChange,
}: {
  askPermission: boolean;
  disabled: boolean;
  onChange: (value: boolean) => void;
}) {
  const askId = useId();
  return (
    <section className="chat-picker-panel setup-fields" aria-label="Agent options">
      <h3 className="chat-picker-title">Agent options</h3>
      <Separator />
      <div className="repository-choice" data-checked={askPermission ? "true" : undefined}>
        <Checkbox
          id={askId}
          checked={askPermission}
          disabled={disabled}
          onCheckedChange={value => onChange(value === true)}
        />
        <Label htmlFor={askId} className="cursor-pointer font-medium">Ask for tool permission</Label>
      </div>
    </section>
  );
}
