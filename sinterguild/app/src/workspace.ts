import { ChatRequestError, defaultMachine, httpChat, mountChat } from "../../../forge-chat/frontend/src/index.js";
import { button, element } from "../../../forge-chat/frontend/src/dom.js";
import type { ChatMachine } from "../../../forge-chat/frontend/src/index.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { acceptChatSubscriber, chatMachines, chatReadiness, checkedCreate } from "./chat-machines.js";
import { chatNavigation } from "./chat-navigation.js";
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
  | { view: "legacy"; mount: (root: HTMLElement) => () => void }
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
  ) {}

  /** Open the chat bearer prompt with a link to client setup. */
  signIn(): void {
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

  /** Open operator setup for the existing repository selection. */
  setup(onboarding = false): void {
    this.openClientSetup(onboarding);
  }

  private openClientSetup(onboarding: boolean, machine?: Machine): void {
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
      disconnectSubscriber: () => {
        this.subscriber = undefined;
        backToSetup();
      },
      changeOperator: () => this.operatorSignIn(onboarding, machine),
      back: () => this.resumeChats(),
    } });
  }

  private openMachines(operator: string, onboarding: boolean): void {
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

  private chats(token: string): void {
    this.mount(root => this.mountChats(root, token));
  }

  private mountChats(root: HTMLElement, token: string): () => void {
    const subscriber = this.subscriber;
    const machineIds = this.machines.map(({ id }) => id).filter(id => id !== defaultMachine);
    const provider = httpChat({ baseURL: "/api/chat", token: () => token, subscriberToken: () => subscriber ?? "", machineIds });
    const guarded = { ...provider, create: checkedCreate(provider, token, subscriber) };
    const actions = element("div", "app-actions",
      button("Set up agent clients", () => this.setup(), "open-setup"),
      this.subscriberAction(token),
      button("Sign out", () => {
        this.dispose();
        this.signedOut();
      }, "sign-out"),
    );
    const host = element("div", "chat-host");
    root.replaceChildren(actions, host);
    return mountChat(host, guarded, {
      repositories: this.repositories,
      machines: { choices: this.machines, readiness: (id, signal) => chatReadiness(token, id, signal, subscriber) },
      navigation: chatNavigation,
    });
  }

  private subscriberMachines(): string[] {
    const address = chatNavigation.current();
    return [address?.machineId ?? defaultMachine, ...this.machines.map(({ id }) => id)];
  }

  private subscriberAction(token: string): HTMLButtonElement {
    const label = this.subscriber ? "Disconnect Forge subscriber" : "Connect Forge subscriber";
    return button(label, () => {
      if (this.subscriber) {
        this.subscriber = undefined;
        this.resumeChats();
      } else {
        this.subscriberSignIn(token, "chat", () => this.resumeChats());
      }
    }, "subscriber");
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

  private mount(mount: (root: HTMLElement) => () => void): void {
    this.show({ view: "legacy", mount });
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
