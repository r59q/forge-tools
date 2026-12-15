import { Button, TextField } from "@r59q/sinterguild-ui/source";
import { useId, useRef } from "react";
import type { FormEvent, ReactNode } from "react";
import { clientLabels, readinessLabel } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import type { KeyAction, ProviderAction, SharedSource, SignInProgress } from "./setup-api.js";

interface ClientCardProps {
  client: Client;
  shared?: ClientStatus;
  account?: ClientStatus;
  progress?: SignInProgress;
  hasSubscriber: boolean;
  canEdit: boolean;
  busy: boolean;
  feedback?: ReactNode;
  changeKey: (action: KeyAction, key?: string) => void;
  changeSource: (source: SharedSource) => void;
  signIn: (action?: ProviderAction) => void;
}

/** Render a client's readiness and actions for the current machine. */
export function ClientCard(props: ClientCardProps) {
  const title = useId();
  const { client, shared, account } = props;
  return (
    <section className="client-card" aria-labelledby={title}>
      <h2 id={title}>{clientLabels[client]}</h2>
      {props.feedback}
      {shared || account ? <ClientDetails {...props} /> : <p>Unavailable</p>}
    </section>
  );
}

function ClientDetails(props: ClientCardProps) {
  const { shared, account } = props;
  return (
    <>
      <p>Shared · {readinessLabel(shared)}</p>
      {account?.canSignIn && <p>Account · {readinessLabel(account)}</p>}
      <p>Deployment API key {(shared ?? account)?.deploymentKey ? "configured" : "not configured"}</p>
      <KeyControls {...props} />
      <ProviderControls {...props} />
    </>
  );
}

function KeyControls({ client, shared, canEdit, busy, changeKey, changeSource }: ClientCardProps) {
  if (!shared?.canSaveKey) return <p>API key setup is unavailable.</p>;
  const source = shared.source === "environment" ? "saved" : "environment";
  return (
    <div className="client-controls">
      <KeyForm client={client} busy={busy} canEdit={canEdit} changeKey={changeKey} />
      <Button variant="secondary" disabled={!canEdit} aria-disabled={busy} onClick={() => changeKey("remove")}>
        Remove saved API key
      </Button>
      {(shared.deploymentKey || source === "saved") && (
        <Button variant="secondary" disabled={!canEdit} aria-disabled={busy} onClick={() => changeSource(source)}>
          {source === "saved" ? "Use saved API key" : "Use deployment API key"}
        </Button>
      )}
    </div>
  );
}

function KeyForm({ client, busy, canEdit, changeKey }: Pick<ClientCardProps, "client" | "busy" | "canEdit" | "changeKey">) {
  const input = useRef<HTMLInputElement>(null);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !canEdit || !input.current) return;
    const key = input.current.value.trim();
    input.current.value = "";
    const submitter = (event.nativeEvent as SubmitEvent).submitter;
    if (key) changeKey(submitter?.getAttribute("value") === "save" ? "save" : "verify", key);
  }

  return (
    <form className="client-key" method="post" autoComplete="off" onSubmit={submit}>
      <TextField
        ref={input} label={`${clientLabels[client]} API key`} type="password"
        required readOnly={busy} disabled={!canEdit} autoComplete="off" autoCapitalize="none" spellCheck={false}
      />
      <div className="client-controls">
        <Button type="submit" variant="secondary" disabled={!canEdit} aria-disabled={busy}>Verify API key</Button>
        <Button type="submit" value="save" disabled={!canEdit} aria-disabled={busy}>Save or replace API key</Button>
      </div>
    </form>
  );
}

const unavailable = {
  gemini: "This deployment has no private Google sign-in channel.",
  claude: "Claude subscription sign-in requires a private terminal running Claude Code. Assisted sign-in is unavailable here.",
  codex: "Codex device sign-in is unavailable on this deployment.",
  agy: "Antigravity account sign-in is unavailable on this deployment.",
};

function ProviderControls({ client, shared, account, progress, hasSubscriber, canEdit, busy, signIn }: ClientCardProps) {
  if (!(account ?? shared)?.canSignIn) {
    return <p>{unavailable[client]}{shared?.canSaveKey && " Set up an API key above."}</p>;
  }
  if (!hasSubscriber) return <p>Connect a Forge subscriber to use provider account sign-in.</p>;
  const pending = progress?.phase === "pending";
  const { action, label } = providerAction(account, progress);
  return (
    <div className="client-provider">
      {pending && progress.instruction && <p className="native-instruction">{progress.instruction}</p>}
      <div className="client-controls">
        <Button variant="secondary" disabled={!canEdit && !pending} aria-disabled={busy} onClick={() => signIn(action)}>
          {label}
        </Button>
        {pending && <Button variant="secondary" aria-disabled={busy} onClick={() => signIn("cancel")}>Cancel sign-in</Button>}
      </div>
    </div>
  );
}

function providerAction(account?: ClientStatus, progress?: SignInProgress): { action?: ProviderAction; label: string } {
  if (progress?.phase === "pending") return { label: "Check sign-in" };
  if (account?.state === "ready" && account.source === "account") {
    return { action: "sign-out", label: "Sign out of provider account" };
  }
  return { action: "start", label: progress ? "Retry provider sign-in" : "Start provider sign-in" };
}
