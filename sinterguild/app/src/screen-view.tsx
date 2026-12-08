import { useEffect, useRef, useState } from "react";
import { mountRepositoryPicker } from "../../connection/src/repository-picker.js";
import { mountConnectionSetup } from "../../connection/src/setup.js";
import { InviteCreation, InviteRedemption } from "./invite-view.js";
import { deploymentId } from "./main.js";
import type { Screen } from "./main.js";
import { listConnections, managementTransport } from "./management.js";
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
    case "repositories":
      return <LegacyView mount={root => mountRepositorySetup(root, screen, navigate)} />;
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
        const connections = await listConnections(managementTransport(operator), signal);
        if (!connections) return false;
        signal.throwIfAborted();
        if (connections.length) navigate({ view: "repositories", operator });
        else navigate({ view: "connection", operator, canGoBack: false });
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

function mountRepositorySetup(
  root: HTMLElement, screen: Extract<Screen, { view: "connection" | "repositories" }>, navigate: Navigate,
) {
  const managementFetch = managementTransport(screen.operator);
  const open = (next: Screen) => { if (root.isConnected) navigate(next); };
  if (screen.view === "connection") {
    const connected = () => open({ view: "repositories", operator: screen.operator });
    mountConnectionSetup(root, {
      managementFetch, onConnected: connected, onBack: screen.canGoBack ? connected : undefined,
    });
    return;
  }
  void mountRepositoryPicker(root, {
    managementFetch, deploymentId,
    onComplete: repositories => open({ view: "workspace", repositories, operator: screen.operator }),
    onAddConnection: () => open({ view: "connection", operator: screen.operator, canGoBack: true }),
  });
}
