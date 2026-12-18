import { Alert, Button, Dialog, StatusBadge } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { Machine } from "./machine-api.js";
import { MachineForm } from "./machine-form.js";
import { MachineInstructions } from "./machine-instructions.js";
import { canRetry, machineDisplayState, MachineSetupSession } from "./machine-setup.js";
import type { MachineDisplayState, MachineSetupState, PairingNotice } from "./machine-setup.js";

/** Operator access and navigation for machine pairing. */
export interface MachineOptions {
  operator?: string;
  back: () => void;
  openSetup: (machine: Machine) => void;
}

const connection = {
  waiting: ["pending", "Waiting for machine", "Start the worker and wait for it to authenticate."],
  connecting: ["pending", "Connecting", "Enrollment succeeded. Waiting for the machine to finish starting up and connect."],
  expired: ["error", "Pairing expired", "Retry to generate a fresh enrollment code."],
  offline: ["error", "Disconnected", "Check the worker service and network, or retry to pair it again."],
  connected: ["success", "Connected", "Check client readiness in this machine’s client setup."],
  revoked: ["neutral", "Pairing revoked", "Add a new machine to pair a replacement."],
  unknown: ["neutral", "Status unavailable"],
} as const;

const pending = {
  create: "Generating instructions…",
  retry: "Retrying pairing…",
  revoke: "Revoking pairing…",
};

interface Update {
  operator?: string;
  session: MachineSetupSession;
  state?: MachineSetupState;
}

/** Render the operator's machine pairings and cancel pending work on exit. */
export function MachineSetup({ options }: { options: MachineOptions }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [update, setUpdate] = useState<Update>();
  const { operator } = options;

  useEffect(() => {
    const session = new MachineSetupSession(operator, state => setUpdate({ operator, session, state }));
    setUpdate({ operator, session });
    heading.current?.focus();
    void session.refresh();
    return () => session.dispose();
  }, [operator]);

  const { session, state } = (update?.operator === operator ? update : undefined) ?? {};
  const result = state?.enrollment;
  return (
    <main className="client-setup-screen">
      <header>
        <h1 className="sg-focus" ref={heading} tabIndex={-1}>Add a machine</h1>
      </header>
      <div className="setup-actions">
        <Button variant="secondary" onClick={options.back}>Back to client setup</Button>
      </div>
      <div className="machine-layout">
        <div className="machine-stack">
          {session && <MachineForm operator={operator} working={state?.working} session={session} />}
          {state?.working && <Alert tone="pending" title={pending[state.working]} />}
          {state?.error && <Alert tone="error" title={state.error} />}
          {result && <MachineInstructions key={result.material.machineId} {...result} />}
          {!result && state?.notice && <PairingFeedback notice={state.notice} />}
        </div>
        <MachineDirectory state={state} session={session} openSetup={options.openSetup} />
      </div>
    </main>
  );
}

function PairingFeedback({ notice }: { notice: PairingNotice }) {
  if (notice.state === "connected") {
    return (
      <Alert tone="success" title={`${notice.name} connected`}>
        <p>Pairing is complete. Choose Open client setup in Machine connections to configure agent clients.</p>
      </Alert>
    );
  }
  return (
    <Alert tone="pending" title={`Enrollment succeeded for ${notice.name}`}>
      <p>
        The enrollment code was accepted and cleared from this page. Waiting for the machine to finish starting up
        (for example, pulling container images) and connect.
      </p>
      <p>Keep this page open until it connects, or use Retry pairing if setup failed on the machine.</p>
    </Alert>
  );
}

interface DirectoryProps {
  state?: MachineSetupState;
  session?: MachineSetupSession;
  openSetup: MachineOptions["openSetup"];
}

function MachineDirectory({ state, session, openSetup }: DirectoryProps) {
  return (
    <section className="machine-stack" aria-labelledby="machine-connections">
      <h2 id="machine-connections">Machine connections</h2>
      <DirectoryFeedback state={state} />
      {session && state?.machines.map(machine => (
        <MachineRow
          key={machine.machineId}
          machine={machine}
          displayState={machineDisplayState(machine, state)}
          checked={state.checked}
          busy={Boolean(state.working)}
          session={session}
          openSetup={openSetup}
        />
      ))}
    </section>
  );
}

function DirectoryFeedback({ state }: { state?: MachineSetupState }) {
  if (state?.listError) return <Alert tone="error" title={state.listError} />;
  if (!state?.checked) return <Alert tone="pending" title="Checking machine status…" />;
  if (!state.machines.length) return <Alert title="No machines have been added." />;
  return null;
}

interface RowProps {
  machine: Machine;
  displayState: MachineDisplayState;
  checked: boolean;
  busy: boolean;
  session: MachineSetupSession;
  openSetup: MachineOptions["openSetup"];
}

function MachineRow({ machine, displayState, checked, busy, session, openSetup }: RowProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { machineId, name, state, connectionIds } = machine;
  const [tone, label, detail] = connection[displayState];
  return (
    <section className="machine-row client-card" aria-labelledby={`machine-${machineId}`}>
      <header>
        <h3 id={`machine-${machineId}`} className="sg-focus" ref={heading} tabIndex={-1}>{name}</h3>
        <small>{machineId}</small>
      </header>
      <div role="status"><StatusBadge tone={tone}>{label}</StatusBadge></div>
      {detail && <p>{detail}</p>}
      {connectionIds !== undefined && (
        <p>
          {connectionIds.length
            ? `Checkout access: ${connectionIds.join(", ")}`
            : "Checkout access: None (cannot check out repositories)"}
        </p>
      )}
      {state !== "revoked" && (
        <div className="setup-actions">
          {checked && state === "connected" && (
            <Button aria-disabled={busy} onClick={() => {
              const selected = session.connectedMachine(machineId);
              if (selected) openSetup(selected);
            }}>Open client setup</Button>
          )}
          {canRetry(machine) && (
            <Button variant="secondary" aria-disabled={busy} onClick={() => void session.retry(machineId)}>Retry pairing</Button>
          )}
          <Dialog
            trigger={<Button variant="destructive" disabled={busy}>Revoke pairing</Button>}
            title={`Revoke pairing for ${name}?`}
            description={`Machine ${machineId} will disconnect and lose checkout access. Pair it again to reconnect.`}
            destructiveAction={{ label: "Revoke pairing", run: () => void session.revoke(machineId), focusAfter: heading }}
          />
        </div>
      )}
    </section>
  );
}
