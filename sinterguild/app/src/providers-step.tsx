import { Alert, Button, SelectField } from "@r59q/sinterguild-ui/source";
import { useEffect, useState } from "react";
import { ClientSetup } from "./client-setup-view.js";
import type { SetupOptions } from "./client-setup-view.js";
import { defaultMachineId, isMachineReady, MachineAPI } from "./machine-api.js";
import type { Machine } from "./machine-api.js";
import { SetupError } from "./setup-api.js";

/** Props for step 3 of the setup wizard: configuring AI providers on active machines. */
export interface ProvidersStepProps extends Omit<SetupOptions, "machine" | "backToMachines"> {
  selectedMachine?: Machine;
  onSelectMachine: (machine?: Machine) => void;
  onGoToMachines: () => void;
}

type MachineLoad =
  | { state: "loading" | "failed" }
  | { state: "ready"; machines: Machine[] };

const legacyDefaultMachine: Machine = {
  machineId: defaultMachineId,
  name: "Configured Agents",
  state: "configured",
};

/** Resolve active machines and render AI provider setup for the chosen machine. */
export function ProvidersStep({
  selectedMachine,
  onSelectMachine,
  onGoToMachines,
  operator,
  ...setupOptions
}: ProvidersStepProps) {
  const [attempt, reload] = useState(0);
  const [loaded, setLoaded] = useState<MachineLoad>({ state: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    setLoaded({ state: "loading" });
    void new MachineAPI(operator, controller.signal).list(controller.signal).then(all => {
      if (!controller.signal.aborted) {
        setLoaded({ state: "ready", machines: all.filter(isMachineReady) });
      }
    }).catch(error => {
      if (controller.signal.aborted) return;
      if (error instanceof SetupError && error.status === 404) {
        setLoaded({ state: "ready", machines: [legacyDefaultMachine] });
      } else {
        setLoaded({ state: "failed" });
      }
    });
    return () => controller.abort();
  }, [operator, attempt]);

  if (loaded.state === "loading") {
    return <Alert tone="pending" title="Checking available machines…" />;
  }
  if (loaded.state !== "ready") {
    return (
      <section className="setup-step-section">
        <Alert tone="error" title="Could not load available machines." />
        <div className="setup-actions">
          <Button variant="secondary" onClick={() => reload(count => count + 1)}>Reload machines</Button>
          <Button variant="secondary" onClick={onGoToMachines}>Back to machines</Button>
        </div>
      </section>
    );
  }
  const available = mergeSelectedMachine(loaded.machines, selectedMachine);
  if (!available.length) return <NoReadyMachines onGoToMachines={onGoToMachines} />;

  const active = available.find(m => m.machineId === selectedMachine?.machineId) ?? available[0]!;
  return (
    <div className="setup-step-section">
      {available.length > 1 && (
        <MachinePicker machines={available} active={active} onSelect={onSelectMachine} />
      )}
      <ClientSetup options={{ ...setupOptions, operator, machine: active, backToMachines: onGoToMachines }} />
    </div>
  );
}

function NoReadyMachines({ onGoToMachines }: { onGoToMachines: () => void }) {
  return (
    <section className="setup-step-section" aria-labelledby="no-machines-heading">
      <h2 id="no-machines-heading">Set up AI providers</h2>
      <Alert title="Add a machine first to configure AI providers.">
        <p>
          AI provider credentials live on each machine. Add the built-in server or connect an external machine in
          Step 2 first.
        </p>
      </Alert>
      <div className="setup-actions">
        <Button onClick={onGoToMachines}>Go to Machines</Button>
      </div>
    </section>
  );
}

function MachinePicker({ machines, active, onSelect }: {
  machines: readonly Machine[];
  active: Machine;
  onSelect: (machine: Machine) => void;
}) {
  return (
    <div className="machine-picker-row">
      <SelectField
        label="Machine"
        value={active.machineId}
        onChange={event => {
          const next = machines.find(m => m.machineId === event.target.value);
          if (next) onSelect(next);
        }}
      >
        {machines.map(machine => (
          <option key={machine.machineId} value={machine.machineId}>
            {machine.name}{machine.machineId !== defaultMachineId ? ` · ${machine.machineId}` : ""}
          </option>
        ))}
      </SelectField>
    </div>
  );
}

function mergeSelectedMachine(ready: Machine[], selected?: Machine): Machine[] {
  if (!selected || ready.some(machine => machine.machineId === selected.machineId)) return ready;
  return [selected, ...ready];
}
