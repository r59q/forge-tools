import { Button, CopyField, StatusBadge, TextField } from "@r59q/sinterguild-ui/source";
import { useId, useRef } from "react";
import type { FormEvent, ReactNode, RefObject } from "react";
import { clientLabels, readinessLabel } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import type { KeyAction, ProviderAction, SharedSource, SignInProgress } from "./setup-api.js";
import { clientMethods, clientSummaries, subscriptionGuidance } from "./setup-stepper.js";
import type { AuthMethod, ClientSummary, MethodOption, SubscriberAccess } from "./setup-stepper.js";
import { parseSignInInstruction } from "./sign-in-instruction.js";

/** Props for step 1 client selection. */
export interface ClientSelectionProps {
  headingRef: RefObject<HTMLHeadingElement | null>;
  shared?: ClientStatus[];
  account: ClientStatus[];
  subscriberVerified: boolean;
  onSelectClient: (client: Client) => void;
}

/** Render step 1: choose one known client with concise readiness summaries. */
export function ClientSelectionStep({ headingRef, shared, account, subscriberVerified, onSelectClient }: ClientSelectionProps) {
  const summaries = clientSummaries(shared, account, subscriberVerified);
  return (
    <section className="setup-step-section" aria-labelledby="setup-step-1-heading">
      <h2 id="setup-step-1-heading" className="sg-focus" ref={headingRef} tabIndex={-1}>
        Step 1: Choose an agent client
      </h2>
      <div className="setup-clients">
        {summaries.map(summary => (
          <ClientSummaryCard key={summary.client} summary={summary} onSelect={() => onSelectClient(summary.client)} />
        ))}
      </div>
    </section>
  );
}

function ClientSummaryCard({ summary, onSelect }: { summary: ClientSummary; onSelect: () => void }) {
  const title = useId();
  return (
    <section className="client-card" aria-labelledby={title}>
      <div className="setup-card-header">
        <h3 id={title}>{summary.label}</h3>
        <StatusBadge tone={summary.badge.tone}>{summary.badge.label}</StatusBadge>
      </div>
      {summary.available ? (
        <>
          <p>Shared · {readinessLabel(summary.shared)}</p>
          {summary.account?.canSignIn && <p>Account · {readinessLabel(summary.account)}</p>}
          <div className="client-controls">
            <Button variant="secondary" onClick={onSelect}>Set up {summary.label}</Button>
          </div>
        </>
      ) : (
        <p className="setup-hint">Not reported for this machine.</p>
      )}
    </section>
  );
}

/** Props for step 2 auth/billing method selection. */
export interface MethodSelectionProps {
  headingRef: RefObject<HTMLHeadingElement | null>;
  client: Client;
  shared?: ClientStatus;
  account?: ClientStatus;
  subscriber: SubscriberAccess;
  busy?: boolean;
  onSelectMethod: (method: AuthMethod) => void;
  onBack: () => void;
}

/** Render step 2: choose API key or subscription for the selected client. */
export function MethodSelectionStep({
  headingRef, client, shared, account, subscriber, busy = false, onSelectMethod, onBack,
}: MethodSelectionProps) {
  const methods = clientMethods(client, shared, account, subscriber);
  const deploymentKey = (shared ?? account)?.deploymentKey ? "configured" : "not configured";
  return (
    <section className="setup-step-section" aria-labelledby="setup-step-2-heading">
      <h2 id="setup-step-2-heading" className="sg-focus" ref={headingRef} tabIndex={-1}>
        Step 2: Choose authentication for {clientLabels[client]}
      </h2>
      <div className="setup-client-summary">
        <p>Shared · {readinessLabel(shared)}</p>
        {subscriber === "verified" && account?.canSignIn && <p>Account · {readinessLabel(account)}</p>}
        <p>Deployment API key {deploymentKey}</p>
      </div>
      <div className="setup-methods">
        <MethodCard option={methods.apiKey} actionLabel="Use API key" busy={busy} onSelect={() => onSelectMethod("api_key")} />
        <MethodCard
          option={methods.subscription}
          actionLabel="Use subscription"
          busy={busy}
          onSelect={() => onSelectMethod("subscription")}
        />
      </div>
      <div className="client-controls">
        <Button variant="secondary" onClick={onBack}>Back to clients</Button>
      </div>
    </section>
  );
}

function MethodCard({
  option, actionLabel, busy, onSelect,
}: { option: MethodOption; actionLabel: string; busy: boolean; onSelect: () => void }) {
  const title = useId();
  return (
    <section className="client-card" aria-labelledby={title}>
      <div className="setup-card-header">
        <h3 id={title}>{option.title}</h3>
        <StatusBadge tone={option.badge.tone}>{option.badge.label}</StatusBadge>
      </div>
      <p>{option.reason ?? option.description}</p>
      <div className="client-controls">
        <Button
          variant={option.available ? "primary" : "secondary"}
          disabled={!option.available}
          aria-disabled={busy}
          onClick={() => { if (!busy) onSelect(); }}
        >
          {actionLabel}
        </Button>
      </div>
    </section>
  );
}

/** Props for step 3 setup completion. */
export interface CompleteSetupProps {
  headingRef: RefObject<HTMLHeadingElement | null>;
  client: Client;
  method: AuthMethod;
  shared?: ClientStatus;
  account?: ClientStatus;
  hasSubscriber: boolean;
  subscriberVerified: boolean;
  provisionedToken?: string;
  progress?: SignInProgress;
  canEdit: boolean;
  busy: boolean;
  feedback?: ReactNode;
  changeKey: (action: KeyAction, key?: string) => void;
  changeSource: (source: SharedSource) => void;
  signIn: (action?: ProviderAction) => void;
  retrySubscriber: () => void;
  onBack: () => void;
  onReset: () => void;
}

/** Render step 3: complete API key or subscription setup for the chosen client. */
export function CompleteSetupStep(props: CompleteSetupProps) {
  const title = useId();
  const { headingRef, client, method, feedback, onBack, onReset } = props;
  const methodLabel = method === "api_key" ? "API key" : "Subscription (provider account)";
  return (
    <section className="client-card" aria-labelledby={title}>
      <div className="setup-card-header">
        <h2 id={title} className="sg-focus" ref={headingRef} tabIndex={-1}>
          Step 3: Complete {clientLabels[client]} setup
        </h2>
        <StatusBadge tone="neutral">{methodLabel}</StatusBadge>
      </div>
      {feedback}
      {method === "api_key" ? <ApiKeyControls {...props} /> : <SubscriptionControls {...props} />}
      <div className="client-controls setup-step-nav">
        <Button variant="secondary" onClick={onBack}>Back to methods</Button>
        <Button variant="secondary" onClick={onReset}>Configure another client</Button>
      </div>
    </section>
  );
}

function ApiKeyControls({ client, shared, canEdit, busy, changeKey, changeSource }: CompleteSetupProps) {
  const nextSource: SharedSource = shared?.source === "environment" ? "saved" : "environment";
  return (
    <div className="client-controls">
      <p className="setup-full-row">Shared · {readinessLabel(shared)}</p>
      <p className="setup-full-row">Deployment API key {shared?.deploymentKey ? "configured" : "not configured"}</p>
      <KeyForm client={client} busy={busy} canEdit={canEdit} changeKey={changeKey} />
      <Button variant="secondary" disabled={!canEdit} aria-disabled={busy} onClick={() => changeKey("remove")}>
        Remove saved API key
      </Button>
      {(shared?.deploymentKey || nextSource === "saved") && (
        <Button variant="secondary" disabled={!canEdit} aria-disabled={busy} onClick={() => changeSource(nextSource)}>
          {nextSource === "saved" ? "Use saved API key" : "Use deployment API key"}
        </Button>
      )}
    </div>
  );
}

function KeyForm({ client, busy, canEdit, changeKey }: Pick<CompleteSetupProps, "client" | "busy" | "canEdit" | "changeKey">) {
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

function SubscriptionControls({
  client, account, hasSubscriber, subscriberVerified, provisionedToken, progress, canEdit, busy, signIn, retrySubscriber,
}: CompleteSetupProps) {
  const pending = progress?.phase === "pending";
  const readyToSignIn = hasSubscriber && subscriberVerified;
  return (
    <div className="client-provider">
      {subscriberVerified && <p>Account · {readinessLabel(account)}</p>}
      {account?.state !== "ready" && <p className="setup-hint">{subscriptionGuidance(client)}</p>}
      {pending && progress.instruction && <PendingSignInGuide instruction={progress.instruction} />}
      <div className="client-controls">
        {readyToSignIn ? (
          <ProviderSignInActions account={account} progress={progress} canEdit={canEdit} busy={busy} signIn={signIn} />
        ) : (
          <SubscriberRetryAction hasSubscriber={hasSubscriber} busy={busy} retrySubscriber={retrySubscriber} />
        )}
      </div>
      {provisionedToken && <ProvisionedTokenNotice token={provisionedToken} />}
    </div>
  );
}

function ProviderSignInActions({
  account, progress, canEdit, busy, signIn,
}: Pick<CompleteSetupProps, "account" | "progress" | "canEdit" | "busy" | "signIn">) {
  const pending = progress?.phase === "pending";
  const { action, label } = providerAction(account, progress);
  return (
    <>
      <Button
        variant={pending ? "secondary" : "primary"}
        disabled={!canEdit && !pending}
        aria-disabled={busy}
        onClick={() => signIn(action)}
      >
        {label}
      </Button>
      {pending && <Button variant="secondary" aria-disabled={busy} onClick={() => signIn("cancel")}>Cancel sign-in</Button>}
    </>
  );
}

function SubscriberRetryAction({
  hasSubscriber, busy, retrySubscriber,
}: Pick<CompleteSetupProps, "hasSubscriber" | "busy" | "retrySubscriber">) {
  if (busy) return null;
  const label = hasSubscriber ? "Retry subscriber check" : "Retry subscriber setup";
  return <Button onClick={retrySubscriber}>{label}</Button>;
}

function ProvisionedTokenNotice({ token }: { token: string }) {
  return (
    <div className="provisioned-subscriber">
      <p className="setup-hint">
        A Forge subscriber was created for this session. Save this token privately to reconnect after reloading or in
        chats. It is cleared when you leave setup.
      </p>
      <CopyField label="Forge subscriber token" value={token} copyLabel="Copy subscriber token" />
    </div>
  );
}

function PendingSignInGuide({ instruction }: { instruction: string }) {
  const parsed = parseSignInInstruction(instruction);
  return (
    <div className="native-sign-in-guide">
      {parsed.verificationUrl && (
        <a
          className="sg-focus verification-link"
          href={parsed.verificationUrl}
          target="_blank"
          rel="noopener noreferrer"
        >
          Open {parsed.verificationUrl}
        </a>
      )}
      {parsed.deviceCode && <CopyField label="One-time code" value={parsed.deviceCode} copyLabel="Copy one-time code" />}
      <p className="native-instruction">{parsed.raw}</p>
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
