import {
  addAllowlistEntry,
  createInvite,
  listAllowlist,
  listInvites,
  listUserAuthMethods,
  listUserSessions,
  listUsers,
  removeAllowlistEntry,
  revokeInvite,
  revokeSession,
  revokeUserSessions,
  setUserEnabled,
  updateUserRole,
} from "./auth-admin-api.js";
import type {
  AddAllowlistRequest,
  AllowlistEntry,
  CreatedInvite,
  CreateInviteRequest,
  UserInvite,
  UserSession,
} from "./auth-admin-api.js";
import { authErrorMessage } from "./auth-api.js";
import type { AuthUser, LinkedIdentity, UserRole } from "./auth-api.js";

/** Snapshot rendered by the admin Users & access view. */
export interface UsersAdminState {
  users: AuthUser[];
  identities: Record<string, LinkedIdentity[]>;
  localPasswords: Record<string, boolean>;
  sessions: Record<string, UserSession[]>;
  invites: UserInvite[];
  allowlist: AllowlistEntry[];
  createdInvite?: CreatedInvite;
  loading: boolean;
  working?: string;
  error?: string;
  notice?: string;
}

/** Own data loading and mutations for the admin Users & access screen. */
export class UsersAdminSession {
  private readonly scope = new AbortController();
  private state: UsersAdminState = {
    users: [],
    identities: {},
    localPasswords: {},
    sessions: {},
    invites: [],
    allowlist: [],
    loading: true,
  };

  constructor(private readonly publish: (state: UsersAdminState) => void) {}

  /** Abort in-flight admin requests and clear one-time invite tokens from memory. */
  dispose(): void {
    this.scope.abort();
    this.state = { ...this.state, createdInvite: undefined };
  }

  /** Clear the displayed one-time invite token from memory. */
  clearCreatedInvite(): void {
    this.update({ createdInvite: undefined });
  }

  /** Load users, linked identities, active sessions, invites, and allowlist entries. */
  async refresh(): Promise<void> {
    if (this.scope.signal.aborted) return;
    this.update({ loading: true, error: undefined });
    try {
      await this.loadAll();
    } catch (error) {
      if (!this.scope.signal.aborted) {
        this.update({ loading: false, error: authErrorMessage(error) });
      }
    }
  }

  /** Update a user's role and reload the user directory. */
  async changeRole(userId: string, role: UserRole): Promise<void> {
    await this.mutate("Updating user role…", async signal => {
      await updateUserRole(userId, role, signal);
      await this.loadAll();
      this.update({ notice: `Updated role to ${role}.` });
    });
  }

  /** Enable or disable a user account and reload the directory. */
  async toggleUserStatus(userId: string, enabled: boolean): Promise<void> {
    await this.mutate(enabled ? "Enabling user…" : "Disabling user…", async signal => {
      await setUserEnabled(userId, enabled, signal);
      await this.loadAll();
      this.update({ notice: enabled ? "User account enabled." : "User account disabled and sessions revoked." });
    });
  }

  /** Revoke all active sessions for a user and reload session counts. */
  async revokeAllSessions(userId: string): Promise<void> {
    await this.mutate("Revoking user sessions…", async signal => {
      const count = await revokeUserSessions(userId, signal);
      await this.loadAll();
      this.update({ notice: count === 1 ? "Revoked 1 active session." : `Revoked ${count} active sessions.` });
    });
  }

  /** Revoke a single active session by ID. */
  async revokeOneSession(sessionId: string): Promise<void> {
    await this.mutate("Revoking session…", async signal => {
      await revokeSession(sessionId, signal);
      await this.loadAll();
      this.update({ notice: "Session revoked." });
    });
  }

  /** Create a single-use invite and retain its token in memory until dismissed or exit. */
  async createInvite(input: CreateInviteRequest): Promise<boolean> {
    return this.mutate("Creating invite…", async signal => {
      const created = await createInvite(input, signal);
      await this.loadAll();
      this.update({ createdInvite: created, notice: "Invite created. Copy the code now; it is shown only once." });
    });
  }

  /** Revoke an unused invite. */
  async revokeInvite(inviteId: string): Promise<void> {
    await this.mutate("Revoking invite…", async signal => {
      await revokeInvite(inviteId, signal);
      const clearCreated = this.state.createdInvite?.invite.id === inviteId;
      await this.loadAll();
      this.update({
        ...(clearCreated ? { createdInvite: undefined } : {}),
        notice: "Invite revoked.",
      });
    });
  }

  /** Add a pre-approved external identity to the allowlist. */
  async addAllowlist(input: AddAllowlistRequest): Promise<boolean> {
    return this.mutate("Adding allowlist entry…", async signal => {
      await addAllowlistEntry(input, signal);
      await this.loadAll();
      this.update({ notice: "Allowlist entry added." });
    });
  }

  /** Remove an entry from the allowlist. */
  async removeAllowlist(entryId: string): Promise<void> {
    await this.mutate("Removing allowlist entry…", async signal => {
      await removeAllowlistEntry(entryId, signal);
      await this.loadAll();
      this.update({ notice: "Allowlist entry removed." });
    });
  }

  private async loadAll(): Promise<void> {
    const signal = this.scope.signal;
    const [users, invites, allowlist] = await Promise.all([
      listUsers(signal),
      listInvites(signal),
      listAllowlist(signal),
    ]);
    const details = await Promise.all(users.map(async user => {
      const [methods, userSessions] = await Promise.all([
        listUserAuthMethods(user.id, signal).catch(() => ({ identities: [] as LinkedIdentity[], hasLocalPassword: false })),
        listUserSessions(user.id, signal).catch(() => [] as UserSession[]),
      ]);
      return [user.id, methods, userSessions] as const;
    }));
    if (signal.aborted) return;
    const identities: Record<string, LinkedIdentity[]> = {};
    const localPasswords: Record<string, boolean> = {};
    const sessions: Record<string, UserSession[]> = {};
    for (const [id, methods, userSessions] of details) {
      identities[id] = methods.identities;
      localPasswords[id] = methods.hasLocalPassword;
      sessions[id] = userSessions;
    }
    this.update({ users, identities, localPasswords, sessions, invites, allowlist, loading: false });
  }

  private async mutate(working: string, run: (signal: AbortSignal) => Promise<void>): Promise<boolean> {
    if (this.state.working || this.scope.signal.aborted) return false;
    this.update({ working, error: undefined, notice: undefined });
    try {
      await run(this.scope.signal);
      return !this.scope.signal.aborted;
    } catch (error) {
      if (!this.scope.signal.aborted) this.update({ error: authErrorMessage(error) });
      return false;
    } finally {
      if (!this.scope.signal.aborted) this.update({ working: undefined });
    }
  }

  private update(patch: Partial<UsersAdminState>): void {
    if (this.scope.signal.aborted) return;
    this.state = { ...this.state, ...patch };
    this.publish(this.state);
  }
}
