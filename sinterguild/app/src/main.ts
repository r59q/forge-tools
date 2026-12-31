import { loadRepositorySelection } from "../../connection/src/repository-picker.js";
import { fetchAuthStatus } from "./auth-api.js";
import type { AuthProvider } from "./auth-api.js";
import { extractAuthErrorCode, resolveStartupRoute } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { chatNavigation } from "./chat-navigation.js";
import { isMachineReady, MachineAPI } from "./machine-api.js";
import { listConnections, managementTransport } from "./management.js";
import { SetupError } from "./setup-api.js";
import type { SettingsSection } from "./settings-state.js";
import { initialWizardStep } from "./setup-wizard-state.js";
import type { WizardStep } from "./setup-wizard-state.js";

/** The storage namespace for this product's local browser state. */
export const deploymentId = "sinterguild";

/** Return the localStorage key marking completed legacy operator setup. */
export function setupCompleteKey(id = deploymentId): string {
  return `sinterguild.setup-complete:${id}`;
}

/** Report whether this browser has already completed legacy setup. */
export function hasCompletedSetup(id = deploymentId): boolean {
  try {
    if (localStorage.getItem(setupCompleteKey(id)) === "1") return true;
  } catch {
    return false;
  }
  return loadRepositorySelection(id).length > 0;
}

/** Remember that this browser has finished legacy operator setup. */
export function markSetupComplete(id = deploymentId): void {
  try {
    localStorage.setItem(setupCompleteKey(id), "1");
  } catch {
    // Unavailable storage falls back to operator entry on the next visit.
  }
}

/** Client-side handoffs between entry, auth, admin, and the unified workspace. */
export type Screen =
  | { view: "operator" }
  | {
    view: "bootstrap";
    providers: readonly AuthProvider[];
    bootstrapCodeRequired: boolean;
    localAuthEnabled: boolean;
    initialError?: string;
  }
  | {
    view: "login";
    providers: readonly AuthProvider[];
    localAuthEnabled: boolean;
    initialError?: string;
  }
  | { view: "settings"; session: AuthSession; section?: SettingsSection }
  | {
    view: "workspace";
    operator?: string;
    session?: AuthSession;
    initial?: "chats" | "setup";
    setupStep?: WizardStep;
  };

/** Restore a returning workspace or bookmarked chat for legacy token-only mode. */
export function initialScreen(): Screen {
  if (hasCompletedSetup(deploymentId) || chatNavigation.current()) return { view: "workspace" };
  return { view: "operator" };
}

/** Query /api/auth/status on startup and resolve the initial screen for session or legacy mode. */
export async function loadInitialScreen(signal: AbortSignal): Promise<Screen> {
  const setupComplete = hasCompletedSetup(deploymentId);
  const authErrorCode = readAndCleanAuthError();
  const status = await fetchAuthStatus(signal);
  signal.throwIfAborted();
  const route = resolveStartupRoute(status, setupComplete, Boolean(chatNavigation.current()), authErrorCode);
  switch (route.kind) {
    case "legacy-operator":
      return { view: "operator" };
    case "legacy-workspace":
      return { view: "workspace" };
    case "bootstrap":
      return {
        view: "bootstrap",
        providers: route.providers,
        bootstrapCodeRequired: route.bootstrapCodeRequired,
        localAuthEnabled: route.localAuthEnabled,
        initialError: route.initialError,
      };
    case "login":
      return {
        view: "login",
        providers: route.providers,
        localAuthEnabled: route.localAuthEnabled,
        initialError: route.initialError,
      };
    case "authenticated":
      if (route.checkOnboarding) return adminOnboardingScreen(route.session, signal);
      return { view: "workspace", session: route.session, initial: "chats" };
  }
}

/** Authenticate the legacy operator bearer and open the setup wizard at the right step. */
export async function operatorSetupScreen(operator: string, signal: AbortSignal): Promise<Screen | undefined> {
  const connections = await listConnections(managementTransport(operator), signal);
  signal.throwIfAborted();
  if (!connections) return;
  if (connections.length) markSetupComplete(deploymentId);
  const hasReadyMachine = connections.length > 0 ? await hasAnyReadyMachine(operator, signal) : false;
  return {
    view: "workspace",
    operator,
    initial: "setup",
    setupStep: initialWizardStep(connections.length > 0, hasReadyMachine),
  };
}

/** Check whether a signed-in administrator still needs to connect their first forge or machine. */
export async function adminOnboardingScreen(session: AuthSession, signal: AbortSignal): Promise<Screen> {
  try {
    const connections = await listConnections(managementTransport(undefined, signal), signal);
    signal.throwIfAborted();
    if (connections && !connections.length) {
      return { view: "workspace", session, initial: "setup", setupStep: "forges" };
    }
    const readyMachine = await hasAnyReadyMachine(undefined, signal);
    if (!readyMachine) {
      return { view: "workspace", session, initial: "setup", setupStep: "machines" };
    }
    return { view: "workspace", session, initial: "chats" };
  } catch (error) {
    if (signal.aborted) throw error;
    return { view: "workspace", session, initial: "chats" };
  }
}

async function hasAnyReadyMachine(operator: string | undefined, signal: AbortSignal): Promise<boolean> {
  try {
    const listed = await new MachineAPI(operator, signal).list(signal);
    return listed.some(isMachineReady);
  } catch (error) {
    return error instanceof SetupError && error.status === 404;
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
