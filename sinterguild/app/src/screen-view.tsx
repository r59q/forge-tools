import { useEffect, useRef, useState } from "react";
import type { AuthUser } from "./auth-api.js";
import { AuthLoginView, BootstrapView } from "./auth-entry-view.js";
import { canAccessAdmin, isAdmin } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { ChatWorkspace } from "./chat-workspace.js";
import { InviteCreation, InviteRedemption } from "./invite-view.js";
import { adminOnboardingScreen, deploymentId, markSetupComplete, operatorSetupScreen } from "./main.js";
import type { Screen } from "./main.js";
import { SessionBar } from "./session-bar.js";
import type { SessionSection } from "./session-bar.js";
import { SettingsView } from "./settings-view.js";
import { SetupWizard } from "./setup-wizard.js";
import { SignIn } from "./sign-in.js";
import { Workspace } from "./workspace.js";
import type { WorkspaceScreen } from "./workspace.js";

type Navigate = (screen: Screen) => void;

/** Render the current auth, entry, admin, or workspace screen. */
export function ScreenView({ screen, navigate }: { screen: Screen; navigate: Navigate }) {
  const [workspaceView, setWorkspaceView] = useState<WorkspaceScreen["view"]>();
  const session = screenSession(screen);

  function navigateSection(section: SessionSection) {
    if (!session) return;
    if (section === "chats") {
      navigate({ view: "workspace", session, initial: "chats" });
      return;
    }
    navigate({ view: "settings", session, section: "general" });
  }

  return (
    <div className="sg-app-frame">
      {session && (
        <SessionBar
          session={session}
          activeSection={activeSectionFor(screen, workspaceView)}
          onNavigate={navigateSection}
          onSignedOut={() => navigate({
            view: "login",
            providers: session.providers,
            localAuthEnabled: Boolean(session.localAuthEnabled),
          })}
        />
      )}
      <ScreenContent screen={screen} navigate={navigate} onWorkspaceView={setWorkspaceView} />
    </div>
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
  const onboarding = useRef<AbortController>(null);
  useEffect(() => () => onboarding.current?.abort(), []);

  function enterAfterLogin(user: AuthUser, providers: AuthSession["providers"], localAuthEnabled: boolean) {
    const nextSession: AuthSession = { user, providers, localAuthEnabled };
    if (!isAdmin(user)) {
      navigate({ view: "workspace", session: nextSession, initial: "chats" });
      return;
    }
    onboarding.current?.abort();
    const controller = new AbortController();
    onboarding.current = controller;
    void adminOnboardingScreen(nextSession, controller.signal).then(next => {
      if (!controller.signal.aborted) navigate(next);
    }, () => {
      if (!controller.signal.aborted) navigate({ view: "workspace", session: nextSession, initial: "chats" });
    });
  }

  switch (screen.view) {
    case "bootstrap":
      return (
        <BootstrapView
          providers={screen.providers}
          bootstrapCodeRequired={screen.bootstrapCodeRequired}
          localAuthEnabled={screen.localAuthEnabled}
          initialError={screen.initialError}
          onAuthenticated={user => navigate({
            view: "workspace",
            session: { user, providers: screen.providers, localAuthEnabled: screen.localAuthEnabled },
            initial: "setup",
            setupStep: "forges",
          })}
        />
      );
    case "login":
      return (
        <AuthLoginView
          providers={screen.providers}
          localAuthEnabled={screen.localAuthEnabled}
          initialError={screen.initialError}
          onAuthenticated={user => enterAfterLogin(user, screen.providers, screen.localAuthEnabled)}
        />
      );
    case "operator":
      return <OperatorEntry navigate={navigate} />;
    case "settings":
      return (
        <SettingsView
          session={screen.session}
          section={screen.section}
          onSelectSection={section => navigate({ view: "settings", session: screen.session, section })}
          onBackToChats={() => navigate({ view: "workspace", session: screen.session, initial: "chats" })}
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
      alternates={[{ label: "Sign in to chat", open: () => navigate({ view: "workspace" }) }]}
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
    const { operator, session, initial, setupStep } = entry;
    const signedOut = () => navigate(session
      ? { view: "login", providers: session.providers, localAuthEnabled: Boolean(session.localAuthEnabled) }
      : { view: "workspace" });
    const workspace = new Workspace(
      next => {
        onView(next.view);
        show(next);
      },
      signedOut,
      operator,
      () => markSetupComplete(deploymentId),
      session,
    );
    if (session) {
      if (initial === "setup" && canAccessAdmin(session)) workspace.setup(setupStep ?? "forges");
      else workspace.openSessionChats();
    } else if (operator) {
      workspace.setup(setupStep ?? "forges");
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
    case "setup":
      return <SetupWizard options={screen.options} />;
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

function activeSectionFor(screen: Screen, workspaceView?: WorkspaceScreen["view"]): SessionSection | undefined {
  if (screen.view === "settings") return "settings";
  if (screen.view === "workspace" && workspaceView === "setup") return undefined;
  return "chats";
}
