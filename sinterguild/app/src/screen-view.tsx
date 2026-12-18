import { useEffect, useRef, useState } from "react";
import { loadRepositorySelection } from "../../connection/src/repository-picker.js";
import { AuthLoginView, BootstrapView } from "./auth-entry-view.js";
import { canAccessAdmin } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { ChatWorkspace } from "./chat-workspace.js";
import { ClientSetup } from "./client-setup-view.js";
import { ConnectionView } from "./connection-view.js";
import { InviteCreation, InviteRedemption } from "./invite-view.js";
import { MachineSetup } from "./machine-view.js";
import { adminSetupScreen, deploymentId, operatorSetupScreen } from "./main.js";
import type { Screen } from "./main.js";
import { RepositoryView } from "./repository-view.js";
import { SessionBar } from "./session-bar.js";
import type { SessionSection } from "./session-bar.js";
import { SignIn } from "./sign-in.js";
import { UsersAdminView } from "./users-admin-view.js";
import { Workspace } from "./workspace.js";
import type { WorkspaceScreen } from "./workspace.js";

type Navigate = (screen: Screen) => void;

/** Render the current auth, entry, repository setup, admin, or workspace screen. */
export function ScreenView({ screen, navigate }: { screen: Screen; navigate: Navigate }) {
  const navRequest = useRef<AbortController>(null);
  const [workspaceView, setWorkspaceView] = useState<WorkspaceScreen["view"]>();

  useEffect(() => () => navRequest.current?.abort(), []);

  const session = screenSession(screen);

  function navigateSection(section: SessionSection) {
    if (!session) return;
    navRequest.current?.abort();
    const repositories = loadRepositorySelection(deploymentId);
    if (section === "chats") {
      navigate({ view: "workspace", repositories, session, initial: "chats" });
      return;
    }
    if (!canAccessAdmin(session)) return;
    if (section === "client-setup") {
      navigate({ view: "workspace", repositories, session, initial: "client-setup" });
      return;
    }
    if (section === "users") {
      navigate({ view: "users", session, repositories });
      return;
    }
    const controller = new AbortController();
    navRequest.current = controller;
    void adminSetupScreen(session, controller.signal, repositories).then(next => {
      if (!controller.signal.aborted) navigate(next);
    }).catch(() => {});
  }

  return (
    <>
      {session && (
        <SessionBar
          session={session}
          activeSection={activeSectionFor(screen, workspaceView)}
          onNavigate={navigateSection}
          onSignedOut={() => navigate({ view: "login", providers: session.providers })}
        />
      )}
      <ScreenContent screen={screen} navigate={navigate} onWorkspaceView={setWorkspaceView} />
    </>
  );
}

function ScreenContent({
  screen,
  navigate,
  onWorkspaceView,
}: {
  screen: Screen;
  navigate: Navigate;
  onWorkspaceView: (view?: WorkspaceScreen["view"]) => void;
}) {
  switch (screen.view) {
    case "bootstrap":
      return <BootstrapView providers={screen.providers} initialError={screen.initialError} />;
    case "login":
      return <AuthLoginView providers={screen.providers} initialError={screen.initialError} />;
    case "operator":
      return <OperatorEntry navigate={navigate} />;
    case "connection":
      return (
        <ConnectionView
          operator={screen.operator}
          onConnected={() => navigate({ view: "repositories", operator: screen.operator, session: screen.session, connected: true })}
          onBack={screen.canGoBack ? () => navigate({ view: "repositories", operator: screen.operator, session: screen.session }) : undefined}
        />
      );
    case "repositories":
      return (
        <RepositoryView
          operator={screen.operator}
          connected={screen.connected}
          onConfirm={repositories => navigate({
            view: "workspace",
            repositories,
            operator: screen.operator,
            session: screen.session,
            initial: screen.session ? "client-setup" : undefined,
          })}
          onAdd={() => navigate({ view: "connection", operator: screen.operator, session: screen.session, canGoBack: true })}
        />
      );
    case "users":
      if (!canAccessAdmin(screen.session)) {
        return <WorkspaceView entry={{ view: "workspace", repositories: screen.repositories, session: screen.session }}
          navigate={navigate} onView={onWorkspaceView} />;
      }
      return (
        <UsersAdminView
          currentUserId={screen.session.user.id}
          providers={screen.session.providers}
          onBack={() => navigate({ view: "workspace", repositories: screen.repositories, session: screen.session, initial: "chats" })}
        />
      );
    case "workspace":
      return <WorkspaceView entry={screen} navigate={navigate} onView={onWorkspaceView} />;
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

function WorkspaceView({
  entry,
  navigate,
  onView,
}: {
  entry: Extract<Screen, { view: "workspace" }>;
  navigate: Navigate;
  onView: (view?: WorkspaceScreen["view"]) => void;
}) {
  const [screen, show] = useState<WorkspaceScreen>();
  useEffect(() => {
    const { repositories, operator, session, initial } = entry;
    const setup = !session && !repositories.length ? () => navigate({ view: "operator" }) : undefined;
    const signedOut = () => navigate(session
      ? { view: "login", providers: session.providers }
      : { view: "workspace", repositories });
    const workspace = new Workspace(next => {
      onView(next.view);
      show(next);
    }, repositories, signedOut, operator, setup, session);
    if (session) {
      if (initial === "client-setup" && canAccessAdmin(session)) workspace.setup(!repositories.length);
      else workspace.openSessionChats();
    } else if (operator) {
      workspace.setup(true);
    } else {
      workspace.signIn();
    }
    return () => {
      onView(undefined);
      workspace.dispose();
    };
  }, [entry, navigate, onView]);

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
    case "chats":
      return <ChatWorkspace options={screen.options} />;
    case "refreshing":
      return <p role="status">Refreshing machines…</p>;
    default:
      return <p role="status">Opening workspace…</p>;
  }
}

function screenSession(screen: Screen): AuthSession | undefined {
  if ("session" in screen) return screen.session;
  return undefined;
}

function activeSectionFor(screen: Screen, workspaceView?: WorkspaceScreen["view"]): SessionSection {
  if (screen.view === "users") return "users";
  if (screen.view === "connection" || screen.view === "repositories") return "repositories";
  if (screen.view === "workspace" && (workspaceView === "client-setup" || workspaceView === "machines")) {
    return "client-setup";
  }
  return "chats";
}
