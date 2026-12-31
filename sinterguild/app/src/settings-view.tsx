import {
  Button, IconFolderGit, IconServer, IconSliders, IconSparkles, IconUser, IconUsers,
} from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { AccountSettingsSection } from "./account-settings-section.js";
import { canAccessAdmin } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { ForgeConnectionsStep } from "./forge-connections-step.js";
import { GeneralSettingsSection } from "./general-settings-section.js";
import type { Machine } from "./machine-api.js";
import { MachineSetup } from "./machine-view.js";
import { ProvidersStep } from "./providers-step.js";
import { resolveSettingsSection, settingsNavGroups } from "./settings-state.js";
import type { SettingsSection } from "./settings-state.js";
import { UsersAdminView } from "./users-admin-view.js";

interface SettingsViewProps {
  session: AuthSession;
  section?: SettingsSection;
  onSelectSection: (section: SettingsSection) => void;
  onBackToChats: () => void;
}

/** Unified Settings page hosting Personal preferences/account and Admin workspace configuration sub-menus. */
export function SettingsView({ session, section, onSelectSection, onBackToChats }: SettingsViewProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [selectedMachine, setSelectedMachine] = useState<Machine>();
  const admin = canAccessAdmin(session);
  const active = resolveSettingsSection(section, admin);
  const groups = settingsNavGroups(admin);

  useEffect(() => {
    heading.current?.focus();
  }, []);

  function selectSection(next: SettingsSection) {
    if (next !== "providers") setSelectedMachine(undefined);
    onSelectSection(next);
  }

  function openMachineProviders(machine: Machine) {
    setSelectedMachine(machine);
    onSelectSection("providers");
  }

  return (
    <main className="client-setup-screen settings-screen">
      <header className="settings-header">
        <div className="setup-card-header">
          <div>
            <h1 className="sg-focus" ref={heading} tabIndex={-1}>Settings</h1>
            <p className="setup-hint">
              {admin
                ? "Manage your preferences, account, connected forges, machines, AI providers, and users."
                : "Manage your chat defaults and account sign-in methods."}
            </p>
          </div>
          <Button variant="secondary" onClick={onBackToChats}>Back to chats</Button>
        </div>
      </header>
      <div className="settings-shell">
        <nav className="settings-nav" aria-label="Settings sections">
          {groups.map(group => (
            <div key={group.id} className="settings-nav-group">
              <p className="settings-nav-heading">{group.label}</p>
              <ul className="settings-nav-list">
                {group.items.map(item => {
                  const current = item.id === active;
                  return (
                    <li key={item.id}>
                      <button
                        type="button"
                        className="sg-focus settings-nav-item"
                        aria-current={current ? "page" : undefined}
                        onClick={() => selectSection(item.id)}
                      >
                        <SectionIcon section={item.id} />
                        <span>{item.label}</span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}
        </nav>
        <div className="settings-content">
          <SettingsContent
            active={active}
            session={session}
            selectedMachine={selectedMachine}
            onSelectMachine={setSelectedMachine}
            onOpenMachineProviders={openMachineProviders}
            onGoToMachines={() => selectSection("machines")}
            onBackToChats={onBackToChats}
          />
        </div>
      </div>
    </main>
  );
}

function SectionIcon({ section }: { section: SettingsSection }) {
  switch (section) {
    case "general":
      return <IconSliders className="h-4 w-4 shrink-0" />;
    case "account":
      return <IconUser className="h-4 w-4 shrink-0" />;
    case "forges":
      return <IconFolderGit className="h-4 w-4 shrink-0" />;
    case "machines":
      return <IconServer className="h-4 w-4 shrink-0" />;
    case "providers":
      return <IconSparkles className="h-4 w-4 shrink-0" />;
    case "users":
      return <IconUsers className="h-4 w-4 shrink-0" />;
  }
}

interface ContentProps {
  active: SettingsSection;
  session: AuthSession;
  selectedMachine?: Machine;
  onSelectMachine: (machine?: Machine) => void;
  onOpenMachineProviders: (machine: Machine) => void;
  onGoToMachines: () => void;
  onBackToChats: () => void;
}

function SettingsContent({
  active, session, selectedMachine, onSelectMachine, onOpenMachineProviders, onGoToMachines, onBackToChats,
}: ContentProps) {
  switch (active) {
    case "general":
      return <GeneralSettingsSection />;
    case "account":
      return <AccountSettingsSection session={session} />;
    case "forges":
      return <ForgeConnectionsStep />;
    case "machines":
      return <MachineSetup options={{ openSetup: onOpenMachineProviders }} />;
    case "providers":
      return (
        <ProvidersStep
          selectedMachine={selectedMachine}
          onSelectMachine={onSelectMachine}
          onGoToMachines={onGoToMachines}
          sessionUserId={session.user.id}
        />
      );
    case "users":
      return (
        <UsersAdminView
          embedded
          currentUserId={session.user.id}
          providers={session.providers}
          onBack={onBackToChats}
        />
      );
  }
}
