/** Steps in the streamlined SinterGuild setup wizard. */
export type WizardStep = "forges" | "machines" | "providers";

/** Step identifiers rendered in the setup progress bar, including Step 1 admin creation when user auth is active. */
export type SetupBarStep = "admin" | WizardStep;

/** Visual state of one step in the wizard navigation bar. */
export type WizardStepState = "done" | "active" | "upcoming";

/** Metadata for a wizard step shown in the progress bar. */
export interface WizardStepMeta {
  id: WizardStep;
  number: 1 | 2 | 3;
  label: string;
}

/** Metadata for a step shown in the setup progress bar. */
export interface SetupBarStepMeta {
  id: SetupBarStep;
  number: 1 | 2 | 3 | 4;
  label: string;
}

/** Ordered steps of the post-auth setup wizard. */
export const wizardSteps: readonly WizardStepMeta[] = [
  { id: "forges", number: 1, label: "1. Forge connections" },
  { id: "machines", number: 2, label: "2. Machines" },
  { id: "providers", number: 3, label: "3. AI providers" },
];

const authWizardSteps: readonly SetupBarStepMeta[] = [
  { id: "admin", number: 1, label: "1. Admin account" },
  { id: "forges", number: 2, label: "2. Forge connections" },
  { id: "machines", number: 3, label: "3. Machines" },
  { id: "providers", number: 4, label: "4. AI providers" },
];

/** Return the ordered progress bar steps for browser-auth (4-step) or legacy token (3-step) setup. */
export function setupBarSteps(includeAdmin: boolean): readonly SetupBarStepMeta[] {
  return includeAdmin ? authWizardSteps : wizardSteps;
}

/** Compute the visual indicator for a step in the setup progress bar. */
export function setupBarStepState(
  step: SetupBarStep,
  active: SetupBarStep,
  progress: WizardProgress,
): WizardStepState {
  if (step === active) return "active";
  if (active === "admin") return "upcoming";
  if (step === "admin") return "done";
  return wizardStepState(step, active, progress);
}

/** Completion signals used to highlight wizard progress and primary CTAs. */
export interface WizardProgress {
  forgesConnected: number;
  machinesReady: number;
  providersReady: number;
}

/** Choose the starting wizard step from existing server state. */
export function initialWizardStep(hasForgeConnections: boolean, hasReadyMachine = false): WizardStep {
  if (!hasForgeConnections) return "forges";
  if (!hasReadyMachine) return "machines";
  return "providers";
}

/** Return the next step in the wizard, or undefined on the final step. */
export function nextWizardStep(step: WizardStep): WizardStep | undefined {
  if (step === "forges") return "machines";
  if (step === "machines") return "providers";
  return undefined;
}

/** Return the previous step in the wizard, or undefined on the first step. */
export function previousWizardStep(step: WizardStep): WizardStep | undefined {
  if (step === "providers") return "machines";
  if (step === "machines") return "forges";
  return undefined;
}

/** Compute the visual indicator for a step in the wizard header. */
export function wizardStepState(
  step: WizardStep,
  active: WizardStep,
  progress: WizardProgress,
): WizardStepState {
  if (step === active) return "active";
  if (step === "forges" && progress.forgesConnected > 0) return "done";
  if (step === "machines" && progress.machinesReady > 0) return "done";
  if (step === "providers" && progress.providersReady > 0) return "done";
  const order: Record<WizardStep, number> = { forges: 0, machines: 1, providers: 2 };
  return order[step] < order[active] ? "done" : "upcoming";
}
