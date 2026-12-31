import { Button } from "@r59q/sinterguild-ui/source";
import { useCallback, useEffect, useRef, useState } from "react";
import { ForgeConnectionsStep } from "./forge-connections-step.js";
import { isDefaultMachine } from "./machine-api.js";
import type { Machine } from "./machine-api.js";
import { MachineSetup } from "./machine-view.js";
import { ProvidersStep } from "./providers-step.js";
import {
  nextWizardStep,
  previousWizardStep,
  setupBarSteps,
  setupBarStepState,
} from "./setup-wizard-state.js";
import type { SetupBarStep, WizardProgress, WizardStep } from "./setup-wizard-state.js";

/** Access and callbacks for the unified three-step SinterGuild setup wizard. */
export interface SetupWizardOptions {
  step: WizardStep;
  selectedMachine?: Machine;
  operator?: string;
  sessionUserId?: string;
  subscriber?: string;
  canReturnToChats: boolean;
  onStepChange: (step: WizardStep) => void;
  onSelectMachine: (machine?: Machine) => void;
  onForgeConnected?: () => void;
  onFinish: () => void;
  createInvite?: () => void;
  connectSubscriber?: (machineId?: string) => void;
  bindSubscriber?: (token: string) => void;
  disconnectSubscriber?: () => void;
  changeOperator?: () => void;
}

const stepLabels: Record<WizardStep, string> = {
  forges: "Forge connections",
  machines: "Machines",
  providers: "AI providers",
};

/** Guide operators linearly through Forge connections -> Machines -> AI providers -> SinterGuild. */
export function SetupWizard({ options }: { options: SetupWizardOptions }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { step, selectedMachine, onStepChange, onSelectMachine, onForgeConnected } = options;
  const [progress, setProgress] = useState<WizardProgress>({
    forgesConnected: step === "forges" ? 0 : 1,
    machinesReady: step === "providers" ? 1 : 0,
    providersReady: 0,
  });

  useEffect(() => {
    heading.current?.focus();
  }, [step, selectedMachine?.machineId]);

  const setForgesConnected = useCallback((count: number) => {
    if (count > 0) onForgeConnected?.();
    setProgress(prev => prev.forgesConnected === count ? prev : { ...prev, forgesConnected: count });
  }, [onForgeConnected]);
  const setMachinesReady = useCallback((count: number) => {
    setProgress(prev => prev.machinesReady === count ? prev : { ...prev, machinesReady: count });
  }, []);
  const setProvidersReady = useCallback((count: number) => {
    setProgress(prev => prev.providersReady === count ? prev : { ...prev, providersReady: count });
  }, []);

  function goToStep(next: WizardStep) {
    if (next !== "providers") onSelectMachine(undefined);
    onStepChange(next);
  }

  function openMachineProviders(machine: Machine) {
    onSelectMachine(machine);
    onStepChange("providers");
  }

  return (
    <main className="client-setup-screen">
      <header className="wizard-header">
        <div className="setup-card-header">
          <h1 className="sg-focus" ref={heading} tabIndex={-1}>SinterGuild setup</h1>
          {options.canReturnToChats && (
            <Button variant="secondary" onClick={options.onFinish}>Back to chats</Button>
          )}
        </div>
        <WizardStepBar active={step} includeAdmin={Boolean(options.sessionUserId)} progress={progress} onSelect={goToStep} />
      </header>
      <WizardBody
        step={step}
        options={options}
        selectedMachine={selectedMachine}
        onSelectMachine={onSelectMachine}
        onOpenMachineProviders={openMachineProviders}
        onGoToMachines={() => goToStep("machines")}
        onForgesChange={setForgesConnected}
        onMachinesChange={setMachinesReady}
        onProvidersChange={setProvidersReady}
      />
      <WizardFooter step={step} progress={progress} onNavigate={goToStep} onFinish={options.onFinish} />
    </main>
  );
}

/** Render the setup wizard step bar for both Step 1 admin creation and post-auth setup. */
export function WizardStepBar({
  active,
  includeAdmin = false,
  progress,
  onSelect,
}: {
  active: SetupBarStep;
  includeAdmin?: boolean;
  progress: WizardProgress;
  onSelect?: (step: WizardStep) => void;
}) {
  const steps = setupBarSteps(includeAdmin);
  return (
    <nav aria-label="Setup steps">
      <ol className="setup-steps">
        {steps.map(({ id, label }) => {
          const state = setupBarStepState(id, active, progress);
          const interactive = Boolean(onSelect && id !== "admin" && active !== "admin");
          return (
            <li key={id}>
              <button
                type="button"
                className="sg-focus setup-step setup-step-button"
                data-state={state}
                aria-current={id === active ? "step" : undefined}
                disabled={!interactive}
                onClick={() => {
                  if (interactive && id !== "admin") onSelect?.(id);
                }}
              >
                {label}
              </button>
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

interface WizardBodyProps {
  step: WizardStep;
  options: SetupWizardOptions;
  selectedMachine?: Machine;
  onSelectMachine: (machine?: Machine) => void;
  onOpenMachineProviders: (machine: Machine) => void;
  onGoToMachines: () => void;
  onForgesChange: (count: number) => void;
  onMachinesChange: (count: number) => void;
  onProvidersChange: (count: number) => void;
}

function WizardBody({
  step,
  options,
  selectedMachine,
  onSelectMachine,
  onOpenMachineProviders,
  onGoToMachines,
  onForgesChange,
  onMachinesChange,
  onProvidersChange,
}: WizardBodyProps) {
  if (step === "forges") {
    return <ForgeConnectionsStep operator={options.operator} onConnectionsChange={onForgesChange} />;
  }
  if (step === "machines") {
    return (
      <MachineSetup
        options={{
          operator: options.operator,
          openSetup: onOpenMachineProviders,
          onMachinesChange,
        }}
      />
    );
  }
  const subscriberMachineId = selectedMachine && !isDefaultMachine(selectedMachine.machineId)
    ? selectedMachine.machineId
    : undefined;
  return (
    <ProvidersStep
      selectedMachine={selectedMachine}
      onSelectMachine={onSelectMachine}
      onGoToMachines={onGoToMachines}
      operator={options.operator}
      sessionUserId={options.sessionUserId}
      subscriber={options.subscriber}
      createInvite={options.createInvite}
      connectSubscriber={options.connectSubscriber
        ? () => options.connectSubscriber?.(subscriberMachineId)
        : undefined}
      bindSubscriber={options.bindSubscriber}
      disconnectSubscriber={options.disconnectSubscriber}
      changeOperator={options.changeOperator}
      onReadyChange={onProvidersChange}
    />
  );
}

function WizardFooter({ step, progress, onNavigate, onFinish }: {
  step: WizardStep;
  progress: WizardProgress;
  onNavigate: (step: WizardStep) => void;
  onFinish: () => void;
}) {
  const prev = previousWizardStep(step);
  const next = nextWizardStep(step);
  const nextReady = (step === "forges" && progress.forgesConnected > 0)
    || (step === "machines" && progress.machinesReady > 0);
  return (
    <footer className="wizard-footer">
      <div>
        {prev && (
          <Button variant="secondary" onClick={() => onNavigate(prev)}>
            Back: {stepLabels[prev]}
          </Button>
        )}
      </div>
      <div>
        {next ? (
          <Button variant={nextReady ? "primary" : "secondary"} onClick={() => onNavigate(next)}>
            Next: {stepLabels[next]}
          </Button>
        ) : (
          <Button variant="primary" onClick={onFinish}>Open SinterGuild</Button>
        )}
      </div>
    </footer>
  );
}
