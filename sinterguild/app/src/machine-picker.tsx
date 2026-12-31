import {
  Badge, Button, Collapsible, CollapsibleContent, CollapsibleTrigger,
  IconCheck, IconChevronDown, IconServer, IconSparkles, IconX, Label, Separator, Switch, Textarea,
} from "@r59q/sinterguild-ui/source";
import { useId, useState } from "react";
import type { ButtonHTMLAttributes, Ref } from "react";
import type { ChatMachine } from "../../../forge-chat/frontend/src/types.js";
import {
  defaultAutoSelectInstructions,
  formatPrePromptMachineSummary,
  machineSpecBadges,
  machineSpecCompact,
} from "./machine-specs.js";

interface MachineTriggerProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> {
  ref?: Ref<HTMLButtonElement>;
  selected?: ChatMachine;
  autoSelect: boolean;
  open: boolean;
}

function triggerAriaLabel(autoSelect: boolean, selected?: ChatMachine): string {
  if (autoSelect) return "Machine: Auto-select";
  if (selected) return `Machine: ${selected.label}`;
  return "Machine";
}

/** Compact composer trigger showing the selected machine (with compact specs) or Auto-select mode. */
export function MachineTriggerPill({ ref, selected, autoSelect, open, disabled, className = "", ...props }: MachineTriggerProps) {
  const label = autoSelect ? "Auto-select" : selected?.label ?? "Choose a machine";
  const compactSpecs = !autoSelect ? machineSpecCompact(selected?.specs) : "";
  const ariaLabel = triggerAriaLabel(autoSelect, selected);

  return (
    <button
      ref={ref}
      type="button"
      className={`chat-pill chat-machine-trigger sg-focus ${className}`.trim()}
      data-selected={autoSelect || selected ? "true" : undefined}
      aria-label={ariaLabel}
      aria-expanded={open}
      aria-haspopup="listbox"
      disabled={disabled}
      {...props}
    >
      {autoSelect
        ? <IconSparkles className="h-4 w-4 shrink-0 text-primary" />
        : <IconServer className="h-4 w-4 shrink-0 text-primary" />}
      <span className="chat-pill-label">{label}</span>
      {autoSelect && <Badge variant="accent" className="shrink-0 px-2 py-0 text-[11px] leading-5">Auto</Badge>}
      {compactSpecs && <Badge variant="secondary" className="shrink-0 px-2 py-0 text-[11px] leading-5">{compactSpecs}</Badge>}
      <IconChevronDown className="chat-pill-arrow h-3.5 w-3.5 shrink-0 opacity-70" />
    </button>
  );
}

interface MachinePickerPanelProps {
  machines: readonly ChatMachine[];
  selectedId: string;
  autoSelect: boolean;
  customInstructions: string;
  onAutoSelect: (enabled: boolean) => void;
  onCustomInstructions: (value: string) => void;
  onSelect: (id: string) => void;
  onClose: () => void;
}

/** Popover panel displaying each machine's hardware specs and shadcn Switch/Collapsible auto-select controls. */
export function MachinePickerPanel({
  machines, selectedId, autoSelect, customInstructions,
  onAutoSelect, onCustomInstructions, onSelect, onClose,
}: MachinePickerPanelProps) {
  const [editingPrompt, setEditingPrompt] = useState(false);

  return (
    <section className="chat-picker-panel chat-machine-panel setup-fields" aria-label="Machine selector">
      <div className="chat-picker-header">
        <div className="chat-model-panel-head">
          <h3 className="chat-picker-title">Machine</h3>
          <span className="chat-model-count">{machines.length} {machines.length === 1 ? "host" : "hosts"}</span>
        </div>
        <Button type="button" variant="ghost" size="icon" aria-label="Close machine selector" onClick={onClose}>
          <IconX />
        </Button>
      </div>
      <Separator />
      <AutoSelectSection
        machines={machines}
        enabled={autoSelect}
        editing={editingPrompt}
        customInstructions={customInstructions}
        onToggle={onAutoSelect}
        onToggleEdit={setEditingPrompt}
        onChangeInstructions={onCustomInstructions}
      />
      <div className="chat-model-list" role="listbox" aria-label="Machines">
        {machines.map(machine => {
          const active = !autoSelect && machine.id === selectedId;
          const badges = machineSpecBadges(machine.specs);
          return (
            <button
              key={machine.id}
              type="button"
              role="option"
              aria-selected={active}
              className="chat-model-option sg-focus"
              data-selected={active ? "true" : undefined}
              onClick={() => onSelect(machine.id)}
            >
              <span className="chat-model-option-main">
                <strong className="chat-model-option-title">{machine.label}</strong>
                {badges.length > 0 ? (
                  <span className="chat-machine-specs-row">
                    {badges.map(badge => (
                      <Badge key={badge} variant="secondary" className="px-2 py-0 text-[11px] font-medium leading-5">
                        {badge}
                      </Badge>
                    ))}
                  </span>
                ) : (
                  <small className="chat-model-option-desc">Specs unavailable</small>
                )}
              </span>
              {active && <IconCheck className="chat-model-option-check" />}
            </button>
          );
        })}
      </div>
    </section>
  );
}

function prePromptButtonLabel(editing: boolean, isCustom: boolean): string {
  if (editing) return "Hide pre-prompt";
  if (isCustom) return "Customize pre-prompt (edited)";
  return "Customize pre-prompt";
}

function AutoSelectSection({
  machines, enabled, editing, customInstructions, onToggle, onToggleEdit, onChangeInstructions,
}: {
  machines: readonly ChatMachine[];
  enabled: boolean;
  editing: boolean;
  customInstructions: string;
  onToggle: (enabled: boolean) => void;
  onToggleEdit: (open: boolean) => void;
  onChangeInstructions: (value: string) => void;
}) {
  const switchId = useId();
  const promptId = useId();
  const isCustom = customInstructions.trim() !== "" && customInstructions.trim() !== defaultAutoSelectInstructions;
  const specLines = formatPrePromptMachineSummary(machines);

  return (
    <div className="chat-auto-section">
      <div className="chat-auto-toggle">
        <Switch id={switchId} checked={enabled} onCheckedChange={onToggle} />
        <Label htmlFor={switchId} className="chat-auto-toggle-copy cursor-pointer font-normal">
          <strong>Auto-select machine</strong>
          <small>Run a pre-prompt with machine CPU, RAM, and GPU specs to choose the best host.</small>
        </Label>
      </div>
      {enabled && (
        <Collapsible open={editing} onOpenChange={onToggleEdit} className="chat-preprompt-controls">
          <CollapsibleTrigger asChild>
            <Button type="button" variant="ghost" size="sm">
              {prePromptButtonLabel(editing, isCustom)}
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent className="chat-preprompt-box">
            <div className="chat-preprompt-head">
              <Label htmlFor={promptId} className="text-xs">Machine selection instructions</Label>
              {isCustom && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => onChangeInstructions(defaultAutoSelectInstructions)}
                >
                  Reset default
                </Button>
              )}
            </div>
            <Textarea
              id={promptId}
              rows={3}
              className="chat-preprompt-textarea"
              value={customInstructions}
              onChange={event => onChangeInstructions(event.currentTarget.value)}
            />
            <div className="chat-preprompt-preview" aria-label="Specs included in pre-prompt">
              <span className="chat-preprompt-preview-title">Specs provided to pre-prompt</span>
              <ul>
                {specLines.map(line => <li key={line}>{line}</li>)}
              </ul>
            </div>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  );
}
