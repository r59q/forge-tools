import {
  Alert, Avatar, AvatarFallback, Button, Card, CardAction, CardContent, CardDescription,
  CardHeader, CardTitle, initialsFor, Separator, StatusBadge,
} from "@r59q/sinterguild-ui/source";
import { useEffect, useState } from "react";
import { authErrorMessage, listMyAuthMethods, startProviderLogin, unlinkMyIdentity } from "./auth-api.js";
import type { LinkedIdentity } from "./auth-api.js";
import { canAccessAdmin, unlinkedProviders, userDisplayLabel } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";

function useAccountMethods(userId: string) {
  const [identities, setIdentities] = useState<LinkedIdentity[]>([]);
  const [hasLocalPassword, setHasLocalPassword] = useState(false);
  const [loading, setLoading] = useState(true);
  const [working, setWorking] = useState<string>();
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void listMyAuthMethods(controller.signal).then(methods => {
      if (!controller.signal.aborted) {
        setIdentities(methods.identities);
        setHasLocalPassword(methods.hasLocalPassword);
        setLoading(false);
      }
    }).catch(failure => {
      if (!controller.signal.aborted) {
        setLoading(false);
        setError(authErrorMessage(failure));
      }
    });
    return () => controller.abort();
  }, [userId]);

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
      const refreshed = await listMyAuthMethods();
      setIdentities(refreshed.identities);
      setHasLocalPassword(refreshed.hasLocalPassword);
      setNotice("Sign-in provider unlinked.");
    } catch (failure) {
      setError(authErrorMessage(failure));
    } finally {
      setWorking(undefined);
    }
  }

  return { identities, hasLocalPassword, loading, working, error, notice, linkProvider, unlink };
}

/** Render the signed-in user's profile and linked sign-in methods inside Settings. */
export function AccountSettingsSection({ session }: { session: AuthSession }) {
  const methods = useAccountMethods(session.user.id);
  const admin = canAccessAdmin(session);
  const label = userDisplayLabel(session.user);
  const providerNames = new Map(session.providers.map(provider => [provider.id, provider.displayName]));
  const linkable = unlinkedProviders(session.providers, methods.identities);
  const canUnlinkExternal = methods.identities.length + (methods.hasLocalPassword ? 1 : 0) > 1;

  return (
    <section className="setup-step-section" aria-labelledby="account-settings-heading">
      <header>
        <h2 id="account-settings-heading">Account</h2>
        <p className="setup-hint">Review your SinterGuild profile and manage your sign-in methods.</p>
      </header>
      {methods.loading && <Alert tone="pending" title="Loading linked providers…" />}
      {methods.notice && <Alert tone="success" title={methods.notice} />}
      {methods.error && <Alert tone="error" title={methods.error} />}
      <Card aria-labelledby="profile-heading">
        <CardHeader>
          <div className="flex min-w-0 items-center gap-3">
            <Avatar className="h-10 w-10">
              <AvatarFallback>{initialsFor(label)}</AvatarFallback>
            </Avatar>
            <div className="grid min-w-0 gap-0.5">
              <CardTitle id="profile-heading">{label}</CardTitle>
              <CardDescription>User ID: {session.user.id}</CardDescription>
            </div>
          </div>
          <CardAction>
            <StatusBadge tone={admin ? "success" : "neutral"}>{admin ? "Administrator" : "Member"}</StatusBadge>
          </CardAction>
        </CardHeader>
        {session.user.email && <p className="setup-hint">Email: {session.user.email}</p>}
      </Card>
      <SignInMethodsCard
        session={session}
        identities={methods.identities}
        hasLocalPassword={methods.hasLocalPassword}
        providerNames={providerNames}
        linkable={linkable}
        canUnlinkExternal={canUnlinkExternal}
        working={methods.working}
        onLink={providerId => void methods.linkProvider(providerId)}
        onUnlink={identity => void methods.unlink(identity)}
      />
    </section>
  );
}

interface SignInMethodsCardProps {
  session: AuthSession;
  identities: readonly LinkedIdentity[];
  hasLocalPassword: boolean;
  providerNames: ReadonlyMap<string, string>;
  linkable: AuthSession["providers"];
  canUnlinkExternal: boolean;
  working?: string;
  onLink: (providerId: string) => void;
  onUnlink: (identity: LinkedIdentity) => void;
}

function SignInMethodsCard({
  session, identities, hasLocalPassword, providerNames, linkable, canUnlinkExternal, working, onLink, onUnlink,
}: SignInMethodsCardProps) {
  return (
    <Card aria-labelledby="signin-methods-heading">
      <CardHeader>
        <CardTitle id="signin-methods-heading">Sign-in methods</CardTitle>
      </CardHeader>
      <CardContent>
        {hasLocalPassword && (
          <div className="account-identity-row">
            <span>
              <strong>Local password</strong>
              <small>{session.user.login || session.user.id}</small>
            </span>
          </div>
        )}
        {identities.map(identity => (
          <div key={identity.id} className="account-identity-row">
            <div className="setup-card-header">
              <span>
                <strong>{providerNames.get(identity.providerId) ?? identity.providerId}</strong>
                <small>{identity.login || identity.email || identity.subject}</small>
              </span>
              {canUnlinkExternal && (
                <Button variant="secondary" disabled={Boolean(working)} onClick={() => onUnlink(identity)}>
                  Unlink
                </Button>
              )}
            </div>
          </div>
        ))}
        {linkable.length > 0 && (
          <>
            <Separator />
            <div className="setup-fields">
              <strong className="text-sm">Link another provider</strong>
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
          </>
        )}
      </CardContent>
    </Card>
  );
}
