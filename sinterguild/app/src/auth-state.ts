import { knownAuthErrorMessage } from "./auth-api.js";
import type { AuthProvider, AuthStatus, AuthUser, LinkedIdentity } from "./auth-api.js";
import type { UserInvite } from "./auth-admin-api.js";

/** Signed-in browser session context derived from /api/auth/status. */
export interface AuthSession {
  user: AuthUser;
  providers: readonly AuthProvider[];
  localAuthEnabled?: boolean;
}

/** Startup destination resolved from /api/auth/status and local setup state. */
export type StartupRoute =
  | { kind: "legacy-operator" }
  | { kind: "legacy-workspace" }
  | {
    kind: "bootstrap";
    providers: readonly AuthProvider[];
    bootstrapCodeRequired: boolean;
    localAuthEnabled: boolean;
    initialError?: string;
  }
  | {
    kind: "login";
    providers: readonly AuthProvider[];
    localAuthEnabled: boolean;
    initialError?: string;
  }
  | { kind: "authenticated"; session: AuthSession; checkOnboarding: boolean };

/** Resolve the initial application route from auth status and browser state. */
export function resolveStartupRoute(
  status: AuthStatus,
  setupComplete: boolean,
  hasChatFragment: boolean,
  authErrorCode?: string,
): StartupRoute {
  if (status.mode === "disabled") {
    if (setupComplete || hasChatFragment) return { kind: "legacy-workspace" };
    return { kind: "legacy-operator" };
  }
  if (status.authenticated && status.user) {
    const session: AuthSession = {
      user: status.user,
      providers: status.providers,
      localAuthEnabled: status.localAuthEnabled,
    };
    const checkOnboarding = isAdmin(status.user) && !hasChatFragment;
    return { kind: "authenticated", session, checkOnboarding };
  }
  const initialError = knownAuthErrorMessage(authErrorCode);
  if (status.bootstrapRequired) {
    return {
      kind: "bootstrap",
      providers: status.providers,
      bootstrapCodeRequired: status.bootstrapCodeRequired,
      localAuthEnabled: status.localAuthEnabled,
      initialError,
    };
  }
  return {
    kind: "login",
    providers: status.providers,
    localAuthEnabled: status.localAuthEnabled,
    initialError,
  };
}

/** Report whether a user holds active administrator permissions. */
export function isAdmin(user?: AuthUser): boolean {
  return user?.role === "admin" && user.status === "active";
}

/** Report whether the signed-in session may access admin-only views and controls. */
export function canAccessAdmin(session?: AuthSession): boolean {
  return isAdmin(session?.user);
}

/** Format a concise human-readable label for a signed-in or managed user. */
export function userDisplayLabel(user: Pick<AuthUser, "displayName" | "login" | "email" | "id">): string {
  return user.displayName.trim() || user.login.trim() || user.email.trim() || user.id;
}

/** Report whether demoting or disabling targetUserId would remove the last active admin. */
export function isLastActiveAdmin(users: readonly AuthUser[], targetUserId: string): boolean {
  const activeAdmins = users.filter(user => user.role === "admin" && user.status === "active");
  return activeAdmins.length === 1 && activeAdmins[0]?.id === targetUserId;
}

/** Classify a single-use invite's current lifecycle state. */
export function inviteState(invite: UserInvite, nowMs = Date.now()): "active" | "used" | "revoked" | "expired" {
  if (invite.usedAt) return "used";
  if (invite.revokedAt) return "revoked";
  const expires = Date.parse(invite.expiresAt);
  if (Number.isFinite(expires) && expires <= nowMs) return "expired";
  return "active";
}

/** Return configured providers that are not yet linked to the user's identities. */
export function unlinkedProviders(
  providers: readonly AuthProvider[],
  identities: readonly LinkedIdentity[],
): AuthProvider[] {
  const linked = new Set(identities.map(identity => identity.providerId));
  return providers.filter(provider => !linked.has(provider.id));
}

/** Format sign-in method display labels for a user's linked identities and local password. */
export function formatProviderLabels(
  identities: readonly LinkedIdentity[] | undefined,
  providers: readonly AuthProvider[],
  hasLocalPassword = false,
): string {
  const names = new Map(providers.map(provider => [provider.id, provider.displayName]));
  const labels: string[] = [];
  if (hasLocalPassword) labels.push("Password");
  for (const identity of identities ?? []) {
    labels.push(names.get(identity.providerId) ?? identity.providerId);
  }
  if (!labels.length) return "None";
  return [...new Set(labels)].join(", ");
}

/** Extract an allowlisted auth error code from the query string without echoing unknown values. */
export function extractAuthErrorCode(search: string): string | undefined {
  if (!search) return undefined;
  const params = new URLSearchParams(search);
  const raw = params.get("authError") ?? params.get("error");
  if (!raw || !knownAuthErrorMessage(raw)) return undefined;
  return raw;
}
