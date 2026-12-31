import { ChatRequestError, defaultMachine, httpChat } from "../../../forge-chat/frontend/src/index.js";
import type { ChatMachine } from "../../../forge-chat/frontend/src/index.js";
import { canAccessAdmin } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { acceptChatSubscriber, chatMachines, chatReadiness, checkedCreate, selectChatMachine } from "./chat-machines.js";
import { chatNavigation } from "./chat-navigation.js";
import { listChatRepositories } from "./chat-repositories.js";
import type { ChatWorkspaceOptions } from "./chat-workspace.js";
import type { ClientStatus } from "./client-status.js";
import type { InviteRedemptionOptions } from "./invite-view.js";
import { isMachineReady, MachineAPI } from "./machine-api.js";
import type { Machine } from "./machine-api.js";
import { listConnections, managementTransport } from "./management.js";
import { SetupAPI, setupDenied, SetupError } from "./setup-api.js";
import { initialWizardStep } from "./setup-wizard-state.js";
import type { WizardStep } from "./setup-wizard-state.js";
import type { SetupWizardOptions } from "./setup-wizard.js";
import type { SignInOptions } from "./sign-in.js";

/** Views opened by the workspace and the data each needs to render. */
export type WorkspaceScreen =
  | { view: "sign-in"; options: SignInOptions }
  | { view: "setup"; options: SetupWizardOptions }
  | { view: "create-invite"; operator: string; back: () => void }
  | ({ view: "redeem-invite" } & InviteRedemptionOptions)
  | { view: "chats"; options: ChatWorkspaceOptions }
  | { view: "refreshing" };

/** Own the setup wizard, in-memory credentials, and chat workspace without dropping tokens between views. */
export class Workspace {
  private chatToken?: string;
  private machines: ChatMachine[] = [];
  private subscriber?: string;
  private refresh?: AbortController;
  private wizardStep: WizardStep = "forges";
  private selectedMachine?: Machine;

  constructor(
    private readonly show: (screen: WorkspaceScreen) => void,
    private readonly signedOut: () => void,
    private operator?: string,
    private readonly onSetupProgress?: () => void,
    private readonly session?: AuthSession,
  ) {}

  /** Open the chat bearer prompt in legacy token-only mode, or open session-authenticated chats directly. */
  signIn(): void {
    if (this.session) {
      this.openSessionChats();
      return;
    }
    this.prompt({
      label: "Chat service token",
      action: "Open chats",
      alternates: [{ label: "Setup", open: () => this.setup() }],
      open: async (token, signal) => {
        let machines: ChatMachine[];
        try {
          // The machine directory also accepts operator access. Require chat access here.
          const scope = AbortSignal.any([signal, AbortSignal.timeout(10_000)]);
          await httpChat({ baseURL: "/api/chat", token: () => token }).metadata(scope);
          machines = await chatMachines(token, signal);
        } catch (error) {
          if (error instanceof ChatRequestError && [401, 403].includes(error.status)) return false;
          throw error;
        }
        signal.throwIfAborted();
        this.machines = machines;
        this.chatToken = token;
        this.chats(token);
        return true;
      },
    });
  }

  /** Open chats immediately using the signed-in browser session cookie. */
  openSessionChats(): void {
    this.show({ view: "refreshing" });
    this.refresh?.abort();
    const refresh = this.refresh = new AbortController();
    void chatMachines(undefined, refresh.signal).catch(() => this.machines).then(machines => {
      if (refresh.signal.aborted) return;
      this.refresh = undefined;
      this.machines = machines;
      this.chats(undefined);
    });
  }

  /** Open the unified three-step setup wizard, prompting once for the operator token in legacy mode if needed. */
  setup(step?: WizardStep): void {
    if (this.session && !canAccessAdmin(this.session)) {
      this.openSessionChats();
      return;
    }
    if (step) {
      this.wizardStep = step;
      this.selectedMachine = undefined;
    }
    if (!this.session && !this.operator) {
      this.operatorSignIn(step);
      return;
    }
    this.showSetup();
  }

  private showSetup(): void {
    const canReturnToChats = Boolean(this.session || this.chatToken);
    if (this.session) {
      this.show({
        view: "setup",
        options: {
          step: this.wizardStep,
          selectedMachine: this.selectedMachine,
          sessionUserId: this.session.user.id,
          canReturnToChats,
          onStepChange: step => { this.wizardStep = step; this.showSetup(); },
          onSelectMachine: machine => { this.selectedMachine = machine; this.showSetup(); },
          onFinish: () => this.finishSetup(),
        },
      });
      return;
    }
    const operator = this.operator;
    if (!operator) {
      this.operatorSignIn();
      return;
    }
    const backToSetup = () => this.showSetup();
    this.show({
      view: "setup",
      options: {
        step: this.wizardStep,
        selectedMachine: this.selectedMachine,
        operator,
        subscriber: this.subscriber,
        canReturnToChats,
        onStepChange: step => { this.wizardStep = step; this.showSetup(); },
        onSelectMachine: machine => { this.selectedMachine = machine; this.showSetup(); },
        onForgeConnected: () => this.onSetupProgress?.(),
        onFinish: () => this.finishSetup(),
        createInvite: () => this.show({ view: "create-invite", operator, back: backToSetup }),
        connectSubscriber: machineId => this.subscriberSignIn(operator, "setup", backToSetup, machineId),
        bindSubscriber: token => { this.subscriber = token; },
        disconnectSubscriber: () => {
          this.subscriber = undefined;
          backToSetup();
        },
        changeOperator: () => this.operatorSignIn(this.wizardStep),
      },
    });
  }

  private finishSetup(): void {
    this.selectedMachine = undefined;
    if (!this.session) this.onSetupProgress?.();
    this.resumeChats();
  }

  private operatorSignIn(requestedStep?: WizardStep): void {
    this.prompt({
      label: "Management operator token",
      action: "Open setup",
      alternates: [{ label: "Back", open: () => this.operator ? this.showSetup() : this.resumeChats() }],
      open: async (token, signal) => {
        const connections = await listConnections(managementTransport(token), signal);
        if (!connections) return false;
        signal.throwIfAborted();
        this.operator = token;
        const hasMachine = connections.length > 0
          ? await new MachineAPI(token, signal).list(signal)
            .then(items => items.some(isMachineReady))
            .catch(error => error instanceof SetupError && error.status === 404)
          : false;
        this.wizardStep = requestedStep ?? initialWizardStep(connections.length > 0, hasMachine);
        this.selectedMachine = undefined;
        this.showSetup();
        return true;
      },
    });
  }

  private subscriberSignIn(bearer: string, origin: InviteRedemptionOptions["origin"], back: () => void, machineId?: string): void {
    const connect = (token: string) => {
      this.subscriber = token;
      back();
    };
    const redeem = () => {
      this.show({
        view: "redeem-invite", bearer, origin, connect,
        back: () => this.subscriberSignIn(bearer, origin, back, machineId),
      });
    };
    this.prompt({
      heading: "Connect Forge subscriber",
      label: "Forge subscriber token",
      description: "Enter your saved subscriber token or redeem an invite from your operator.",
      action: "Connect subscriber",
      alternates: [
        { label: "Redeem invite", open: redeem },
        { label: origin === "setup" ? "Back to setup" : "Back to chats", open: back },
      ],
      open: async (token, signal) => {
        const accepted = origin === "chat"
          ? await acceptChatSubscriber(bearer, token, this.subscriberMachines(), signal)
          : await acceptAccess(() => new SetupAPI(bearer, signal, machineId).listing(token));
        if (!accepted) return false;
        signal.throwIfAborted();
        connect(token);
        return true;
      },
    });
  }

  private resumeChats(): void {
    if (this.session) {
      this.openSessionChats();
      return;
    }
    const token = this.chatToken;
    if (!token) {
      this.signIn();
      return;
    }
    this.show({ view: "refreshing" });
    this.refresh?.abort();
    const refresh = this.refresh = new AbortController();
    void chatMachines(token, refresh.signal).catch(() => this.machines).then(machines => {
      if (refresh.signal.aborted) return;
      this.refresh = undefined;
      this.machines = machines;
      this.chats(token);
    });
  }

  private chats(token?: string): void {
    const subscriber = this.session ? undefined : this.subscriber;
    const includeDefault = this.machines.some(({ id }) => id === defaultMachine);
    const machineIds = this.machines.map(({ id }) => id).filter(id => id !== defaultMachine);
    const provider = this.session
      ? httpChat({ baseURL: "/api/chat", machineIds, includeDefault })
      : httpChat({
        baseURL: "/api/chat", token: () => token ?? "", subscriberToken: () => subscriber ?? "", machineIds, includeDefault,
      });
    const actions = this.session ? [] : [
      { label: "Setup", open: () => this.setup() },
      { label: subscriber ? "Disconnect Forge subscriber" : "Connect Forge subscriber", open: () => this.toggleSubscriber(token ?? "") },
      { label: "Sign out", open: () => { this.dispose(); this.signedOut(); } },
    ];
    this.show({ view: "chats", options: {
      provider: { ...provider, create: checkedCreate(provider, token, subscriber, this.machines) },
      loadRepositories: signal => listChatRepositories(token, signal),
      machines: {
        choices: this.machines,
        readiness: (id, signal) => chatReadiness(token, id, signal, subscriber),
        selectMachine: (input, signal) => selectChatMachine(token, subscriber, input, signal),
      },
      actions,
    } });
  }

  private subscriberMachines(): string[] {
    const address = chatNavigation.current();
    return [address?.machineId ?? defaultMachine, ...this.machines.map(({ id }) => id)];
  }

  private toggleSubscriber(token: string): void {
    if (this.subscriber) {
      this.subscriber = undefined;
      this.resumeChats();
    } else {
      this.subscriberSignIn(token, "chat", () => this.resumeChats());
    }
  }

  /** Clear in-memory access and cancel any pending directory refresh. */
  dispose(): void {
    this.refresh?.abort();
    this.chatToken = this.operator = this.subscriber = undefined;
    this.machines = [];
    this.selectedMachine = undefined;
  }

  private prompt(options: SignInOptions): void {
    this.show({ view: "sign-in", options });
  }
}

async function acceptAccess(action: () => Promise<ClientStatus[]>): Promise<boolean> {
  try {
    await action();
    return true;
  } catch (error) {
    if (setupDenied(error)) return false;
    throw error;
  }
}
