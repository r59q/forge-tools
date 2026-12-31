import { Alert, Button, Card, LabeledSeparator, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent, RefObject } from "react";
import { authErrorMessage, bootstrapLocalAdmin, startProviderLogin } from "./auth-api.js";
import type { AuthProvider, AuthUser } from "./auth-api.js";
import { currentRedirectTarget, ProviderButtons } from "./auth-entry-view.js";
import { WizardStepBar } from "./setup-wizard.js";

/** Props for Step 1 administrator account creation during initial setup. */
export interface BootstrapViewProps {
  providers: readonly AuthProvider[];
  bootstrapCodeRequired: boolean;
  localAuthEnabled: boolean;
  initialError?: string;
  onAuthenticated: (user: AuthUser) => void;
}

interface LocalAdminSubmission {
  username: string;
  displayName: string;
  password: string;
  confirmPassword: string;
}

const emptyProgress = { forgesConnected: 0, machinesReady: 0, providersReady: 0 };

/** Step 1 of initial SinterGuild setup: create or claim the first administrator account. */
export function BootstrapView(props: BootstrapViewProps) {
  const { providers, bootstrapCodeRequired, localAuthEnabled } = props;
  const codeField = useRef<HTMLInputElement>(null);
  const usernameField = useRef<HTMLInputElement>(null);
  const { pending, error, startProviderBootstrap, submitLocalAdmin } = useBootstrapActions(props, codeField);

  useEffect(() => {
    if (bootstrapCodeRequired) codeField.current?.focus();
    else if (localAuthEnabled) usernameField.current?.focus();
  }, [bootstrapCodeRequired, localAuthEnabled]);

  return (
    <main className="client-setup-screen">
      <header className="wizard-header">
        <div className="setup-card-header">
          <h1>SinterGuild setup</h1>
        </div>
        <WizardStepBar active="admin" includeAdmin progress={emptyProgress} />
      </header>
      <Card aria-labelledby="bootstrap-heading">
        <h2 id="bootstrap-heading" className="text-lg font-semibold tracking-tight">
          {localAuthEnabled ? "Create administrator account" : "Claim administrator account"}
        </h2>
        <p className="setup-hint">{bootstrapDescription(localAuthEnabled, bootstrapCodeRequired)}</p>
        {bootstrapCodeRequired && (
          <TextField
            ref={codeField}
            label="Bootstrap code"
            type="password"
            required
            readOnly={Boolean(pending)}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        )}
        {localAuthEnabled && (
          <LocalAdminForm usernameRef={usernameField} pending={pending} onSubmit={fields => void submitLocalAdmin(fields)} />
        )}
        {localAuthEnabled && providers.length > 0 && (
          <LabeledSeparator>Or continue with an identity provider</LabeledSeparator>
        )}
        {providers.length > 0 && (
          <ProviderButtons
            providers={providers}
            pendingProvider={pending}
            labelPrefix="Bootstrap with"
            onSelect={providerId => void startProviderBootstrap(providerId)}
          />
        )}
        {!localAuthEnabled && !providers.length && (
          <Alert tone="error" title="No identity providers are configured on this server." />
        )}
        {error && <Alert tone="error" title={error} />}
      </Card>
    </main>
  );
}

function useBootstrapActions(
  { bootstrapCodeRequired, initialError, onAuthenticated }: BootstrapViewProps,
  codeField: RefObject<HTMLInputElement | null>,
) {
  const request = useRef<AbortController>(null);
  const [pending, setPending] = useState<string>();
  const [error, setError] = useState(initialError ?? "");

  useEffect(() => () => request.current?.abort(), []);

  function consumeBootstrapCode(): string | undefined {
    if (!bootstrapCodeRequired) return "";
    const input = codeField.current;
    const code = input?.value.trim() ?? "";
    if (input) input.value = "";
    if (!code) {
      setError("Enter the one-time bootstrap code.");
      input?.focus();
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
      if (bootstrapCodeRequired) codeField.current?.focus();
    }
  }

  async function startProviderBootstrap(providerId: string) {
    if (request.current) return;
    const bootstrapCode = consumeBootstrapCode();
    if (bootstrapCode === undefined) return;
    await runRequest(providerId, async signal => {
      const input = {
        ...(bootstrapCode ? { bootstrapCode } : { intent: "bootstrap" as const }),
        redirectTo: currentRedirectTarget(),
      };
      const authUrl = await startProviderLogin(providerId, input, signal);
      if (!signal.aborted) window.location.assign(authUrl);
    });
  }

  async function submitLocalAdmin(fields: LocalAdminSubmission) {
    if (request.current) return;
    const bootstrapCode = consumeBootstrapCode();
    if (bootstrapCode === undefined) return;
    const validation = validateLocalAccount(fields.username, fields.password, fields.confirmPassword);
    if (validation) {
      setError(validation);
      return;
    }
    await runRequest("local", async signal => {
      const user = await bootstrapLocalAdmin(
        {
          username: fields.username,
          password: fields.password,
          displayName: fields.displayName,
          ...(bootstrapCode ? { bootstrapCode } : {}),
        },
        signal,
      );
      if (!signal.aborted) onAuthenticated(user);
    });
  }

  return { pending, error, startProviderBootstrap, submitLocalAdmin };
}

function LocalAdminForm({
  usernameRef,
  pending,
  onSubmit,
}: {
  usernameRef: RefObject<HTMLInputElement | null>;
  pending?: string;
  onSubmit: (fields: LocalAdminSubmission) => void;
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
    onSubmit({ username: username.trim(), displayName: displayName.trim(), password, confirmPassword });
  }

  return (
    <form className="setup-fields" onSubmit={handleSubmit}>
      <TextField
        ref={usernameRef}
        label="Username"
        hint="Lowercase letters, numbers, dots, underscores, or hyphens."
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
      <div className="setup-actions">
        <Button
          type="submit"
          pending={pending === "local"}
          pendingLabel="Creating account…"
          disabled={Boolean(pending && pending !== "local")}
        >
          Create admin account
        </Button>
      </div>
    </form>
  );
}

/** Validate local username and password confirmation before submission. */
export function validateLocalAccount(username: string, password: string, confirmPassword: string): string | undefined {
  if (!username.trim()) return "Enter a username.";
  if (password.length < 8) return "Password must be at least 8 characters.";
  if (password !== confirmPassword) return "Passwords do not match.";
  return undefined;
}

function bootstrapDescription(localAuthEnabled: boolean, bootstrapCodeRequired: boolean): string {
  if (!localAuthEnabled) {
    return "Enter the one-time bootstrap code from your deployment setup, then continue with an identity provider to create the first administrator account.";
  }
  if (bootstrapCodeRequired) {
    return "Enter the deployment bootstrap code and create the first administrator account. Next, you'll connect forges, machines, and AI providers without manual tokens.";
  }
  return "Create the first administrator account for SinterGuild. Next, you'll connect forges, machines, and AI providers without passing around service tokens.";
}
