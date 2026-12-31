import {
  Alert, Badge, Button, Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle,
  Label, Switch, TextareaField,
} from "@r59q/sinterguild-ui/source";
import { useId, useState } from "react";
import type { FormEvent } from "react";
import { defaultAutoSelectInstructions } from "./machine-specs.js";
import { defaultChatPreferences, loadChatPreferences, saveChatPreferences } from "./settings-state.js";

/** Configure browser-persisted defaults for chat creation and automatic machine selection. */
export function GeneralSettingsSection() {
  const initial = useState(() => loadChatPreferences())[0];
  const [autoSelectMachine, setAutoSelectMachine] = useState(initial.autoSelectMachine);
  const [instructions, setInstructions] = useState(initial.autoSelectInstructions);
  const [notice, setNotice] = useState("");
  const isCustomPrompt = instructions.trim() !== "" && instructions.trim() !== defaultAutoSelectInstructions;

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const saved = saveChatPreferences({ autoSelectMachine, autoSelectInstructions: instructions });
    setAutoSelectMachine(saved.autoSelectMachine);
    setInstructions(saved.autoSelectInstructions);
    setNotice("Preferences saved.");
  }

  function resetDefaults() {
    const saved = saveChatPreferences(defaultChatPreferences);
    setAutoSelectMachine(saved.autoSelectMachine);
    setInstructions(saved.autoSelectInstructions);
    setNotice("Restored default preferences.");
  }

  return (
    <section className="setup-step-section" aria-labelledby="general-settings-heading">
      <header>
        <h2 id="general-settings-heading">General</h2>
        <p className="setup-hint">
          Configure default behavior for new chats and automatic machine routing in this browser.
        </p>
      </header>
      {notice && <Alert tone="success" title={notice} />}
      <RoutingPreferencesCard
        autoSelectMachine={autoSelectMachine}
        instructions={instructions}
        hasNonDefaults={autoSelectMachine || isCustomPrompt}
        onAutoSelect={checked => { setAutoSelectMachine(checked); setNotice(""); }}
        onInstructions={value => { setInstructions(value); setNotice(""); }}
        onSubmit={submit}
        onReset={resetDefaults}
      />
      <AppearanceCard />
    </section>
  );
}

interface RoutingCardProps {
  autoSelectMachine: boolean;
  instructions: string;
  hasNonDefaults: boolean;
  onAutoSelect: (checked: boolean) => void;
  onInstructions: (value: string) => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onReset: () => void;
}

function RoutingPreferencesCard({
  autoSelectMachine, instructions, hasNonDefaults, onAutoSelect, onInstructions, onSubmit, onReset,
}: RoutingCardProps) {
  const switchId = useId();
  const promptId = useId();
  return (
    <Card>
      <form className="grid gap-4" onSubmit={onSubmit}>
        <CardHeader>
          <div className="grid gap-1">
            <CardTitle>Chat &amp; machine routing</CardTitle>
            <CardDescription>
              Defaults applied when opening a new chat composer in this browser.
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent>
          <div className="settings-toggle">
            <Switch id={switchId} checked={autoSelectMachine} onCheckedChange={onAutoSelect} />
            <Label htmlFor={switchId} className="settings-toggle-copy cursor-pointer font-normal">
              <strong>Auto-select machine by default</strong>
              <small>
                Start new chats with Auto-select enabled so a pre-prompt compares each machine&apos;s CPU cores,
                available RAM, GPU, and billing (preferring subscriptions over API keys).
              </small>
            </Label>
          </div>
          <TextareaField
            id={promptId}
            label="Default machine selection pre-prompt"
            hint="Applied automatically whenever Auto-select machine is enabled. You can still override it per chat."
            rows={4}
            maxLength={2000}
            value={instructions}
            onChange={event => onInstructions(event.currentTarget.value)}
          />
        </CardContent>
        <CardFooter>
          <Button type="submit">Save preferences</Button>
          {hasNonDefaults && (
            <Button type="button" variant="secondary" onClick={onReset}>Reset defaults</Button>
          )}
        </CardFooter>
      </form>
    </Card>
  );
}

function AppearanceCard() {
  return (
    <Card aria-labelledby="appearance-heading">
      <CardHeader>
        <div className="grid gap-1">
          <CardTitle id="appearance-heading">Appearance</CardTitle>
          <CardDescription>
            Nordic Frost automatically adapts between light and dark modes based on your operating system preference.
          </CardDescription>
        </div>
        <Badge variant="accent">Nordic Frost</Badge>
      </CardHeader>
      <div className="appearance-swatches" aria-label="Theme color tokens">
        <span className="appearance-swatch" data-token="primary">Primary</span>
        <span className="appearance-swatch" data-token="secondary">Secondary</span>
        <span className="appearance-swatch" data-token="accent">Accent</span>
        <span className="appearance-swatch" data-token="surface">Surface</span>
      </div>
    </Card>
  );
}
