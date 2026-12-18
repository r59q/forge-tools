import { Alert, Button, Dialog, StatusBadge } from "@r59q/sinterguild-ui/source";
import { useEffect, useState } from "react";
import { authErrorMessage, listMyIdentities, logoutSession, startProviderLogin, unlinkMyIdentity } from "./auth-api.js";
import type { LinkedIdentity } from "./auth-api.js";
import { canAccessAdmin, unlinkedProviders, userDisplayLabel } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";

/** Navigation targets exposed by the authenticated session bar. */
export type SessionSection = "chats" | "repositories" | "client-setup" | "users";

interface SessionBarProps {
  session: AuthSession;
  activeSection: SessionSection;
  onNavigate: (section: SessionSection) => void;
  onSignedOut: () => void;
}

/** Render the signed-in user identity, role-aware navigation, account linking dialog, and sign-out action. */
export function SessionBar({ session, activeSection, onNavigate, onSignedOut }: SessionBarProps) {
  const [signingOut, setSigningOut] = useState(false);
  const [error, setError] = useState("");
  const admin = canAccessAdmin(session);
  const label = userDisplayLabel(session.user);

  async function signOut() {
    if (signingOut) return;
    setSigningOut(true);
    setError("");
    try {
      await logoutSession();
      onSignedOut();
    } catch (failure) {
      setSigningOut(false);
      setError(authErrorMessage(failure));
    }
  }

  return (
    <header className="session-bar">
      <div className="session-bar-inner">
        <div className="session-identity">
          <strong>{label}</strong>
          <StatusBadge tone={admin ? "success" : "neutral"}>{admin ? "Admin" : "Member"}</StatusBadge>
        </div>
        <nav className="setup-actions" aria-label="SinterGuild navigation">
          {admin && (
            <>
              <NavButton label="Chats" active={activeSection === "chats"} onClick={() => onNavigate("chats")} />
              <NavButton
                label="Repositories"
                active={activeSection === "repositories"}
                onClick={() => onNavigate("repositories")}
              />
              <NavButton
                label="Set up agent clients"
                active={activeSection === "client-setup"}
                onClick={() => onNavigate("client-setup")}
              />
              <NavButton label="Users & access" active={activeSection === "users"} onClick={() => onNavigate("users")} />
            </>
          )}
          <AccountDialog session={session} />
          <Button variant="secondary" pending={signingOut} pendingLabel="Signing out…" onClick={() => void signOut()}>
            Sign out
          </Button>
        </nav>
      </div>
      {error && <Alert tone="error" title={error} />}
    </header>
  );
}

function NavButton({ label, active, onClick }: { label: string; active: boolean; onClick: () => void }) {
  return (
    <Button variant={active ? "primary" : "secondary"} aria-current={active ? "page" : undefined} onClick={onClick}>
      {label}
    </Button>
  );
}

function AccountDialog({ session }: { session: AuthSession }) {
  const [open, setOpen] = useState(false);
  const [identities, setIdentities] = useState<LinkedIdentity[]>([]);
  const [loading, setLoading] = useState(false);
  const [working, setWorking] = useState<string>();
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void listMyIdentities(controller.signal).then(list => {
      if (!controller.signal.aborted) {
        setIdentities(list);
        setLoading(false);
      }
    }).catch(failure => {
      if (!controller.signal.aborted) {
        setLoading(false);
        setError(authErrorMessage(failure));
      }
    });
    return () => controller.abort();
  }, [open]);

  async function linkProvider(providerId: string) {
    if (working) return;
    setWorking(providerId);
    setError("");
    try {
      const authUrl = await startProviderLogin(providerId, { link: true, redirectTo: "/" });
      window.location.assign(authUrl);
    } catch (failure) {
      setWorking(undefined);
      setError(authErrorMessage(failure));
    }
  }

  async function unlink(identity: LinkedIdentity) {
    if (working) return;
    setWorking(identity.id);
    setError("");
    setNotice("");
    try {
      await unlinkMyIdentity(identity.providerId, identity.subject);
      setIdentities(await listMyIdentities());
      setNotice("Sign-in provider unlinked.");
    } catch (failure) {
      setError(authErrorMessage(failure));
    } finally {
      setWorking(undefined);
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      trigger={<Button variant="secondary">Account</Button>}
      title="Account"
      description={`${userDisplayLabel(session.user)} · ${session.user.role === "admin" ? "Administrator" : "Member"}`}
    >
      <AccountDetails
        session={session}
        identities={identities}
        loading={loading}
        working={working}
        error={error}
        notice={notice}
        onLink={providerId => void linkProvider(providerId)}
        onUnlink={identity => void unlink(identity)}
      />
    </Dialog>
  );
}

interface AccountDetailsProps {
  session: AuthSession;
  identities: readonly LinkedIdentity[];
  loading: boolean;
  working?: string;
  error: string;
  notice: string;
  onLink: (providerId: string) => void;
  onUnlink: (identity: LinkedIdentity) => void;
}

function AccountDetails({ session, identities, loading, working, error, notice, onLink, onUnlink }: AccountDetailsProps) {
  const providerNames = new Map(session.providers.map(provider => [provider.id, provider.displayName]));
  const linkable = unlinkedProviders(session.providers, identities);
  return (
    <div className="setup-fields">
      <p className="setup-hint">User ID: {session.user.id}</p>
      {session.user.email && <p className="setup-hint">Email: {session.user.email}</p>}
      {loading && <Alert tone="pending" title="Loading linked providers…" />}
      {notice && <Alert tone="success" title={notice} />}
      {error && <Alert tone="error" title={error} />}
      <div className="setup-fields">
        <strong>Linked sign-in providers</strong>
        {identities.map(identity => (
          <div key={identity.id} className="account-identity-row">
            <span>
              <strong>{providerNames.get(identity.providerId) ?? identity.providerId}</strong>
              <small>{identity.login || identity.email || identity.subject}</small>
            </span>
            {identities.length > 1 && (
              <Button variant="secondary" disabled={Boolean(working)} onClick={() => onUnlink(identity)}>
                Unlink
              </Button>
            )}
          </div>
        ))}
      </div>
      {linkable.length > 0 && (
        <div className="setup-fields">
          <strong>Link another provider</strong>
          <div className="setup-actions">
            {linkable.map(provider => (
              <Button
                key={provider.id}
                variant="secondary"
                pending={working === provider.id}
                pendingLabel="Redirecting…"
                disabled={Boolean(working && working !== provider.id)}
                onClick={() => onLink(provider.id)}
              >
                Link {provider.displayName}
              </Button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
