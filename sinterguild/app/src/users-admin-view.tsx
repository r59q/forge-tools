import { Alert, Button, StatusBadge } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { AuthProvider, AuthUser, LinkedIdentity } from "./auth-api.js";
import type { UserSession } from "./auth-admin-api.js";
import { formatProviderLabels, isLastActiveAdmin, userDisplayLabel } from "./auth-state.js";
import { AllowlistPanel, InvitesPanel } from "./users-access-panels.js";
import { UsersAdminSession } from "./users-admin.js";
import type { UsersAdminState } from "./users-admin.js";

interface UsersAdminViewProps {
  currentUserId: string;
  providers: readonly AuthProvider[];
  onBack: () => void;
}

/** Render administrator controls for users, roles, sessions, invites, and allowlist entries. */
export function UsersAdminView({ currentUserId, providers, onBack }: UsersAdminViewProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [adminSession, setAdminSession] = useState<UsersAdminSession>();
  const [state, setState] = useState<UsersAdminState>();

  useEffect(() => {
    const model = new UsersAdminSession(setState);
    setAdminSession(model);
    heading.current?.focus();
    void model.refresh();
    return () => model.dispose();
  }, []);

  const busy = Boolean(state?.working || state?.loading);
  return (
    <main className="client-setup-screen">
      <header>
        <h1 className="sg-focus" ref={heading} tabIndex={-1}>Users &amp; access</h1>
        <p>Manage user roles, sessions, single-use invites, and pre-approved sign-in identities.</p>
      </header>
      <div className="setup-actions">
        <Button variant="secondary" onClick={onBack}>Back to chats</Button>
        <Button variant="secondary" disabled={busy} onClick={() => void adminSession?.refresh()}>Refresh</Button>
      </div>
      <AdminFeedback state={state} />
      {adminSession && state && !state.loading && (
        <div className="setup-fields">
          <UsersSection
            users={state.users}
            identities={state.identities}
            sessions={state.sessions}
            providers={providers}
            currentUserId={currentUserId}
            busy={busy}
            session={adminSession}
          />
          <div className="admin-panels">
            <InvitesPanel invites={state.invites} createdInvite={state.createdInvite} busy={busy} session={adminSession} />
            <AllowlistPanel entries={state.allowlist} providers={providers} busy={busy} session={adminSession} />
          </div>
        </div>
      )}
    </main>
  );
}

function AdminFeedback({ state }: { state?: UsersAdminState }) {
  return (
    <>
      {state?.loading && <Alert tone="pending" title="Loading users and access controls…" />}
      {state?.working && <Alert tone="pending" title={state.working} />}
      {!state?.working && state?.notice && <Alert tone="success" title={state.notice} />}
      {state?.error && <Alert tone="error" title={state.error} />}
    </>
  );
}

interface UsersSectionProps {
  users: readonly AuthUser[];
  identities: Record<string, LinkedIdentity[]>;
  sessions: Record<string, UserSession[]>;
  providers: readonly AuthProvider[];
  currentUserId: string;
  busy: boolean;
  session: UsersAdminSession;
}

function UsersSection({ users, identities, sessions, providers, currentUserId, busy, session }: UsersSectionProps) {
  return (
    <section className="client-card" aria-labelledby="users-heading">
      <h2 id="users-heading">Users</h2>
      {!users.length && <Alert title="No users found." />}
      {users.map(user => (
        <UserRow
          key={user.id}
          user={user}
          identities={identities[user.id]}
          activeSessions={(sessions[user.id] ?? []).filter(item => !item.revokedAt)}
          providers={providers}
          isCurrent={user.id === currentUserId}
          lastAdmin={isLastActiveAdmin(users, user.id)}
          busy={busy}
          session={session}
        />
      ))}
    </section>
  );
}

interface UserRowProps {
  user: AuthUser;
  identities?: readonly LinkedIdentity[];
  activeSessions: readonly UserSession[];
  providers: readonly AuthProvider[];
  isCurrent: boolean;
  lastAdmin: boolean;
  busy: boolean;
  session: UsersAdminSession;
}

function UserRow({ user, identities, activeSessions, providers, isCurrent, lastAdmin, busy, session }: UserRowProps) {
  const label = userDisplayLabel(user);
  const nextRole = user.role === "admin" ? "member" : "admin";
  const blockDemoteOrDisable = lastAdmin && user.role === "admin";
  return (
    <article className="admin-item-row" aria-label={label}>
      <div className="setup-card-header">
        <h3>{label}{isCurrent ? " (You)" : ""}</h3>
        <div className="setup-actions">
          <StatusBadge tone={user.role === "admin" ? "success" : "neutral"}>{user.role}</StatusBadge>
          <StatusBadge tone={user.status === "active" ? "success" : "error"}>{user.status}</StatusBadge>
        </div>
      </div>
      <p className="setup-hint">
        Providers: {formatProviderLabels(identities, providers)} · Active sessions: {activeSessions.length}
      </p>
      {blockDemoteOrDisable && (
        <p className="setup-hint">Last active admin cannot be demoted or disabled.</p>
      )}
      <div className="setup-actions">
        <Button
          variant="secondary"
          disabled={busy || (nextRole === "member" && blockDemoteOrDisable)}
          onClick={() => void session.changeRole(user.id, nextRole)}
        >
          {nextRole === "admin" ? "Make admin" : "Make member"}
        </Button>
        <Button
          variant="secondary"
          disabled={busy || (user.status === "active" && blockDemoteOrDisable)}
          onClick={() => void session.toggleUserStatus(user.id, user.status !== "active")}
        >
          {user.status === "active" ? "Disable user" : "Enable user"}
        </Button>
        <Button
          variant="secondary"
          disabled={busy || activeSessions.length === 0}
          onClick={() => void session.revokeAllSessions(user.id)}
        >
          Revoke sessions
        </Button>
      </div>
    </article>
  );
}
