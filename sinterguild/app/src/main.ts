import { loadRepositorySelection } from "../../connection/src/repository-picker.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { fetchAuthStatus } from "./auth-api.js";
import type { AuthProvider } from "./auth-api.js";
import { extractAuthErrorCode, resolveStartupRoute } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { chatNavigation } from "./chat-navigation.js";
import { listConnections, managementTransport } from "./management.js";

/** The storage namespace for this product's saved repository identities. */
export const deploymentId = "sinterguild";

/** Client-side handoffs between the SinterGuild entry, auth, setup, admin, and workspace views. */
export type Screen =
  | { view: "operator" }
  | { view: "bootstrap"; providers: readonly AuthProvider[]; initialError?: string }
  | { view: "login"; providers: readonly AuthProvider[]; initialError?: string }
  | { view: "connection"; operator?: string; session?: AuthSession; canGoBack: boolean }
  | { view: "repositories"; operator?: string; session?: AuthSession; connected?: boolean }
  | { view: "users"; session: AuthSession; repositories: readonly RepositoryIdentity[] }
  | {
    view: "workspace";
    repositories: readonly RepositoryIdentity[];
    operator?: string;
    session?: AuthSession;
    initial?: "chats" | "client-setup";
  };

/** Restore a repository selection or bookmarked chat for legacy token-only mode. */
export function initialScreen(): Screen {
  const repositories = loadRepositorySelection(deploymentId);
  if (repositories.length || chatNavigation.current()) return { view: "workspace", repositories };
  return { view: "operator" };
}

/** Query /api/auth/status on startup and resolve the initial screen for session or legacy mode. */
export async function loadInitialScreen(signal: AbortSignal): Promise<Screen> {
  const repositories = loadRepositorySelection(deploymentId);
  const authErrorCode = readAndCleanAuthError();
  const status = await fetchAuthStatus(signal);
  signal.throwIfAborted();
  const route = resolveStartupRoute(status, repositories, Boolean(chatNavigation.current()), authErrorCode);
  switch (route.kind) {
    case "legacy-operator":
      return { view: "operator" };
    case "legacy-workspace":
      return { view: "workspace", repositories: route.repositories };
    case "bootstrap":
      return { view: "bootstrap", providers: route.providers, initialError: route.initialError };
    case "login":
      return { view: "login", providers: route.providers, initialError: route.initialError };
    case "authenticated":
      if (route.needsOnboarding) return adminSetupScreen(route.session, signal, route.repositories);
      return { view: "workspace", repositories: route.repositories, session: route.session };
  }
}

/** Authenticate the legacy operator bearer and resume setup from saved forge connections. */
export async function operatorSetupScreen(operator: string, signal: AbortSignal): Promise<Screen | undefined> {
  const connections = await listConnections(managementTransport(operator), signal);
  signal.throwIfAborted();
  if (!connections) return;
  if (connections.length) return { view: "repositories", operator };
  return { view: "connection", operator, canGoBack: false };
}

/** Open forge connection or repository setup for a session-authenticated administrator. */
export async function adminSetupScreen(
  session: AuthSession,
  signal: AbortSignal,
  fallbackRepositories: readonly RepositoryIdentity[] = loadRepositorySelection(deploymentId),
): Promise<Screen> {
  try {
    const connections = await listConnections(managementTransport(undefined, signal), signal);
    signal.throwIfAborted();
    if (!connections) return { view: "workspace", repositories: fallbackRepositories, session };
    if (connections.length) return { view: "repositories", session };
    return { view: "connection", session, canGoBack: false };
  } catch (error) {
    if (signal.aborted) throw error;
    return { view: "workspace", repositories: fallbackRepositories, session };
  }
}

function readAndCleanAuthError(): string | undefined {
  if (typeof window === "undefined") return undefined;
  const code = extractAuthErrorCode(window.location.search);
  if (code) {
    window.history.replaceState(null, "", window.location.pathname + window.location.hash);
  }
  return code;
}
