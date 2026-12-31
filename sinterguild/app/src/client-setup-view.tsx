import { Alert, Button, Menu } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { ClientSetupSession, subscriberAccess } from "./client-setup.js";
import type { SetupState } from "./client-setup.js";
import { readyClients } from "./client-status.js";
import type { Client } from "./client-status.js";
import { isDefaultMachine } from "./machine-api.js";
import type { Machine } from "./machine-api.js";
import {
  initialStepperState,
  reconcileStepperState,
  resetToClientSelection,
  scopeChanged,
  selectClient,
  selectMethod,
} from "./setup-stepper.js";
import type { AuthMethod, ProviderSetupState, StepperScope } from "./setup-stepper.js";
import { ProviderConfigPanel, ProviderGrid } from "./setup-view.js";

/** Access and navigation handoffs for the default or selected machine's AI provider setup. */
export interface SetupOptions {
  operator?: string;
  sessionUserId?: string;
  subscriber?: string;
  machine?: Machine;
  backToMachines?: () => void;
  createInvite?: () => void;
  connectSubscriber?: () => void;
  bindSubscriber?: (token: string) => void;
  disconnectSubscriber?: () => void;
  changeOperator?: () => void;
  onReadyChange?: (count: number) => void;
}

interface SetupUpdate {
  scopeKey: string;
  session: ClientSetupSession;
  state: SetupState;
}

interface ScopedState {
  scope: StepperScope;
  state: ProviderSetupState;
}

/** Render flat AI provider configuration for the default server or a paired machine. */
export function ClientSetup({ options }: { options: SetupOptions }) {
  const panelHeading = useRef<HTMLHeadingElement>(null);
  const moveFocus = useRef(false);
  const callbacks = useRef({ bindSubscriber: options.bindSubscriber, onReadyChange: options.onReadyChange });
  callbacks.current = { bindSubscriber: options.bindSubscriber, onReadyChange: options.onReadyChange };
  const [update, setUpdate] = useState<SetupUpdate>();
  const [scoped, setScoped] = useState<ScopedState>();

  const { operator, sessionUserId, subscriber, machine } = options;
  const targetMachineId = machine && !isDefaultMachine(machine.machineId) ? machine.machineId : undefined;
  const scopeKey = scopeIdentity(operator, sessionUserId, targetMachineId, subscriber);

  useEffect(() => {
    const effectScope: StepperScope = { operator, sessionUserId, machineId: targetMachineId, subscriber };
    const session = new ClientSetupSession(
      {
        operator, sessionUserId, subscriber, machineId: targetMachineId,
        bindSubscriber: token => callbacks.current.bindSubscriber?.(token),
      },
      state => {
        setUpdate({ scopeKey, session, state });
        if (state.shared) {
          callbacks.current.onReadyChange?.(readyClients(state.shared, state.account).length);
          setScoped(prev => reconcileScoped(prev, effectScope, state));
        }
      },
    );
    moveFocus.current = false;
    void session.refresh();
    return () => session.dispose();
  }, [operator, sessionUserId, targetMachineId, subscriber, scopeKey]);

  const current = update?.scopeKey === scopeKey ? update : undefined;
  const scope: StepperScope = { operator, sessionUserId, machineId: targetMachineId, subscriber };
  const viewState = resolveViewState(scoped, scope, current?.state);

  useEffect(() => {
    if (!moveFocus.current) return;
    moveFocus.current = false;
    panelHeading.current?.focus();
  }, [viewState]);

  function transition(next: ProviderSetupState, focus = true) {
    current?.session.resetStep();
    moveFocus.current = focus;
    setScoped({ scope, state: next });
    if (next.view === "configure" && next.method === "subscription") {
      void current?.session.ensureSubscriber(next.client);
    }
  }

  const inlineFeedback = hasInlineFeedback(viewState, current?.state);
  const pairedMachine = machine && !isDefaultMachine(machine.machineId) ? machine : undefined;
  return (
    <section className="setup-step-section" aria-labelledby="ai-providers-heading">
      <header>
        <h2 id="ai-providers-heading">{machine ? `AI providers for ${machine.name}` : "Set up AI providers"}</h2>
        {pairedMachine ? (
          <small className="setup-hint">{pairedMachine.machineId}</small>
        ) : (
          <p className="setup-hint">Configure one or more AI providers with an API key or provider account.</p>
        )}
      </header>
      <SetupToolbar options={options} current={current} />
      {!inlineFeedback && <SetupFeedback state={current?.state} />}
      {current?.state.shared && (
        <ProviderContent
          current={current}
          viewState={viewState}
          headingRef={panelHeading}
          onSelectClient={client => {
            const access = subscriberAccess(current.state);
            transition(selectClient(client, current.state.shared, current.state.account, access));
          }}
          onSelectMethod={method => {
            const next = selectMethod(
              viewState, method, current.state.shared, current.state.account, subscriberAccess(current.state),
            );
            if (next !== viewState) transition(next, false);
          }}
          onBack={() => transition(resetToClientSelection())}
        />
      )}
    </section>
  );
}

function scopeIdentity(operator?: string, sessionUserId?: string, machineId?: string, subscriber?: string): string {
  return JSON.stringify([operator ?? "", sessionUserId ?? "", machineId ?? "", subscriber ?? ""]);
}

function resolveViewState(
  scoped: ScopedState | undefined,
  scope: StepperScope,
  state?: SetupState,
): ProviderSetupState {
  if (!state?.shared) return initialStepperState();
  const sameSession = scoped && !scopeChanged(scoped.scope, scope);
  const raw = sameSession ? scoped.state : initialStepperState();
  return reconcileStepperState(raw, state.shared, state.account, subscriberAccess(state));
}

function reconcileScoped(
  scoped: ScopedState | undefined,
  scope: StepperScope,
  state: SetupState,
): ScopedState | undefined {
  if (!scoped || scopeChanged(scoped.scope, scope)) return scoped;
  const next = reconcileStepperState(scoped.state, state.shared, state.account, subscriberAccess(state));
  return next === scoped.state ? scoped : { ...scoped, state: next };
}

function hasInlineFeedback(viewState: ProviderSetupState, state?: SetupState): boolean {
  return viewState.view === "configure" && state?.feedbackClient === viewState.client;
}

interface ProviderContentProps {
  current: SetupUpdate;
  viewState: ProviderSetupState;
  headingRef: React.RefObject<HTMLHeadingElement | null>;
  onSelectClient: (client: Client) => void;
  onSelectMethod: (method: AuthMethod) => void;
  onBack: () => void;
}

function ProviderContent({
  current, viewState, headingRef, onSelectClient, onSelectMethod, onBack,
}: ProviderContentProps) {
  const { session, state } = current;
  if (viewState.view === "list") {
    return (
      <ProviderGrid
        headingRef={headingRef}
        shared={state.shared}
        account={state.account}
        subscriberVerified={state.subscriberVerified}
        onSelectClient={onSelectClient}
      />
    );
  }
  const client = viewState.client;
  const shared = state.shared?.find(status => status.client === client);
  const account = state.account.find(status => status.client === client);
  return (
    <ProviderConfigPanel
      headingRef={headingRef}
      client={client}
      method={viewState.method}
      shared={shared}
      account={account}
      subscriber={subscriberAccess(state)}
      hasSubscriber={state.hasSubscriber}
      subscriberVerified={state.subscriberVerified}
      provisionedToken={state.provisionedToken}
      progress={state.active?.client === client ? state.active.progress : undefined}
      canEdit={state.active?.progress.phase !== "pending"}
      busy={Boolean(state.working)}
      feedback={state.feedbackClient === client && <SetupFeedback state={state} />}
      onSelectMethod={onSelectMethod}
      changeKey={(action, key) => void session.key(client, action, key)}
      changeSource={source => void session.source(client, source)}
      signIn={(action, input) => void session.native(client, action, input)}
      retrySubscriber={() => void session.ensureSubscriber(client)}
      onBack={onBack}
    />
  );
}

function SetupToolbar({ options, current }: { options: SetupOptions; current?: SetupUpdate }) {
  const { machine, backToMachines, sessionUserId, subscriber } = options;
  const paired = Boolean(machine && !isDefaultMachine(machine.machineId));
  const { state, session } = current ?? {};
  const busy = !state || Boolean(state.working);
  const pending = state?.active?.progress.phase === "pending";
  const hasSubscriber = state?.hasSubscriber ?? Boolean(subscriber);
  return (
    <div className="setup-actions">
      {paired && backToMachines && (
        <Button variant="secondary" onClick={backToMachines}>Back to machines</Button>
      )}
      <Button
        variant="secondary" disabled={pending} aria-disabled={busy} onClick={() => void session?.refresh()}
      >
        Refresh readiness
      </Button>
      {!sessionUserId && <LegacySetupControls options={options} hasSubscriber={hasSubscriber} />}
    </div>
  );
}

function LegacySetupControls({ options, hasSubscriber }: { options: SetupOptions; hasSubscriber: boolean }) {
  const subscriberActions = subscriberMenuActions(
    hasSubscriber,
    options.disconnectSubscriber,
    options.connectSubscriber,
    options.createInvite,
  );
  return (
    <>
      {subscriberActions.length > 0 && <Menu label="Subscriber access" actions={subscriberActions} />}
      {options.changeOperator && (
        <Button variant="secondary" onClick={options.changeOperator}>Change operator token</Button>
      )}
    </>
  );
}

function subscriberMenuActions(
  hasSubscriber: boolean,
  disconnectSubscriber?: () => void,
  connectSubscriber?: () => void,
  createInvite?: () => void,
) {
  const actions = [];
  if (hasSubscriber && disconnectSubscriber) {
    actions.push({ id: "disconnect", label: "Disconnect Forge subscriber", onSelect: disconnectSubscriber });
  } else if (!hasSubscriber && connectSubscriber) {
    actions.push({ id: "connect", label: "Connect Forge subscriber", onSelect: connectSubscriber });
  }
  if (createInvite) actions.push({ id: "invite", label: "Create subscriber invite", onSelect: createInvite });
  return actions;
}

function SetupFeedback({ state }: { state?: SetupState }) {
  return (
    <>
      {state?.working && <Alert tone="pending" title={state.working} />}
      {!state?.working && state?.notice && <Alert tone={state.notice.tone} title={state.notice.title} />}
      {state?.error && <Alert tone="error" title={state.error} />}
    </>
  );
}
