import { loadRepositorySelection } from "../../connection/src/repository-picker.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { chatNavigation } from "./chat-navigation.js";
import { listConnections, managementTransport } from "./management.js";

/** The storage namespace for this product's saved repository identities. */
export const deploymentId = "sinterguild";

/** Client-side handoffs between the existing SinterGuild views. */
export type Screen =
  | { view: "operator" }
  | { view: "connection"; operator: string; canGoBack: boolean }
  | { view: "repositories"; operator: string; connected?: boolean }
  | { view: "workspace"; repositories: readonly RepositoryIdentity[]; operator?: string };

/** Restore a repository selection or bookmarked chat once the browser is ready. */
export function initialScreen(): Screen {
  const repositories = loadRepositorySelection(deploymentId);
  if (repositories.length || chatNavigation.current()) return { view: "workspace", repositories };
  return { view: "operator" };
}

/** Authenticate the operator and resume setup from the saved forge connections. */
export async function operatorSetupScreen(operator: string, signal: AbortSignal): Promise<Screen | undefined> {
  const connections = await listConnections(managementTransport(operator), signal);
  signal.throwIfAborted();
  if (!connections) return;
  if (connections.length) return { view: "repositories", operator };
  return { view: "connection", operator, canGoBack: false };
}
