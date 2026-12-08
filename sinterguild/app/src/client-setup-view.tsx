import { Alert, Button } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { ClientSetupSession } from "./client-setup.js";
import type { SetupState } from "./client-setup.js";
import { clientLabels, readyClients } from "./client-status.js";
import type { Client } from "./client-status.js";
import type { Machine } from "./machine-api.js";
import { ClientCard } from "./setup-view.js";

/** Access and navigation handoffs for the default or selected machine's client setup. */
export interface SetupOptions {
  operator: string;
  subscriber?: string;
  onboarding: boolean;
  machine?: Machine;
  openMachines: () => void;
  createInvite: () => void;
  connectSubscriber: () => void;
  disconnectSubscriber: () => void;
  changeOperator: () => void;
  back: () => void;
}

const clients = Object.keys(clientLabels) as Client[];

interface SetupUpdate {
  options: SetupOptions;
  session: ClientSetupSession;
  state: SetupState;
}

/** Render client setup and cancel its updates when the screen or its scope changes. */
export function ClientSetup({ options }: { options: SetupOptions }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [update, setUpdate] = useState<SetupUpdate>();

  useEffect(() => {
    const { operator, subscriber, machine } = options;
    const session = new ClientSetupSession({ operator, subscriber, machineId: machine?.machineId }, state => {
      setUpdate({ options, session, state });
    });
    heading.current?.focus();
    void session.refresh();
    return () => session.dispose();
  }, [options]);

  const current = update?.options === options ? update : undefined;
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
      {!current?.state.feedbackClient && <SetupFeedback state={current?.state} />}
      {current?.state.shared && <ClientCards {...current} />}
    </main>
  );
}

function SetupActions({ options, current }: { options: SetupOptions; current?: SetupUpdate }) {
  const { machine, onboarding, back, openMachines, subscriber, disconnectSubscriber, connectSubscriber, createInvite, changeOperator } =
    options;
  const { state, session } = current ?? {};
  const ready = state && readyClients(state.shared ?? [], state.account).length > 0;
  const busy = !state || Boolean(state.working);
  const pending = state?.active?.progress.phase === "pending";
  return (
    <div className="setup-actions">
      {!machine && (
        <Button disabled={onboarding && (!ready || busy)} onClick={back}>
          {onboarding ? "Continue to chat sign-in" : "Back to chats"}
        </Button>
      )}
      <Button variant="secondary" onClick={openMachines}>{machine ? "Back to machines" : "Add a machine"}</Button>
      <Button
        variant="secondary" disabled={pending} aria-disabled={busy} onClick={() => void session?.refresh()}
      >
        Refresh readiness
      </Button>
      <Button variant="secondary" onClick={subscriber ? disconnectSubscriber : connectSubscriber}>
        {subscriber ? "Disconnect Forge subscriber" : "Connect Forge subscriber"}
      </Button>
      <Button variant="secondary" onClick={createInvite}>Create subscriber invite</Button>
      <Button variant="secondary" onClick={changeOperator}>Change operator token</Button>
    </div>
  );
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

function ClientCards({ session, state }: SetupUpdate) {
  return (
    <div className="setup-clients">
      {clients.map(client => (
        <ClientCard
          key={client}
          client={client}
          shared={state.shared?.find(status => status.client === client)}
          account={state.account.find(status => status.client === client)}
          progress={state.active?.client === client ? state.active.progress : undefined}
          hasSubscriber={state.subscriberVerified}
          canEdit={state.active?.progress.phase !== "pending"}
          busy={Boolean(state.working)}
          feedback={state.feedbackClient === client && <SetupFeedback state={state} />}
          changeKey={(action, key) => void session.key(client, action, key)}
          changeSource={source => void session.source(client, source)}
          signIn={action => void session.native(client, action)}
        />
      ))}
    </div>
  );
}
