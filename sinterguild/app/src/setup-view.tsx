import {
  Alert, Button, Card, Collapsible, CollapsibleContent, CollapsibleTrigger, CopyField,
  IconChevronDown, Separator, StatusBadge, TextField,
} from "@r59q/sinterguild-ui/source";
import { useId, useRef } from "react";
import type { FormEvent, ReactNode, RefObject } from "react";
import { clientLabels, readinessLabel } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import type { KeyAction, ProviderAction, SharedSource, SignInProgress } from "./setup-api.js";
import { clientMethods, clientSummaries, subscriptionGuidance } from "./setup-stepper.js";
import type { AuthMethod, ClientSummary, MethodOption, SubscriberAccess } from "./setup-stepper.js";
import { parseSignInInstruction } from "./sign-in-instruction.js";

/** Props for the AI provider summary grid. */
export interface ProviderGridProps {
  headingRef: RefObject<HTMLHeadingElement | null>;
  shared?: ClientStatus[];
  account: ClientStatus[];
  subscriberVerified: boolean;
  onSelectClient: (client: Client) => void;
}

/** Render all known AI providers with concise readiness badges. */
export function ProviderGrid({ headingRef, shared, account, subscriberVerified, onSelectClient }: ProviderGridProps) {
  const summaries = clientSummaries(shared, account, subscriberVerified);
  return (
    <section className="setup-step-section" aria-labelledby="providers-grid-heading">
      <h3 id="providers-grid-heading" className="sg-focus" ref={headingRef} tabIndex={-1}>
        Choose an AI provider to configure
      </h3>
      <div className="setup-clients">
        {summaries.map(summary => (
          <ProviderSummaryCard key={summary.client} summary={summary} onSelect={() => onSelectClient(summary.client)} />
        ))}
      </div>
    </section>
  );
}

function ProviderSummaryCard({ summary, onSelect }: { summary: ClientSummary; onSelect: () => void }) {
  const title = useId();
  return (
    <Card role="region" aria-labelledby={title}>
      <div className="setup-card-header">
        <h4 id={title}>{summary.label}</h4>
        <StatusBadge tone={summary.badge.tone}>{summary.badge.label}</StatusBadge>
      </div>
      {summary.available ? (
        <>
          <p className="text-sm">Shared · {readinessLabel(summary.shared)}</p>
          {summary.account?.canSignIn && <p className="text-sm">Account · {readinessLabel(summary.account)}</p>}
          <div className="client-controls">
            <Button variant="secondary" onClick={onSelect}>Set up {summary.label}</Button>
          </div>
        </>
      ) : (
        <p className="setup-hint">Not reported for this machine.</p>
      )}
    </Card>
  );
}

/** Props for the unified single-screen provider configuration panel. */
export interface ProviderConfigProps {
  headingRef: RefObject<HTMLHeadingElement | null>;
  client: Client;
  method?: AuthMethod;
  shared?: ClientStatus;
  account?: ClientStatus;
  subscriber: SubscriberAccess;
  hasSubscriber: boolean;
  subscriberVerified: boolean;
  provisionedToken?: string;
  progress?: SignInProgress;
  canEdit: boolean;
  busy: boolean;
  feedback?: ReactNode;
  onSelectMethod: (method: AuthMethod) => void;
  changeKey: (action: KeyAction, key?: string) => void;
  changeSource: (source: SharedSource) => void;
  signIn: (action?: ProviderAction, input?: string) => void;
  retrySubscriber: () => void;
  onBack: () => void;
}

/** Render unified API key and subscription controls for one AI provider. */
export function ProviderConfigPanel(props: ProviderConfigProps) {
  const title = useId();
  const { headingRef, client, method, shared, account, subscriber, busy, feedback, onSelectMethod, onBack } = props;
  const methods = clientMethods(client, shared, account, subscriber);
  return (
    <Card role="region" aria-labelledby={title}>
      <div className="setup-card-header">
        <h3 id={title} className="sg-focus text-lg font-semibold tracking-tight" ref={headingRef} tabIndex={-1}>{clientLabels[client]}</h3>
        <Button variant="secondary" onClick={onBack}>Back to AI providers</Button>
      </div>
      <MethodSwitcher methods={methods} active={method} busy={busy} onSelect={onSelectMethod} />
      <Separator />
      {feedback}
      {method === "api_key" && <ApiKeyControls {...props} />}
      {method === "subscription" && <SubscriptionControls {...props} />}
      {!method && (
        <Alert tone="neutral" title="No setup method is available for this provider on this deployment." />
      )}
      <UnavailableHints apiKey={methods.apiKey} subscription={methods.subscription} />
    </Card>
  );
}

function MethodSwitcher({ methods, active, busy, onSelect }: {
  methods: ReturnType<typeof clientMethods>;
  active?: AuthMethod;
  busy: boolean;
  onSelect: (method: AuthMethod) => void;
}) {
  const options: [AuthMethod, MethodOption, string][] = [
    ["api_key", methods.apiKey, "Use API key"],
    ["subscription", methods.subscription, "Use subscription"],
  ];
  return (
    <div className="provider-method-bar" role="group" aria-label="Authentication method">
      {options.map(([kind, option, label]) => (
        <Button
          key={kind}
          variant={active === kind ? "primary" : "secondary"}
          aria-pressed={active === kind}
          disabled={!option.available}
          aria-disabled={busy}
          onClick={() => { if (!busy) onSelect(kind); }}
        >
          {label}
        </Button>
      ))}
    </div>
  );
}

function UnavailableHints({ apiKey, subscription }: { apiKey: MethodOption; subscription: MethodOption }) {
  const hints = [apiKey, subscription].filter(option => !option.available && option.reason);
  if (!hints.length) return null;
  return (
    <div className="setup-client-summary">
      {hints.map(option => <p key={option.method} className="setup-hint">{option.reason}</p>)}
    </div>
  );
}

function ApiKeyControls({ client, shared, canEdit, busy, changeKey, changeSource }: ProviderConfigProps) {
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

function KeyForm({ client, busy, canEdit, changeKey }: Pick<ProviderConfigProps, "client" | "busy" | "canEdit" | "changeKey">) {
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
}: ProviderConfigProps) {
  const pending = progress?.phase === "pending";
  const readyToSignIn = hasSubscriber && subscriberVerified;
  return (
    <div className="client-provider">
      {subscriberVerified && <p>Account · {readinessLabel(account)}</p>}
      {account?.state !== "ready" && <p className="setup-hint">{subscriptionGuidance(client)}</p>}
      {pending && progress.instruction && (
        <PendingSignInGuide
          instruction={progress.instruction}
          acceptsInput={Boolean(progress.acceptsInput)}
          busy={busy}
          onSubmitInput={value => signIn("complete", value)}
        />
      )}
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
}: Pick<ProviderConfigProps, "account" | "progress" | "canEdit" | "busy" | "signIn">) {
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
}: Pick<ProviderConfigProps, "hasSubscriber" | "busy" | "retrySubscriber">) {
  if (busy) return null;
  const label = hasSubscriber ? "Retry subscriber check" : "Retry subscriber setup";
  return <Button onClick={retrySubscriber}>{label}</Button>;
}

function ProvisionedTokenNotice({ token }: { token: string }) {
  return (
    <Collapsible className="provisioned-subscriber">
      <CollapsibleTrigger asChild>
        <Button variant="ghost" className="w-full justify-between px-1 text-left font-semibold text-foreground">
          <span>Save subscriber token for later sessions (optional)</span>
          <IconChevronDown className="h-4 w-4 shrink-0 opacity-70" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="grid gap-3 pt-1">
        <p className="setup-hint">
          Connected automatically for this session and carried into Machines and SinterGuild. Save this token privately
          only if you want to reconnect after reloading the browser.
        </p>
        <CopyField label="Forge subscriber token" value={token} copyLabel="Copy subscriber token" />
      </CollapsibleContent>
    </Collapsible>
  );
}

function PendingSignInGuide({
  instruction, acceptsInput, busy, onSubmitInput,
}: {
  instruction: string;
  acceptsInput: boolean;
  busy: boolean;
  onSubmitInput: (value: string) => void;
}) {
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
          {verificationLinkLabel(parsed.verificationUrl)}
        </a>
      )}
      {parsed.deviceCode && <CopyField label="One-time code" value={parsed.deviceCode} copyLabel="Copy one-time code" />}
      {acceptsInput && <SignInInputForm busy={busy} onSubmit={onSubmitInput} />}
      <p className="native-instruction">{parsed.raw}</p>
    </div>
  );
}

function verificationLinkLabel(verificationUrl: string): string {
  const parsed = new URL(verificationUrl);
  return parsed.search ? `Open ${parsed.hostname} sign-in` : `Open ${verificationUrl}`;
}

function SignInInputForm({ busy, onSubmit }: { busy: boolean; onSubmit: (value: string) => void }) {
  const input = useRef<HTMLInputElement>(null);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !input.current) return;
    const value = input.current.value.trim();
    input.current.value = "";
    if (value) onSubmit(value);
  }

  return (
    <form className="client-key" method="post" autoComplete="off" onSubmit={submit}>
      <TextField
        ref={input}
        label="Authorization code or callback URL"
        type="password"
        required
        readOnly={busy}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
      />
      <div className="client-controls">
        <Button type="submit" aria-disabled={busy}>Complete sign-in</Button>
      </div>
    </form>
  );
}

function providerAction(account?: ClientStatus, progress?: SignInProgress): { action?: ProviderAction; label: string } {
  if (progress?.phase === "pending") return { label: "Check sign-in" };
  if (account?.state === "ready" && account.source === "account") {
    return { action: "sign-out", label: "Sign out of provider account" };
  }
  return { action: "start", label: progress ? "Retry provider sign-in" : "Start provider sign-in" };
}
