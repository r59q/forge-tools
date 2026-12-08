import { loadRepositorySelection, mountRepositoryPicker } from "../../connection/src/repository-picker.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { mountConnectionSetup } from "../../connection/src/setup.js";
import { chatNavigation } from "./chat-navigation.js";
import { listConnections, managementTransport } from "./management.js";
import { Workspace } from "./workspace.js";
import { mountSignIn } from "./sign-in.js";

const deploymentId = "sinterguild";

/** Client-side handoffs between the existing SinterGuild views. */
export type Screen =
  | { view: "operator" }
  | { view: "connection"; operator: string; canGoBack: boolean }
  | { view: "repositories"; operator: string }
  | { view: "workspace"; repositories: readonly RepositoryIdentity[]; operator?: string };

/** Restore a repository selection or bookmarked chat once the browser is ready. */
export function initialScreen(): Screen {
  const repositories = loadRepositorySelection(deploymentId);
  if (repositories.length || chatNavigation.current()) return { view: "workspace", repositories };
  return { view: "operator" };
}

/** Mount a screen in the React shell and release any active work when it leaves. */
export function mountScreen(host: HTMLElement, screen: Screen, navigate: (next: Screen) => void): () => void {
  const root = document.createElement("div");
  root.id = "app";
  host.replaceChildren(root);
  let leave: (() => void) | undefined;
  const open = (next: Screen) => {
    if (root.parentNode === host) navigate(next);
  };
  switch (screen.view) {
    case "operator":
      mountSignIn(root, {
        label: "Management operator token",
        action: "Begin setup",
        alternates: [{ label: "Sign in to chat", open: () => open({ view: "workspace", repositories: [] }) }],
        async open(operator) {
          const connections = await listConnections(managementTransport(operator));
          if (!connections) return false;
          if (connections.length) open({ view: "repositories", operator });
          else open({ view: "connection", operator, canGoBack: false });
          return true;
        },
      });
      break;
    case "connection": {
      const connected = () => open({ view: "repositories", operator: screen.operator });
      mountConnectionSetup(root, {
        managementFetch: managementTransport(screen.operator), onConnected: connected,
        onBack: screen.canGoBack ? connected : undefined,
      });
      break;
    }
    case "repositories":
      void mountRepositoryPicker(root, {
        managementFetch: managementTransport(screen.operator), deploymentId,
        onComplete: repositories => open({ view: "workspace", repositories, operator: screen.operator }),
        onAddConnection: () => open({ view: "connection", operator: screen.operator, canGoBack: true }),
      });
      break;
    case "workspace": {
      const setup = screen.repositories.length ? undefined : () => open({ view: "operator" });
      const workspace = new Workspace(root, screen.repositories, screen.operator, setup);
      if (screen.operator) workspace.setup(true);
      else workspace.signIn();
      leave = () => workspace.dispose();
      break;
    }
  }
  return () => {
    root.remove();
    leave?.();
  };
}
