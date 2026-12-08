import { loadRepositorySelection } from "../../connection/src/repository-picker.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { chatNavigation } from "./chat-navigation.js";

/** The storage namespace for this product's saved repository identities. */
export const deploymentId = "sinterguild";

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
