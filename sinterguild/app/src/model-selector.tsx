import {
  Badge, Button, Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList,
  IconCheck, IconChevronDown, IconSparkles, IconX, Separator,
} from "@r59q/sinterguild-ui/source";
import type { ButtonHTMLAttributes, Ref } from "react";
import { filterAndGroupModels } from "./model-selector-state.js";
import type { ModelGroup, ModelOption } from "./model-selector-state.js";

interface ModelTriggerProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> {
  ref?: Ref<HTMLButtonElement>;
  selected?: ModelOption;
  count: number;
  open: boolean;
}

/** Compact composer trigger displaying the chosen model and its provider badge. */
export function ModelTriggerPill({ ref, selected, count, open, disabled, className = "", ...props }: ModelTriggerProps) {
  return (
    <button
      ref={ref}
      type="button"
      className={`chat-pill chat-model-trigger sg-focus ${className}`.trim()}
      data-selected={selected ? "true" : undefined}
      aria-label={selected ? `Model: ${selected.displayName}` : "Model"}
      aria-expanded={open}
      aria-haspopup="listbox"
      disabled={disabled || !count}
      {...props}
    >
      <IconSparkles className="h-4 w-4 shrink-0 text-primary" />
      <span className="chat-model-trigger-name">{selected ? selected.displayName : "No ready models"}</span>
      {selected && !selected.isFallback && (
        <Badge variant="secondary" className="shrink-0 px-2 py-0 text-[11px] leading-5">
          {selected.clientLabel}
        </Badge>
      )}
      <IconChevronDown className="chat-pill-arrow h-3.5 w-3.5 shrink-0 opacity-70" />
    </button>
  );
}

interface ModelSelectorPanelProps {
  options: readonly ModelOption[];
  selectedKey: string;
  query: string;
  onQuery: (value: string) => void;
  onSelect: (option: ModelOption) => void;
  onClose: () => void;
}

/** Searchable provider-grouped model picker built on shadcn Command inside a Popover. */
export function ModelSelectorPanel({ options, selectedKey, query, onQuery, onSelect, onClose }: ModelSelectorPanelProps) {
  const groups = filterAndGroupModels(options, query);
  const shown = groups.reduce((total, group) => total + group.models.length, 0);

  return (
    <section className="chat-command-panel" aria-label="Model selector">
      <div className="chat-command-header">
        <div className="chat-model-panel-head">
          <h3 className="chat-picker-title">Model</h3>
          <span className="chat-model-count" aria-live="polite">{modelSummary(options.length, shown, query)}</span>
        </div>
        <Button type="button" variant="ghost" size="icon" aria-label="Close model selector" onClick={onClose}>
          <IconX />
        </Button>
      </div>
      <Separator />
      <Command label="Search models" shouldFilter={false} loop className="rounded-none bg-transparent">
        <CommandInput
          placeholder="Search by model or provider…"
          value={query}
          onValueChange={onQuery}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
        />
        <CommandList aria-label="Models" className="chat-model-list">
          {groups.length ? (
            groups.map(group => (
              <ModelGroupSection key={group.client} group={group} selectedKey={selectedKey} onSelect={onSelect} />
            ))
          ) : (
            <CommandEmpty>
              <p role="status">No models match your search.</p>
              <Button type="button" variant="secondary" size="sm" onClick={() => onQuery("")}>Clear search</Button>
            </CommandEmpty>
          )}
        </CommandList>
      </Command>
    </section>
  );
}

function ModelGroupSection({
  group, selectedKey, onSelect,
}: {
  group: ModelGroup;
  selectedKey: string;
  onSelect: (option: ModelOption) => void;
}) {
  return (
    <CommandGroup heading={group.label}>
      {group.models.map(option => {
        const active = option.key === selectedKey;
        const badgeId = option.displayId ?? option.model;
        const showId = Boolean(badgeId && badgeId.toLowerCase() !== option.displayName.toLowerCase());
        return (
          <CommandItem
            key={option.key}
            value={option.key}
            data-active={active ? "true" : undefined}
            onSelect={() => onSelect(option)}
            className="items-center py-2.5"
          >
            <span className="chat-model-option-main">
              <span className="chat-model-option-head">
                <strong className="chat-model-option-title">{option.displayName}</strong>
                {showId && <code className="chat-model-option-id">{badgeId}</code>}
              </span>
              {option.description && <small className="chat-model-option-desc">{option.description}</small>}
            </span>
            {active && <IconCheck className="chat-model-option-check" />}
          </CommandItem>
        );
      })}
    </CommandGroup>
  );
}

function modelSummary(total: number, shown: number, query: string): string {
  const noun = total === 1 ? "model" : "models";
  return query.trim() ? `Showing ${shown} of ${total}` : `${total} ${noun}`;
}
