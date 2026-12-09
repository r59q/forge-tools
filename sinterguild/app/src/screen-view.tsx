import { useEffect, useRef, useState } from "react";
import { ClientSetup } from "./client-setup-view.js";
import { ConnectionView } from "./connection-view.js";
import { InviteCreation, InviteRedemption } from "./invite-view.js";
import { MachineSetup } from "./machine-view.js";
import { operatorSetupScreen } from "./main.js";
import type { Screen } from "./main.js";
import { RepositoryView } from "./repository-view.js";
import { SignIn } from "./sign-in.js";
import { Workspace } from "./workspace.js";
import type { WorkspaceScreen } from "./workspace.js";

type Navigate = (screen: Screen) => void;

/** Render the current entry, repository setup or workspace screen. */
export function ScreenView({ screen, navigate }: { screen: Screen; navigate: Navigate }) {
  switch (screen.view) {
    case "operator":
      return <OperatorEntry navigate={navigate} />;
    case "connection":
      return (
        <ConnectionView
          operator={screen.operator}
          onConnected={() => navigate({ view: "repositories", operator: screen.operator, connected: true })}
          onBack={screen.canGoBack ? () => navigate({ view: "repositories", operator: screen.operator }) : undefined}
        />
      );
    case "repositories":
      return (
        <RepositoryView
          operator={screen.operator}
          connected={screen.connected}
          onConfirm={repositories => navigate({ view: "workspace", repositories, operator: screen.operator })}
          onAdd={() => navigate({ view: "connection", operator: screen.operator, canGoBack: true })}
        />
      );
    case "workspace":
      return <WorkspaceView entry={screen} navigate={navigate} />;
  }
}

function OperatorEntry({ navigate }: { navigate: Navigate }) {
  return (
    <SignIn
      label="Management operator token"
      action="Begin setup"
      alternates={[{ label: "Sign in to chat", open: () => navigate({ view: "workspace", repositories: [] }) }]}
      open={async (operator, signal) => {
        const next = await operatorSetupScreen(operator, signal);
        if (!next) return false;
        navigate(next);
        return true;
      }}
    />
  );
}

function WorkspaceView({ entry, navigate }: { entry: Extract<Screen, { view: "workspace" }>; navigate: Navigate }) {
  const [screen, show] = useState<WorkspaceScreen>();
  useEffect(() => {
    const { repositories, operator } = entry;
    const setup = repositories.length ? undefined : () => navigate({ view: "operator" });
    const signedOut = () => navigate({ view: "workspace", repositories });
    const workspace = new Workspace(show, repositories, signedOut, operator, setup);
    if (operator) workspace.setup(true);
    else workspace.signIn();
    return () => workspace.dispose();
  }, [entry, navigate]);

  switch (screen?.view) {
    case "sign-in":
      return <SignIn key={screen.options.label} {...screen.options} />;
    case "client-setup":
      return <ClientSetup options={screen.options} />;
    case "machines":
      return <MachineSetup options={screen.options} />;
    case "create-invite":
      return <InviteCreation operator={screen.operator} back={screen.back} />;
    case "redeem-invite":
      return <InviteRedemption {...screen} />;
    case "legacy":
      return <LegacyView mount={screen.mount} />;
    case "refreshing":
      return <p role="status">Refreshing machines…</p>;
    default:
      return <p role="status">Opening workspace…</p>;
  }
}

function LegacyView({ mount }: { mount: (root: HTMLElement) => (() => void) | void }) {
  const host = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!host.current) return;
    const root = document.createElement("div");
    root.id = "app";
    host.current.append(root);
    const leave = mount(root);
    return () => {
      root.remove();
      leave?.();
    };
  }, [mount]);
  return <div className="forge-chat-app" ref={host} />;
}
