import { loadRepositorySelection, mountRepositoryPicker } from "../../connection/src/repository-picker.js";
import { mountConnectionSetup } from "../../connection/src/setup.js";
import { chatNavigation } from "./chat-navigation.js";
import { listConnections, managementTransport } from "./management.js";
import { Workspace } from "./workspace.js";
import { mountSignIn } from "./sign-in.js";

const root = document.querySelector<HTMLElement>("#app")!;
const deploymentId = "sinterguild";
const selection = loadRepositorySelection(deploymentId);
if (selection.length || chatNavigation.current()) {
  const repositorySetup = selection.length ? undefined : openSetup;
  new Workspace(root, selection, undefined, repositorySetup).signIn();
} else openSetup();

function openSetup(): void {
  mountSignIn(root, {
    label: "Management operator token",
    action: "Begin setup",
    alternates: [{ label: "Sign in to chat", open: () => new Workspace(root, selection, undefined, openSetup).signIn() }],
    async open(token) {
      const managementFetch = managementTransport(token);
      const connections = await listConnections(managementFetch);
      if (!connections) return false;
      if (connections.length) openRepositories(managementFetch, token);
      else connectForge(managementFetch, token);
      return true;
    },
  });
}

function connectForge(managementFetch: typeof fetch, token: string, onBack?: () => void): void {
  mountConnectionSetup(root, { managementFetch, onConnected: () => openRepositories(managementFetch, token), onBack });
}

function openRepositories(managementFetch: typeof fetch, token: string): void {
  void mountRepositoryPicker(root, {
    managementFetch,
    deploymentId,
    onComplete: repositories => new Workspace(root, repositories, token).setup(true),
    onAddConnection: () => connectForge(managementFetch, token, () => openRepositories(managementFetch, token)),
  });
}
