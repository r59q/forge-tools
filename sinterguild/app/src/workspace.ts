import { ChatRequestError, defaultMachine, httpChat } from "../../../forge-chat/frontend/src/index.js";
import type { ChatMachine } from "../../../forge-chat/frontend/src/index.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { canAccessAdmin } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";
import { acceptChatSubscriber, chatMachines, chatReadiness, checkedCreate } from "./chat-machines.js";
import { chatNavigation } from "./chat-navigation.js";
import type { ChatWorkspaceOptions } from "./chat-workspace.js";
import type { SetupOptions } from "./client-setup-view.js";
import type { ClientStatus } from "./client-status.js";
import type { InviteRedemptionOptions } from "./invite-view.js";
import type { Machine } from "./machine-api.js";
import type { MachineOptions } from "./machine-view.js";
import { listConnections, managementTransport } from "./management.js";
import { SetupAPI, setupDenied } from "./setup-api.js";
import type { SignInOptions } from "./sign-in.js";

/** Views opened by the workspace and the data each needs to render. */
export type WorkspaceScreen =
  | { view: "sign-in"; options: SignInOptions }
  | { view: "client-setup"; options: SetupOptions }
  | { view: "machines"; options: MachineOptions }
  | { view: "create-invite"; operator: string; back: () => void }
  | ({ view: "redeem-invite" } & InviteRedemptionOptions)
  | { view: "chats"; options: ChatWorkspaceOptions }
  | { view: "refreshing" };

/** Own client setup and chat navigation for the selected repositories. */
export class Workspace {
  private chatToken?: string;
  private machines: ChatMachine[] = [];
  private subscriber?: string;
  private refresh?: AbortController;

  constructor(
    private readonly show: (screen: WorkspaceScreen) => void,
    private readonly repositories: readonly RepositoryIdentity[],
    private readonly signedOut: () => void,
    private operator?: string,
    private readonly repositorySetup?: () => void,
    private readonly session?: AuthSession,
  ) {}

  /** Open the chat bearer prompt in legacy token-only mode, or open session-authenticated chats directly. */
  signIn(): void {
    if (this.session) {
      this.openSessionChats();
      return;
    }
    const alternates = [{ label: "Set up agent clients", open: () => this.setup() }];
    if (this.repositorySetup) alternates.push({ label: "Back to repository setup", open: this.repositorySetup });
    this.prompt({
      label: "Chat service token",
      description: this.repositorySetup
        ? "Connect a subscriber or open existing chats. To create a repository chat, complete repository setup first."
        : undefined,
      action: "Open chats",
      alternates,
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

  /** Open operator or admin client setup for the existing repository selection. */
  setup(onboarding = false): void {
    if (this.session && !canAccessAdmin(this.session)) {
      this.openSessionChats();
      return;
    }
    this.openClientSetup(onboarding);
  }

  private openClientSetup(onboarding: boolean, machine?: Machine): void {
    if (this.session) {
      if (!canAccessAdmin(this.session)) {
        this.openSessionChats();
        return;
      }
      this.show({ view: "client-setup", options: {
        sessionUserId: this.session.user.id,
        onboarding,
        machine,
        openMachines: () => this.openMachines(undefined, onboarding),
        back: () => this.openSessionChats(),
      } });
      return;
    }
    const operator = this.operator;
    if (!operator) {
      this.operatorSignIn(onboarding, machine);
      return;
    }
    const backToSetup = () => this.openClientSetup(onboarding, machine);
    this.show({ view: "client-setup", options: {
      operator, subscriber: this.subscriber, onboarding, machine,
      openMachines: () => this.openMachines(operator, onboarding),
      createInvite: () => this.show({ view: "create-invite", operator, back: backToSetup }),
      connectSubscriber: () => this.subscriberSignIn(operator, "setup", backToSetup, machine?.machineId),
      bindSubscriber: token => {
        this.subscriber = token;
      },
      disconnectSubscriber: () => {
        this.subscriber = undefined;
        backToSetup();
      },
      changeOperator: () => this.operatorSignIn(onboarding, machine),
      back: () => this.resumeChats(),
    } });
  }

  private openMachines(operator: string | undefined, onboarding: boolean): void {
    if (this.session && !canAccessAdmin(this.session)) {
      this.openSessionChats();
      return;
    }
    this.show({ view: "machines", options: {
      operator, back: () => this.setup(onboarding), openSetup: machine => this.openClientSetup(onboarding, machine),
    } });
  }

  private operatorSignIn(onboarding: boolean, machine?: Machine): void {
    this.prompt({
      label: "Management operator token",
      action: "Open client setup",
      alternates: [{ label: "Back", open: () => this.operator ? this.openClientSetup(onboarding, machine) : this.resumeChats() }],
      open: async (token, signal) => {
        if (!await listConnections(managementTransport(token), signal)) return false;
        signal.throwIfAborted();
        this.operator = token;
        this.openClientSetup(onboarding, machine);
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
        { label: origin === "setup" ? "Back to client setup" : "Back to chats", open: back },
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
    const machineIds = this.machines.map(({ id }) => id).filter(id => id !== defaultMachine);
    const provider = this.session
      ? httpChat({ baseURL: "/api/chat", machineIds })
      : httpChat({ baseURL: "/api/chat", token: () => token ?? "", subscriberToken: () => subscriber ?? "", machineIds });
    const actions = this.session ? [] : [
      { label: "Set up agent clients", open: () => this.setup() },
      { label: subscriber ? "Disconnect Forge subscriber" : "Connect Forge subscriber", open: () => this.toggleSubscriber(token ?? "") },
      { label: "Sign out", open: () => { this.dispose(); this.signedOut(); } },
    ];
    this.show({ view: "chats", options: {
      provider: { ...provider, create: checkedCreate(provider, token, subscriber, this.machines) },
      repositories: this.repositories,
      machines: { choices: this.machines, readiness: (id, signal) => chatReadiness(token, id, signal, subscriber) },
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
