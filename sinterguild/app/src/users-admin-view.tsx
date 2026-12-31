import {
  Alert, Avatar, AvatarFallback, Button, Card, initialsFor, StatusBadge,
} from "@r59q/sinterguild-ui/source";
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
  embedded?: boolean;
}

/** Render administrator controls for users, roles, sessions, invites, and allowlist entries. */
export function UsersAdminView({ currentUserId, providers, onBack, embedded = false }: UsersAdminViewProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [adminSession, setAdminSession] = useState<UsersAdminSession>();
  const [state, setState] = useState<UsersAdminState>();

  useEffect(() => {
    const model = new UsersAdminSession(setState);
    setAdminSession(model);
    if (!embedded) heading.current?.focus();
    void model.refresh();
    return () => model.dispose();
  }, [embedded]);

  const busy = Boolean(state?.working || state?.loading);
  const body = (
    <>
      <header className="setup-card-header">
        <div>
          {embedded
            ? <h2 id="users-access-heading">Users &amp; access</h2>
            : <h1 className="sg-focus" ref={heading} tabIndex={-1}>Users &amp; access</h1>}
          <p className="setup-hint">Manage user roles, sessions, single-use invites, and pre-approved sign-in identities.</p>
        </div>
        <div className="setup-actions">
          {!embedded && <Button variant="secondary" onClick={onBack}>Back to chats</Button>}
          <Button variant="secondary" disabled={busy} onClick={() => void adminSession?.refresh()}>Refresh</Button>
        </div>
      </header>
      <AdminFeedback state={state} />
      {adminSession && state && !state.loading && (
        <div className="setup-fields">
          <UsersSection
            users={state.users}
            identities={state.identities}
            localPasswords={state.localPasswords}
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
    </>
  );
  if (embedded) {
    return <section className="setup-step-section" aria-labelledby="users-access-heading">{body}</section>;
  }
  return <main className="client-setup-screen">{body}</main>;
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
  localPasswords: Record<string, boolean>;
  sessions: Record<string, UserSession[]>;
  providers: readonly AuthProvider[];
  currentUserId: string;
  busy: boolean;
  session: UsersAdminSession;
}

function UsersSection({ users, identities, localPasswords, sessions, providers, currentUserId, busy, session }: UsersSectionProps) {
  return (
    <Card role="region" aria-labelledby="users-heading">
      <h2 id="users-heading" className="text-lg font-semibold tracking-tight">Users</h2>
      {!users.length && <Alert title="No users found." />}
      {users.map(user => (
        <UserRow
          key={user.id}
          user={user}
          identities={identities[user.id]}
          hasLocalPassword={Boolean(localPasswords[user.id])}
          activeSessions={(sessions[user.id] ?? []).filter(item => !item.revokedAt)}
          providers={providers}
          isCurrent={user.id === currentUserId}
          lastAdmin={isLastActiveAdmin(users, user.id)}
          busy={busy}
          session={session}
        />
      ))}
    </Card>
  );
}

interface UserRowProps {
  user: AuthUser;
  identities?: readonly LinkedIdentity[];
  hasLocalPassword: boolean;
  activeSessions: readonly UserSession[];
  providers: readonly AuthProvider[];
  isCurrent: boolean;
  lastAdmin: boolean;
  busy: boolean;
  session: UsersAdminSession;
}

function UserRow({
  user,
  identities,
  hasLocalPassword,
  activeSessions,
  providers,
  isCurrent,
  lastAdmin,
  busy,
  session,
}: UserRowProps) {
  const label = userDisplayLabel(user);
  const nextRole = user.role === "admin" ? "member" : "admin";
  const blockDemoteOrDisable = lastAdmin && user.role === "admin";
  return (
    <article className="admin-item-row" aria-label={label}>
      <div className="setup-card-header">
        <div className="flex min-w-0 items-center gap-2.5">
          <Avatar className="h-8 w-8">
            <AvatarFallback>{initialsFor(label)}</AvatarFallback>
          </Avatar>
          <h3>{label}{isCurrent ? " (You)" : ""}</h3>
        </div>
        <div className="setup-actions">
          <StatusBadge tone={user.role === "admin" ? "success" : "neutral"}>{user.role}</StatusBadge>
          <StatusBadge tone={user.status === "active" ? "success" : "error"}>{user.status}</StatusBadge>
        </div>
      </div>
      <p className="setup-hint">
        Sign-in: {formatProviderLabels(identities, providers, hasLocalPassword)} · Active sessions: {activeSessions.length}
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
