import {
  assertEntityId,
  assertProviderId,
  authFetch,
  isUserRole,
  optionalString,
  parseIdentity,
  parseUser,
  stringField,
} from "./auth-api.js";
import type { AuthUser, LinkedIdentity, UserAuthMethods, UserRole } from "./auth-api.js";

/** Browser session metadata returned by admin session endpoints. */
export interface UserSession {
  id: string;
  userId: string;
  createdAt: string;
  expiresAt: string;
  revokedAt?: string;
}

/** Single-use role-scoped user invite metadata. */
export interface UserInvite {
  id: string;
  role: UserRole;
  note: string;
  createdBy: string;
  createdAt: string;
  expiresAt: string;
  usedAt?: string;
  usedByUserId?: string;
  revokedAt?: string;
}

/** Result of creating a new single-use invite, including its one-time code. */
export interface CreatedInvite {
  invite: UserInvite;
  token: string;
}

/** Pre-approved external identity entry on the allowlist. */
export interface AllowlistEntry {
  id: string;
  providerId: string;
  subject: string;
  issuer: string;
  role: UserRole;
  note: string;
  createdBy: string;
  createdAt: string;
}

/** Input for creating a single-use invite. */
export interface CreateInviteRequest {
  role: UserRole;
  ttlSeconds?: number;
  note?: string;
}

/** Input for adding an allowlist entry. */
export interface AddAllowlistRequest {
  providerId: string;
  subject: string;
  issuer?: string;
  role: UserRole;
  note?: string;
}

/** List all user accounts for an authenticated admin. */
export async function listUsers(signal?: AbortSignal): Promise<AuthUser[]> {
  const response = await authFetch("/api/auth/admin/users", { method: "GET", signal });
  const data = await response.json() as { users?: unknown };
  if (!Array.isArray(data?.users)) throw new Error("Invalid user listing");
  return data.users.map(parseUser);
}

/** Change a user's role while respecting last-admin protection. */
export async function updateUserRole(userId: string, role: UserRole, signal?: AbortSignal): Promise<AuthUser> {
  const id = assertEntityId(userId, "user ID");
  const response = await authFetch(`/api/auth/admin/users/${id}/role`, { method: "PATCH", body: { role }, signal });
  const data = await response.json() as { user?: unknown };
  return parseUser(data?.user);
}

/** Enable or disable a user account. Disabling also revokes active sessions. */
export async function setUserEnabled(userId: string, enabled: boolean, signal?: AbortSignal): Promise<AuthUser> {
  const id = assertEntityId(userId, "user ID");
  const action = enabled ? "enable" : "disable";
  const response = await authFetch(`/api/auth/admin/users/${id}/${action}`, { method: "POST", signal });
  const data = await response.json() as { user?: unknown };
  return parseUser(data?.user);
}

/** List active sessions for a user. */
export async function listUserSessions(userId: string, signal?: AbortSignal): Promise<UserSession[]> {
  const id = assertEntityId(userId, "user ID");
  const response = await authFetch(`/api/auth/admin/users/${id}/sessions`, { method: "GET", signal });
  const data = await response.json() as { sessions?: unknown };
  if (!Array.isArray(data?.sessions)) throw new Error("Invalid session listing");
  return data.sessions.map(parseSession);
}

/** Revoke all active sessions for a user and return the revoked count. */
export async function revokeUserSessions(userId: string, signal?: AbortSignal): Promise<number> {
  const id = assertEntityId(userId, "user ID");
  const response = await authFetch(`/api/auth/admin/users/${id}/sessions/revoke`, { method: "POST", signal });
  const data = await response.json() as { revokedCount?: unknown };
  return typeof data?.revokedCount === "number" ? data.revokedCount : 0;
}

/** Revoke a single session by ID. */
export async function revokeSession(sessionId: string, signal?: AbortSignal): Promise<void> {
  const id = assertEntityId(sessionId, "session ID");
  const response = await authFetch(`/api/auth/admin/sessions/${id}`, { method: "DELETE", signal });
  await response.body?.cancel();
}

/** List external identities linked to a specific user. */
export async function listUserIdentities(userId: string, signal?: AbortSignal): Promise<LinkedIdentity[]> {
  const methods = await listUserAuthMethods(userId, signal);
  return methods.identities;
}

/** List external identities and local password availability for a specific user. */
export async function listUserAuthMethods(userId: string, signal?: AbortSignal): Promise<UserAuthMethods> {
  const id = assertEntityId(userId, "user ID");
  const response = await authFetch(`/api/auth/admin/users/${id}/identities`, { method: "GET", signal });
  const data = await response.json() as { identities?: unknown; hasLocalPassword?: unknown };
  if (!Array.isArray(data?.identities)) throw new Error("Invalid identity listing");
  return {
    identities: data.identities.map(parseIdentity),
    hasLocalPassword: data.hasLocalPassword === true,
  };
}

/** List all user invites. */
export async function listInvites(signal?: AbortSignal): Promise<UserInvite[]> {
  const response = await authFetch("/api/auth/admin/invites", { method: "GET", signal });
  const data = await response.json() as { invites?: unknown };
  if (!Array.isArray(data?.invites)) throw new Error("Invalid invite listing");
  return data.invites.map(parseInvite);
}

/** Create a single-use, role-scoped invite and return its metadata and one-time token. */
export async function createInvite(input: CreateInviteRequest, signal?: AbortSignal): Promise<CreatedInvite> {
  const body: Record<string, unknown> = { role: input.role };
  if (input.ttlSeconds && input.ttlSeconds > 0) body.ttlSeconds = Math.floor(input.ttlSeconds);
  if (input.note?.trim()) body.note = input.note.trim();
  const response = await authFetch("/api/auth/admin/invites", { method: "POST", body, signal });
  const data = await response.json() as { invite?: unknown; token?: unknown };
  if (typeof data?.token !== "string" || !data.token.trim()) throw new Error("Invalid invite creation response");
  return { invite: parseInvite(data.invite), token: data.token };
}

/** Revoke an unused invite. */
export async function revokeInvite(inviteId: string, signal?: AbortSignal): Promise<void> {
  const id = assertEntityId(inviteId, "invite ID");
  const response = await authFetch(`/api/auth/admin/invites/${id}`, { method: "DELETE", signal });
  await response.body?.cancel();
}

/** List all allowlist entries. */
export async function listAllowlist(signal?: AbortSignal): Promise<AllowlistEntry[]> {
  const response = await authFetch("/api/auth/admin/allowlist", { method: "GET", signal });
  const data = await response.json() as { entries?: unknown };
  if (!Array.isArray(data?.entries)) throw new Error("Invalid allowlist listing");
  return data.entries.map(parseAllowlistEntry);
}

/** Add an immutable provider/subject entry to the allowlist. */
export async function addAllowlistEntry(input: AddAllowlistRequest, signal?: AbortSignal): Promise<AllowlistEntry> {
  assertProviderId(input.providerId);
  const body: Record<string, unknown> = {
    providerId: input.providerId,
    subject: input.subject.trim(),
    role: input.role,
  };
  if (input.issuer?.trim()) body.issuer = input.issuer.trim();
  if (input.note?.trim()) body.note = input.note.trim();
  const response = await authFetch("/api/auth/admin/allowlist", { method: "POST", body, signal });
  const data = await response.json() as { entry?: unknown };
  return parseAllowlistEntry(data?.entry);
}

/** Remove an entry from the allowlist. */
export async function removeAllowlistEntry(entryId: string, signal?: AbortSignal): Promise<void> {
  const id = assertEntityId(entryId, "allowlist entry ID");
  const response = await authFetch(`/api/auth/admin/allowlist/${id}`, { method: "DELETE", signal });
  await response.body?.cancel();
}

function parseSession(value: unknown): UserSession {
  const data = (value ?? {}) as Record<string, unknown>;
  if (typeof data.id !== "string" || typeof data.userId !== "string") throw new Error("Invalid session record");
  return {
    id: data.id,
    userId: data.userId,
    createdAt: stringField(data.createdAt),
    expiresAt: stringField(data.expiresAt),
    revokedAt: optionalString(data.revokedAt),
  };
}

function parseInvite(value: unknown): UserInvite {
  const data = (value ?? {}) as Record<string, unknown>;
  if (typeof data.id !== "string" || !isUserRole(data.role)) throw new Error("Invalid invite record");
  return {
    id: data.id,
    role: data.role,
    note: stringField(data.note),
    createdBy: stringField(data.createdBy),
    createdAt: stringField(data.createdAt),
    expiresAt: stringField(data.expiresAt),
    usedAt: optionalString(data.usedAt),
    usedByUserId: optionalString(data.usedByUserId),
    revokedAt: optionalString(data.revokedAt),
  };
}

function parseAllowlistEntry(value: unknown): AllowlistEntry {
  const data = (value ?? {}) as Record<string, unknown>;
  if (
    typeof data.id !== "string" || typeof data.providerId !== "string"
    || typeof data.subject !== "string" || !isUserRole(data.role)
  ) {
    throw new Error("Invalid allowlist entry");
  }
  return {
    id: data.id,
    providerId: data.providerId,
    subject: data.subject,
    issuer: stringField(data.issuer),
    role: data.role,
    note: stringField(data.note),
    createdBy: stringField(data.createdBy),
    createdAt: stringField(data.createdAt),
  };
}
