import { Alert, Badge, Button, Card, Dialog, StatusBadge, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { defaultMachineId, isDefaultMachine, isMachineReady } from "./machine-api.js";
import type { Machine } from "./machine-api.js";
import { MachineForm } from "./machine-form.js";
import { MachineInstructions } from "./machine-instructions.js";
import { MachineProvidersCard } from "./machine-providers-card.js";
import { canRetry, machineDisplayState, MachineSetupSession } from "./machine-setup.js";
import type { MachineDisplayState, MachineSetupState, PairingNotice } from "./machine-setup.js";
import { machineSpecBadges } from "./machine-specs.js";

/** Operator access and navigation for machine management inside the setup wizard. */
export interface MachineOptions {
  operator?: string;
  openSetup: (machine: Machine) => void;
  onMachinesChange?: (readyCount: number) => void;
}

const connection = {
  configured: ["success", "Built-in", "Runs on this deployment. Configure its AI providers in Step 3."],
  waiting: ["pending", "Waiting for machine", "Start the worker and wait for it to authenticate."],
  connecting: ["pending", "Connecting", "Enrollment succeeded. Waiting for the machine to finish starting up and connect."],
  expired: ["error", "Pairing expired", "Retry to generate a fresh enrollment code."],
  offline: ["error", "Disconnected", "Check the worker service and network, or retry to pair it again."],
  connected: ["success", "Connected", "Configure its AI providers in Step 3."],
  revoked: ["neutral", "Pairing revoked", "Add a new machine to pair a replacement."],
  unknown: ["neutral", "Status unavailable"],
} as const;

const pending = {
  create: "Generating instructions…",
  enable_default: "Adding built-in server…",
  retry: "Retrying pairing…",
  revoke: "Removing machine…",
};

interface Update {
  operator?: string;
  session: MachineSetupSession;
  state?: MachineSetupState;
}

/** Render machine management (explicit built-in server addition + external pairing). */
export function MachineSetup({ options }: { options: MachineOptions }) {
  const callbacks = useRef({ onMachinesChange: options.onMachinesChange });
  callbacks.current = { onMachinesChange: options.onMachinesChange };
  const [update, setUpdate] = useState<Update>();
  const { operator } = options;

  useEffect(() => {
    const session = new MachineSetupSession(operator, state => {
      setUpdate({ operator, session, state });
      callbacks.current.onMachinesChange?.(state.machines.filter(isMachineReady).length);
    });
    setUpdate({ operator, session });
    void session.refresh();
    return () => session.dispose();
  }, [operator]);

  const { session, state } = (update?.operator === operator ? update : undefined) ?? {};
  return (
    <section className="setup-step-section" aria-labelledby="machines-heading">
      <header>
        <h2 id="machines-heading">Add machines</h2>
        <p className="setup-hint">
          Add at least one machine to run agents and check out repositories—either the built-in server in this
          deployment or an external paired machine.
        </p>
      </header>
      <div className="machine-layout">
        <MachineControls operator={operator} session={session} state={state} />
        <MachineDirectory operator={operator} state={state} session={session} openSetup={options.openSetup} />
      </div>
    </section>
  );
}

function MachineControls({ operator, session, state }: {
  operator?: string;
  session?: MachineSetupSession;
  state?: MachineSetupState;
}) {
  const hasBuiltIn = Boolean(state?.machines.some(machine => machine.machineId === defaultMachineId));
  return (
    <div className="machine-stack">
      {session && !hasBuiltIn && <BuiltInMachineForm working={state?.working} session={session} />}
      {session && <MachineForm operator={operator} working={state?.working} session={session} />}
      <MachineControlsFeedback state={state} />
    </div>
  );
}

function MachineControlsFeedback({ state }: { state?: MachineSetupState }) {
  if (!state) return null;
  const result = state.enrollment;
  return (
    <>
      {state.working && <Alert tone="pending" title={pending[state.working]} />}
      {state.error && <Alert tone="error" title={state.error} />}
      {result && <MachineInstructions key={result.material.machineId} {...result} />}
      {!result && state.notice && <PairingFeedback notice={state.notice} />}
    </>
  );
}

function BuiltInMachineForm({ session, working }: {
  session: MachineSetupSession;
  working?: MachineSetupState["working"];
}) {
  const [name, setName] = useState("Built-in server");
  const [error, setError] = useState("");
  const busy = Boolean(working);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const trimmed = name.trim();
    if (!trimmed || [...trimmed].length > 80 || /\p{Cc}/u.test(name)) {
      setError("Enter a machine name of 1–80 characters without control characters.");
      return;
    }
    await session.enableDefault(trimmed);
  }

  return (
    <Card>
      <form className="grid gap-4" autoComplete="off" onSubmit={submit}>
        <h3 className="text-base font-semibold tracking-tight">Add built-in server</h3>
        <p className="setup-hint">
          Use the agents and checkouts services running inside this deployment. Has checkout access to all connected
          forges.
        </p>
        <TextField
          label="Built-in server name"
          value={name}
          required
          readOnly={busy}
          error={error}
          onChange={event => {
            setName(event.target.value);
            setError("");
          }}
        />
        <div className="setup-actions">
          <Button type="submit" pending={working === "enable_default"} pendingLabel="Adding…" aria-disabled={busy}>
            Add built-in server
          </Button>
        </div>
      </form>
    </Card>
  );
}

function PairingFeedback({ notice }: { notice: PairingNotice }) {
  if (notice.state === "connected") {
    return (
      <Alert tone="success" title={`${notice.name} connected`}>
        <p>Pairing is complete. Choose Open client setup or continue to Step 3 to configure AI providers.</p>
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
  operator?: string;
  state?: MachineSetupState;
  session?: MachineSetupSession;
  openSetup: MachineOptions["openSetup"];
}

function MachineDirectory({ operator, state, session, openSetup }: DirectoryProps) {
  return (
    <section className="machine-stack" aria-labelledby="machine-connections">
      <h2 id="machine-connections">Machine connections</h2>
      <DirectoryFeedback state={state} />
      {session && state?.machines.map(machine => (
        <MachineRow
          key={machine.machineId}
          operator={operator}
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
  operator?: string;
  machine: Machine;
  displayState: MachineDisplayState;
  checked: boolean;
  busy: boolean;
  session: MachineSetupSession;
  openSetup: MachineOptions["openSetup"];
}

function MachineCheckoutAccess({ builtIn, connectionIds }: { builtIn: boolean; connectionIds?: readonly string[] }) {
  if (builtIn) return <p>Checkout access: All connected forges</p>;
  if (connectionIds === undefined) return null;
  const summary = connectionIds.length
    ? `Checkout access: ${connectionIds.join(", ")}`
    : "Checkout access: None (cannot check out repositories)";
  return <p>{summary}</p>;
}

function MachineSpecChips({ specs }: { specs: Machine["specs"] }) {
  const items = machineSpecBadges(specs);
  if (!items.length) return null;
  return (
    <ul className="machine-specs" aria-label="Hardware specs">
      {items.map(item => (
        <li key={item}>
          <Badge variant="secondary" className="font-medium">{item}</Badge>
        </li>
      ))}
    </ul>
  );
}

function MachineRow({ operator, machine, displayState, checked, busy, session, openSetup }: RowProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { machineId, name, state, connectionIds, specs } = machine;
  const builtIn = isDefaultMachine(machineId);
  const [tone, label, detail] = connection[displayState];
  return (
    <Card role="region" className="machine-row" aria-labelledby={`machine-${machineId}`}>
      <header className="grid gap-0.5">
        <h3 id={`machine-${machineId}`} className="sg-focus text-base font-semibold tracking-tight" ref={heading} tabIndex={-1}>{name}</h3>
        <small className="text-xs text-muted-foreground">{builtIn ? "Built-in deployment server" : machineId}</small>
      </header>
      <div role="status"><StatusBadge tone={tone}>{label}</StatusBadge></div>
      <MachineSpecChips specs={specs} />
      {detail && <p className="text-sm text-muted-foreground">{detail}</p>}
      <MachineCheckoutAccess builtIn={builtIn} connectionIds={connectionIds} />
      {checked && isMachineReady(machine) && (
        <MachineProvidersCard operator={operator} machineId={machineId} />
      )}
      {state !== "revoked" && (
        <div className="setup-actions">
          {checked && isMachineReady(machine) && (
            <Button aria-disabled={busy} onClick={() => {
              const selected = session.connectedMachine(machineId);
              if (selected) openSetup(selected);
            }}>Open client setup</Button>
          )}
          {canRetry(machine) && (
            <Button variant="secondary" aria-disabled={busy} onClick={() => void session.retry(machineId)}>Retry pairing</Button>
          )}
          <Dialog
            trigger={<Button variant="destructive" disabled={busy}>{builtIn ? "Remove machine" : "Revoke pairing"}</Button>}
            title={builtIn ? `Remove ${name}?` : `Revoke pairing for ${name}?`}
            description={builtIn
              ? `${name} will be disabled for new chats until you add it again.`
              : `Machine ${machineId} will disconnect and lose checkout access. Pair it again to reconnect.`}
            destructiveAction={{
              label: builtIn ? "Remove machine" : "Revoke pairing",
              run: () => void session.revoke(machineId),
              focusAfter: heading,
            }}
          />
        </div>
      )}
    </Card>
  );
}
