import { Alert, Button, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { authErrorMessage, startProviderLogin } from "./auth-api.js";
import type { AuthProvider } from "./auth-api.js";

interface BootstrapViewProps {
  providers: readonly AuthProvider[];
  initialError?: string;
}

interface LoginViewProps {
  providers: readonly AuthProvider[];
  initialError?: string;
}

/** Guide claiming the initial administrator account with a one-time bootstrap code. */
export function BootstrapView({ providers, initialError }: BootstrapViewProps) {
  const codeField = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController>(null);
  const [pendingProvider, setPendingProvider] = useState<string>();
  const [error, setError] = useState(initialError ?? "");

  useEffect(() => {
    codeField.current?.focus();
    return () => request.current?.abort();
  }, []);

  async function startBootstrap(providerId: string) {
    const input = codeField.current;
    if (!input || request.current) return;
    const bootstrapCode = input.value.trim();
    input.value = "";
    if (!bootstrapCode) {
      setError("Enter the one-time bootstrap code.");
      input.focus();
      return;
    }

    const controller = new AbortController();
    request.current = controller;
    setPendingProvider(providerId);
    setError("");
    try {
      const authUrl = await startProviderLogin(
        providerId,
        { bootstrapCode, redirectTo: currentRedirectTarget() },
        controller.signal,
      );
      if (!controller.signal.aborted) window.location.assign(authUrl);
    } catch (failure) {
      if (controller.signal.aborted) return;
      request.current = null;
      setPendingProvider(undefined);
      setError(authErrorMessage(failure));
      input.focus();
    }
  }

  return (
    <main className="access-panel">
      <h1>Claim administrator account</h1>
      <p>
        Enter the one-time bootstrap code from your deployment setup, then continue with an identity provider to
        create the first administrator account.
      </p>
      <TextField
        ref={codeField}
        label="Bootstrap code"
        type="password"
        required
        readOnly={Boolean(pendingProvider)}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
      />
      <ProviderButtons
        providers={providers}
        pendingProvider={pendingProvider}
        labelPrefix="Bootstrap with"
        onSelect={providerId => void startBootstrap(providerId)}
      />
      {error && <Alert tone="error" title={error} />}
    </main>
  );
}

/** Render OIDC and GitHub sign-in buttons with an optional invite code input. */
export function AuthLoginView({ providers, initialError }: LoginViewProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const inviteField = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController>(null);
  const [showInvite, setShowInvite] = useState(false);
  const [pendingProvider, setPendingProvider] = useState<string>();
  const [error, setError] = useState(initialError ?? "");

  useEffect(() => {
    heading.current?.focus();
    return () => request.current?.abort();
  }, []);

  async function startLogin(providerId: string) {
    if (request.current) return;
    const inviteCode = inviteField.current?.value.trim() ?? "";
    if (inviteField.current) inviteField.current.value = "";
    if (showInvite && !inviteCode) {
      setError("Enter the invite code or close invite sign-in.");
      inviteField.current?.focus();
      return;
    }

    const controller = new AbortController();
    request.current = controller;
    setPendingProvider(providerId);
    setError("");
    try {
      const authUrl = await startProviderLogin(
        providerId,
        {
          ...(inviteCode ? { inviteCode } : {}),
          redirectTo: currentRedirectTarget(),
        },
        controller.signal,
      );
      if (!controller.signal.aborted) window.location.assign(authUrl);
    } catch (failure) {
      if (controller.signal.aborted) return;
      request.current = null;
      setPendingProvider(undefined);
      setError(authErrorMessage(failure));
    }
  }

  return (
    <main className="access-panel">
      <h1 className="sg-focus" ref={heading} tabIndex={-1}>Sign in to SinterGuild</h1>
      <p>Choose an identity provider to sign in.</p>
      {showInvite && (
        <TextField
          ref={inviteField}
          label="Invite code"
          type="password"
          hint="Single-use code from an administrator."
          readOnly={Boolean(pendingProvider)}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
        />
      )}
      <ProviderButtons
        providers={providers}
        pendingProvider={pendingProvider}
        labelPrefix="Sign in with"
        onSelect={providerId => void startLogin(providerId)}
      />
      <Button
        variant="secondary"
        disabled={Boolean(pendingProvider)}
        aria-expanded={showInvite}
        onClick={() => {
          setShowInvite(current => !current);
          setError("");
        }}
      >
        {showInvite ? "Hide invite code" : "Have an invite code?"}
      </Button>
      {error && <Alert tone="error" title={error} />}
    </main>
  );
}

function ProviderButtons({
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
  if (!providers.length) {
    return <Alert tone="error" title="No identity providers are configured on this server." />;
  }
  return (
    <div className="setup-fields">
      {providers.map(provider => (
        <Button
          key={provider.id}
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

function currentRedirectTarget(): string {
  const hash = typeof window !== "undefined" ? window.location.hash : "";
  if (hash && hash.startsWith("#") && !hash.includes("\\") && !/[\x00-\x1f\x7f]/.test(hash)) {
    return `/${hash}`;
  }
  return "/";
}
