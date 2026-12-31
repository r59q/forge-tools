import { Alert, Button, Card, LabeledSeparator, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent, RefObject } from "react";
import {
  authErrorMessage,
  loginLocal,
  registerLocalWithInvite,
  startProviderLogin,
} from "./auth-api.js";
import type { AuthProvider, AuthUser } from "./auth-api.js";
import { validateLocalAccount } from "./admin-bootstrap-view.js";

export { BootstrapView } from "./admin-bootstrap-view.js";
export type { BootstrapViewProps } from "./admin-bootstrap-view.js";

interface LoginViewProps {
  providers: readonly AuthProvider[];
  localAuthEnabled: boolean;
  initialError?: string;
  onAuthenticated: (user: AuthUser) => void;
}

/** Render local username/password sign-in, invite registration, and external OIDC/GitHub sign-in controls. */
export function AuthLoginView(props: LoginViewProps) {
  const { providers, localAuthEnabled } = props;
  const heading = useRef<HTMLHeadingElement>(null);
  const inviteField = useRef<HTMLInputElement>(null);
  const [showInvite, setShowInvite] = useState(false);
  const { pending, error, clearError, startProvider, submitLocalLogin, submitLocalInvite } = useLoginActions(
    props,
    inviteField,
    showInvite,
  );

  useEffect(() => {
    heading.current?.focus();
  }, []);

  return (
    <main className="access-stage">
      <Card className="access-card">
        <header className="grid gap-1.5">
          <h1 className="sg-focus text-2xl font-bold tracking-tight" ref={heading} tabIndex={-1}>Sign in to SinterGuild</h1>
          <p className="text-sm text-muted-foreground">{loginDescription(localAuthEnabled, providers.length > 0, showInvite)}</p>
        </header>
        {showInvite && (
          <TextField
            ref={inviteField}
            label="Invite code"
            type="password"
            hint="Single-use code from an administrator."
            readOnly={Boolean(pending)}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        )}
        {localAuthEnabled && !showInvite && (
          <LocalLoginForm pending={pending} onSubmit={(u, p) => void submitLocalLogin(u, p)} />
        )}
        {localAuthEnabled && showInvite && (
          <LocalRegisterForm pending={pending} onSubmit={(u, d, p, c) => void submitLocalInvite(u, d, p, c)} />
        )}
        {localAuthEnabled && providers.length > 0 && (
          <LabeledSeparator>Or continue with</LabeledSeparator>
        )}
        {providers.length > 0 && (
          <ProviderButtons
            providers={providers}
            pendingProvider={pending}
            labelPrefix="Sign in with"
            onSelect={providerId => void startProvider(providerId)}
          />
        )}
        {!localAuthEnabled && !providers.length && (
          <Alert tone="error" title="No identity providers are configured on this server." />
        )}
        <Button
          variant="secondary"
          disabled={Boolean(pending)}
          aria-expanded={showInvite}
          onClick={() => {
            setShowInvite(current => !current);
            clearError();
          }}
        >
          {showInvite ? "Hide invite code" : "Have an invite code?"}
        </Button>
        {error && <Alert tone="error" title={error} />}
      </Card>
    </main>
  );
}

function useLoginActions(
  { initialError, onAuthenticated }: LoginViewProps,
  inviteField: RefObject<HTMLInputElement | null>,
  showInvite: boolean,
) {
  const request = useRef<AbortController>(null);
  const [pending, setPending] = useState<string>();
  const [error, setError] = useState(initialError ?? "");

  useEffect(() => () => request.current?.abort(), []);

  function consumeInviteCode(): string | undefined {
    const code = inviteField.current?.value.trim() ?? "";
    if (inviteField.current) inviteField.current.value = "";
    if (showInvite && !code) {
      setError("Enter the invite code or close invite sign-in.");
      inviteField.current?.focus();
      return undefined;
    }
    return code;
  }

  async function runRequest(tag: string, action: (signal: AbortSignal) => Promise<void>) {
    const controller = new AbortController();
    request.current = controller;
    setPending(tag);
    setError("");
    try {
      await action(controller.signal);
    } catch (failure) {
      if (controller.signal.aborted) return;
      request.current = null;
      setPending(undefined);
      setError(authErrorMessage(failure));
    }
  }

  async function startProvider(providerId: string) {
    if (request.current) return;
    const inviteCode = consumeInviteCode();
    if (inviteCode === undefined) return;
    await runRequest(providerId, async signal => {
      const authUrl = await startProviderLogin(
        providerId,
        { ...(inviteCode ? { inviteCode } : {}), redirectTo: currentRedirectTarget() },
        signal,
      );
      if (!signal.aborted) window.location.assign(authUrl);
    });
  }

  async function submitLocalLogin(username: string, password: string) {
    if (request.current) return;
    if (!username || !password) {
      setError("Enter your username and password.");
      return;
    }
    await runRequest("local", async signal => {
      const user = await loginLocal({ username, password }, signal);
      if (!signal.aborted) onAuthenticated(user);
    });
  }

  async function submitLocalInvite(username: string, displayName: string, password: string, confirmPassword: string) {
    if (request.current) return;
    const inviteCode = consumeInviteCode();
    if (!inviteCode) return;
    const validation = validateLocalAccount(username, password, confirmPassword);
    if (validation) {
      setError(validation);
      return;
    }
    await runRequest("local", async signal => {
      const user = await registerLocalWithInvite({ inviteCode, username, displayName, password }, signal);
      if (!signal.aborted) onAuthenticated(user);
    });
  }

  return {
    pending,
    error,
    clearError: () => setError(""),
    startProvider,
    submitLocalLogin,
    submitLocalInvite,
  };
}

function LocalLoginForm({
  pending,
  onSubmit,
}: {
  pending?: string;
  onSubmit: (username: string, password: string) => void;
}) {
  const [username, setUsername] = useState("");
  const passwordRef: RefObject<HTMLInputElement | null> = useRef<HTMLInputElement>(null);

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const password = passwordRef.current?.value ?? "";
    if (passwordRef.current) passwordRef.current.value = "";
    onSubmit(username.trim(), password);
  }

  return (
    <form className="setup-fields" onSubmit={handleSubmit}>
      <TextField
        label="Username"
        value={username}
        required
        readOnly={Boolean(pending)}
        autoComplete="username"
        autoCapitalize="none"
        spellCheck={false}
        onChange={event => setUsername(event.target.value)}
      />
      <TextField
        ref={passwordRef}
        label="Password"
        type="password"
        required
        readOnly={Boolean(pending)}
        autoComplete="current-password"
      />
      <Button
        type="submit"
        pending={pending === "local"}
        pendingLabel="Signing in…"
        disabled={Boolean(pending && pending !== "local")}
      >
        Sign in
      </Button>
    </form>
  );
}

function LocalRegisterForm({
  pending,
  onSubmit,
}: {
  pending?: string;
  onSubmit: (username: string, displayName: string, password: string, confirmPassword: string) => void;
}) {
  const [username, setUsername] = useState("");
  const [displayName, setDisplayName] = useState("");
  const passwordRef = useRef<HTMLInputElement>(null);
  const confirmRef = useRef<HTMLInputElement>(null);

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const password = passwordRef.current?.value ?? "";
    const confirmPassword = confirmRef.current?.value ?? "";
    if (passwordRef.current) passwordRef.current.value = "";
    if (confirmRef.current) confirmRef.current.value = "";
    onSubmit(username.trim(), displayName.trim(), password, confirmPassword);
  }

  return (
    <form className="setup-fields" onSubmit={handleSubmit}>
      <TextField
        label="Username"
        value={username}
        required
        readOnly={Boolean(pending)}
        autoComplete="username"
        autoCapitalize="none"
        spellCheck={false}
        onChange={event => setUsername(event.target.value)}
      />
      <TextField
        label="Display name (optional)"
        value={displayName}
        readOnly={Boolean(pending)}
        autoComplete="name"
        onChange={event => setDisplayName(event.target.value)}
      />
      <TextField
        ref={passwordRef}
        label="Password"
        type="password"
        hint="At least 8 characters."
        required
        readOnly={Boolean(pending)}
        autoComplete="new-password"
      />
      <TextField
        ref={confirmRef}
        label="Confirm password"
        type="password"
        required
        readOnly={Boolean(pending)}
        autoComplete="new-password"
      />
      <Button
        type="submit"
        pending={pending === "local"}
        pendingLabel="Creating account…"
        disabled={Boolean(pending && pending !== "local")}
      >
        Create account
      </Button>
    </form>
  );
}

/** Render OIDC and GitHub redirect buttons for bootstrap or sign-in screens. */
export function ProviderButtons({
  providers,
  pendingProvider,
  labelPrefix,
  onSelect,
}: {
  providers: readonly AuthProvider[];
  pendingProvider?: string;
  labelPrefix: string;
  onSelect: (providerId: string) => void;
}) {
  return (
    <div className="setup-fields">
      {providers.map(provider => (
        <Button
          key={provider.id}
          variant="secondary"
          pending={pendingProvider === provider.id}
          pendingLabel="Redirecting…"
          disabled={Boolean(pendingProvider && pendingProvider !== provider.id)}
          onClick={() => onSelect(provider.id)}
        >
          {labelPrefix} {provider.displayName}
        </Button>
      ))}
    </div>
  );
}

/** Preserve safe in-app hash targets across external provider redirects. */
export function currentRedirectTarget(): string {
  const hash = typeof window !== "undefined" ? window.location.hash : "";
  if (hash && hash.startsWith("#") && !hash.includes("\\") && !/[\x00-\x1f\x7f]/.test(hash)) {
    return `/${hash}`;
  }
  return "/";
}

function loginDescription(localAuthEnabled: boolean, hasProviders: boolean, showInvite: boolean): string {
  if (showInvite && localAuthEnabled) {
    return "Enter your invite code and choose a username and password to create your account.";
  }
  if (localAuthEnabled && hasProviders) {
    return "Sign in with your username and password or choose an identity provider.";
  }
  if (localAuthEnabled) {
    return "Sign in with your username and password.";
  }
  return "Choose an identity provider to sign in.";
}
