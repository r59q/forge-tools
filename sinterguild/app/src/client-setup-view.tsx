import { Alert, Button, Menu } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { ClientSetupSession, subscriberAccess } from "./client-setup.js";
import type { SetupState } from "./client-setup.js";
import { readyClients } from "./client-status.js";
import type { Client } from "./client-status.js";
import type { Machine } from "./machine-api.js";
import {
  initialStepperState,
  reconcileStepperState,
  resetToClientSelection,
  scopeChanged,
  selectClient,
  selectMethod,
  stepBack,
} from "./setup-stepper.js";
import type { AuthMethod, SetupStep, StepperScope, StepperState } from "./setup-stepper.js";
import { ClientSelectionStep, CompleteSetupStep, MethodSelectionStep } from "./setup-view.js";

/** Access and navigation handoffs for the default or selected machine's client setup. */
export interface SetupOptions {
  operator?: string;
  sessionUserId?: string;
  subscriber?: string;
  onboarding: boolean;
  machine?: Machine;
  openMachines: () => void;
  createInvite?: () => void;
  connectSubscriber?: () => void;
  bindSubscriber?: (token: string) => void;
  disconnectSubscriber?: () => void;
  changeOperator?: () => void;
  back: () => void;
}

interface SetupUpdate {
  options: SetupOptions;
  session: ClientSetupSession;
  state: SetupState;
}

interface ScopedStepper {
  options: SetupOptions;
  scope: StepperScope;
  state: StepperState;
}

const stepperSteps: { step: SetupStep; label: string }[] = [
  { step: 1, label: "1. Choose client" },
  { step: 2, label: "2. Choose method" },
  { step: 3, label: "3. Complete setup" },
];

/** Render guided three-step client setup and cancel updates when the step or scope changes. */
export function ClientSetup({ options }: { options: SetupOptions }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const stepHeading = useRef<HTMLHeadingElement>(null);
  const moveStepFocus = useRef(false);
  const [update, setUpdate] = useState<SetupUpdate>();
  const [scopedStepper, setScopedStepper] = useState<ScopedStepper>();

  useEffect(() => {
    const { operator, sessionUserId, subscriber, machine, bindSubscriber } = options;
    const effectScope: StepperScope = { operator, sessionUserId, machineId: machine?.machineId, subscriber };
    const session = new ClientSetupSession(
      { operator, sessionUserId, subscriber, machineId: machine?.machineId, bindSubscriber },
      state => {
      setUpdate({ options, session, state });
      if (state.shared) {
        setScopedStepper(prev => reconcileScopedStepper(prev, options, effectScope, state));
      }
    });
    moveStepFocus.current = false;
    heading.current?.focus();
    void session.refresh();
    return () => session.dispose();
  }, [options]);

  const current = update?.options === options ? update : undefined;
  const scope: StepperScope = {
    operator: options.operator,
    sessionUserId: options.sessionUserId,
    machineId: options.machine?.machineId,
    subscriber: options.subscriber,
  };
  const stepper = resolveStepper(scopedStepper, options, scope, current?.state);

  useEffect(() => {
    if (!moveStepFocus.current) return;
    moveStepFocus.current = false;
    stepHeading.current?.focus();
  }, [stepper.step, stepper.client, stepper.method]);

  function transition(next: StepperState) {
    current?.session.resetStep();
    moveStepFocus.current = true;
    setScopedStepper({ options, scope, state: next });
    if (next.step === 3 && next.method === "subscription" && next.client) {
      void current?.session.ensureSubscriber(next.client);
    }
  }

  const inlineFeedback = hasInlineFeedback(stepper, current?.state);
  const { machine } = options;
  return (
    <main className="client-setup-screen">
      <header>
        <h1 className="sg-focus" ref={heading} tabIndex={-1}>Set up agent clients</h1>
        {machine && (
          <>
            <p>Client readiness for {machine.name}</p>
            <small>{machine.machineId}</small>
          </>
        )}
      </header>
      <SetupActions options={options} current={current} />
      {!inlineFeedback && <SetupFeedback state={current?.state} />}
      {current?.state.shared && (
        <>
          <StepperNav active={stepper.step} />
          <ActiveStep
            current={current}
            stepper={stepper}
            headingRef={stepHeading}
            onSelectClient={client => transition(selectClient(client, current.state.shared, current.state.account))}
            onSelectMethod={method => {
              const next = selectMethod(
                stepper, method, current.state.shared, current.state.account, subscriberAccess(current.state),
              );
              if (next !== stepper) transition(next);
            }}
            onBack={() => transition(stepBack(stepper))}
            onReset={() => transition(resetToClientSelection())}
          />
        </>
      )}
    </main>
  );
}

function StepperNav({ active }: { active: SetupStep }) {
  return (
    <nav aria-label="Client setup steps">
      <ol className="setup-steps">
        {stepperSteps.map(({ step, label }) => {
          const state = stepState(step, active);
          return (
            <li key={step} className="setup-step" data-state={state} aria-current={step === active ? "step" : undefined}>
              {label}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

function stepState(step: SetupStep, active: SetupStep): "done" | "active" | "upcoming" {
  if (step === active) return "active";
  return step < active ? "done" : "upcoming";
}

function resolveStepper(
  scoped: ScopedStepper | undefined,
  options: SetupOptions,
  scope: StepperScope,
  state?: SetupState,
): StepperState {
  if (!state?.shared) return initialStepperState();
  const sameSession = scoped && scoped.options === options && !scopeChanged(scoped.scope, scope);
  const raw = sameSession ? scoped.state : initialStepperState();
  return reconcileStepperState(raw, state.shared, state.account, subscriberAccess(state));
}

function reconcileScopedStepper(
  scoped: ScopedStepper | undefined,
  options: SetupOptions,
  scope: StepperScope,
  state: SetupState,
): ScopedStepper | undefined {
  if (!scoped || scoped.options !== options || scopeChanged(scoped.scope, scope)) return scoped;
  const next = reconcileStepperState(scoped.state, state.shared, state.account, subscriberAccess(state));
  return next === scoped.state ? scoped : { ...scoped, state: next };
}

function hasInlineFeedback(stepper: StepperState, state?: SetupState): boolean {
  return stepper.step === 3 && Boolean(stepper.client) && state?.feedbackClient === stepper.client;
}

interface ActiveStepProps {
  current: SetupUpdate;
  stepper: StepperState;
  headingRef: React.RefObject<HTMLHeadingElement | null>;
  onSelectClient: (client: Client) => void;
  onSelectMethod: (method: AuthMethod) => void;
  onBack: () => void;
  onReset: () => void;
}

function ActiveStep({ current, stepper, headingRef, onSelectClient, onSelectMethod, onBack, onReset }: ActiveStepProps) {
  const { session, state } = current;
  if (stepper.step === 1 || !stepper.client) {
    return (
      <ClientSelectionStep
        headingRef={headingRef}
        shared={state.shared}
        account={state.account}
        subscriberVerified={state.subscriberVerified}
        onSelectClient={onSelectClient}
      />
    );
  }
  const client = stepper.client;
  const shared = state.shared?.find(status => status.client === client);
  const account = state.account.find(status => status.client === client);
  if (stepper.step === 2 || !stepper.method) {
    return (
      <MethodSelectionStep
        headingRef={headingRef}
        client={client}
        shared={shared}
        account={account}
        subscriber={subscriberAccess(state)}
        busy={Boolean(state.working)}
        onSelectMethod={onSelectMethod}
        onBack={onBack}
      />
    );
  }
  return (
    <CompleteSetupStep
      headingRef={headingRef}
      client={client}
      method={stepper.method}
      shared={shared}
      account={account}
      hasSubscriber={state.hasSubscriber}
      subscriberVerified={state.subscriberVerified}
      provisionedToken={state.provisionedToken}
      progress={state.active?.client === client ? state.active.progress : undefined}
      canEdit={state.active?.progress.phase !== "pending"}
      busy={Boolean(state.working)}
      feedback={state.feedbackClient === client && <SetupFeedback state={state} />}
      changeKey={(action, key) => void session.key(client, action, key)}
      changeSource={source => void session.source(client, source)}
      signIn={action => void session.native(client, action)}
      retrySubscriber={() => void session.ensureSubscriber(client)}
      onBack={onBack}
      onReset={onReset}
    />
  );
}

function SetupActions({ options, current }: { options: SetupOptions; current?: SetupUpdate }) {
  const { machine, onboarding, sessionUserId, back, openMachines, subscriber } = options;
  const { state, session } = current ?? {};
  const ready = Boolean(state && readyClients(state.shared ?? [], state.account).length > 0);
  const busy = !state || Boolean(state.working);
  const pending = state?.active?.progress.phase === "pending";
  const hasSubscriber = state?.hasSubscriber ?? Boolean(subscriber);
  return (
    <div className="setup-actions">
      {!machine && (
        <Button disabled={onboarding && (!ready || busy)} onClick={back}>
          {setupBackLabel(onboarding, Boolean(sessionUserId))}
        </Button>
      )}
      <Button variant="secondary" onClick={openMachines}>{machine ? "Back to machines" : "Add a machine"}</Button>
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

function setupBackLabel(onboarding: boolean, sessionMode: boolean): string {
  if (!onboarding) return "Back to chats";
  return sessionMode ? "Continue to chats" : "Continue to chat sign-in";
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
