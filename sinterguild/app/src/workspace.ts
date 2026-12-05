import { ChatRequestError, httpChat, mountChat } from "../../../forge-chat/frontend/src/index.js";
import type { ChatProvider, NewAgent } from "../../../forge-chat/frontend/src/index.js";
import type { RepositoryIdentity } from "../../connection/src/repository-picker.js";
import { mountClientSetup } from "./client-setup.js";
import { readyClients } from "./client-status.js";
import type { ClientStatus } from "./client-status.js";
import { mountInviteCreation, mountInviteRedemption } from "./invite-view.js";
import type { Machine } from "./machine-api.js";
import { mountMachines } from "./machine-view.js";
import { listConnections, managementTransport } from "./management.js";
import { SetupAPI, setupDenied } from "./setup-api.js";
import { mountSignIn } from "./sign-in.js";

const stale = "This client or billing method is no longer ready. Reopen client setup to refresh readiness.";

/** Own client setup and chat navigation for the selected repositories. */
export class Workspace {
  private chatToken?: string;
  private subscriber?: string;
  private leave?: () => void;

  constructor(
    private readonly root: HTMLElement,
    private readonly repositories: readonly RepositoryIdentity[],
    private operator?: string,
    private readonly repositorySetup?: () => void,
  ) {}

  /** Open the chat bearer prompt with a link to client setup. */
  signIn(): void {
    this.clearView();
    const alternates = [{ label: "Set up agent clients", open: () => this.setup() }];
    if (this.repositorySetup) alternates.push({ label: "Back to repository setup", open: this.repositorySetup });
    mountSignIn(this.root, {
      label: "Chat service token",
      description: this.repositorySetup
        ? "Connect a subscriber or open existing chats. To create a repository chat, complete repository setup first."
        : undefined,
      action: "Open chats",
      alternates,
      open: async token => {
        try {
          await httpChat({ baseURL: "/api/chat", token: () => token }).metadata(AbortSignal.timeout(10_000));
        } catch (error) {
          if (error instanceof ChatRequestError && [401, 403].includes(error.status)) return false;
          throw error;
        }
        this.chatToken = token;
        await this.chats(token);
        return true;
      },
    });
  }

  /** Open operator setup for the existing repository selection. */
  setup(onboarding = false): void {
    this.openClientSetup(onboarding);
  }

  private openClientSetup(onboarding: boolean, machine?: Machine): void {
    this.clearView();
    const operator = this.operator;
    if (!operator) {
      this.operatorSignIn(onboarding);
      return;
    }
    const backToSetup = () => this.openClientSetup(onboarding, machine);
    this.leave = mountClientSetup(this.root, {
      operator, subscriber: this.subscriber, onboarding, machine,
      openMachines: () => this.openMachines(operator, onboarding),
      createInvite: () => {
        this.clearView();
        this.leave = mountInviteCreation(this.root, operator, backToSetup);
      },
      connectSubscriber: () => this.subscriberSignIn(operator, "setup", backToSetup, machine?.machineId),
      disconnectSubscriber: () => {
        this.subscriber = undefined;
        backToSetup();
      },
      changeOperator: () => this.operatorSignIn(onboarding),
      back: () => this.resumeChats(),
    });
  }

  private openMachines(operator: string, onboarding: boolean): void {
    this.clearView();
    this.leave = mountMachines(this.root, {
      operator, back: () => this.setup(onboarding), openSetup: machine => this.openClientSetup(onboarding, machine),
    });
  }

  private operatorSignIn(onboarding: boolean): void {
    this.clearView();
    mountSignIn(this.root, {
      label: "Management operator token",
      action: "Open client setup",
      alternates: [{ label: "Back", open: () => this.operator ? this.setup(onboarding) : this.resumeChats() }],
      open: async token => {
        if (!await listConnections(managementTransport(token))) return false;
        this.operator = token;
        this.setup(onboarding);
        return true;
      },
    });
  }

  private subscriberSignIn(bearer: string, origin: "chat" | "setup", back: () => void, machineId?: string): void {
    this.clearView();
    const connect = (token: string) => {
      this.subscriber = token;
      back();
    };
    const redeem = () => {
      const returnToSignIn = () => this.subscriberSignIn(bearer, origin, back, machineId);
      this.leave = mountInviteRedemption(this.root, bearer, origin, connect, returnToSignIn);
    };
    mountSignIn(this.root, {
      heading: "Connect Forge subscriber",
      label: "Forge subscriber token",
      description: "Enter your saved subscriber token or redeem an invite from your operator.",
      action: "Connect subscriber",
      alternates: [
        { label: "Redeem invite", open: redeem },
        { label: origin === "setup" ? "Back to client setup" : "Back to chats", open: back },
      ],
      open: async token => {
        if (!await acceptAccess(() => new SetupAPI(bearer, undefined, machineId).listing(token))) return false;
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
    this.clearView();
    this.root.textContent = "Refreshing client readiness…";
    void this.chats(token);
  }

  private async chats(token: string): Promise<void> {
    const api = new SetupAPI(token);
    const shared = await api.listing().catch(() => undefined);
    const subscriber = this.subscriber;
    const account = subscriber ? await api.listing(subscriber).catch(() => undefined) : [];
    const validatedSubscriber = account ? subscriber : undefined;
    const provider = httpChat({ baseURL: "/api/chat", token: () => token, subscriberToken: () => validatedSubscriber ?? "" });
    const guarded = { ...provider, create: checkedCreate(provider, api, validatedSubscriber) };
    const template = document.querySelector<HTMLTemplateElement>("#chat-layout")!;
    const layout = template.content.cloneNode(true) as DocumentFragment;
    if (!shared || !account) {
      layout.querySelector(".readiness-error")!.textContent =
        "Some client readiness checks failed. Open client setup to check access and refresh.";
    }
    layout.querySelector(".open-setup")!.addEventListener("click", () => this.setup());
    this.subscriberAction(layout, token);
    layout.querySelector(".sign-out")!.addEventListener("click", () => {
      this.chatToken = this.operator = this.subscriber = undefined;
      this.signIn();
    });
    this.leave = mountChat(layout.querySelector<HTMLElement>(".chat-host")!, guarded, {
      repositories: this.repositories, clients: readyClients(shared ?? [], account ?? []),
    });
    this.root.replaceChildren(layout);
  }

  private subscriberAction(layout: DocumentFragment, token: string): void {
    const button = layout.querySelector<HTMLButtonElement>(".subscriber")!;
    button.textContent = this.subscriber ? "Disconnect Forge subscriber" : "Connect Forge subscriber";
    button.addEventListener("click", () => {
      if (this.subscriber) {
        this.subscriber = undefined;
        this.resumeChats();
      } else {
        this.subscriberSignIn(token, "chat", () => this.resumeChats());
      }
    });
  }

  private clearView(): void {
    this.leave?.();
    this.leave = undefined;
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

function checkedCreate(provider: ChatProvider, api: SetupAPI, subscriber?: string): ChatProvider["create"] {
  return async (spec: NewAgent, signal) => {
    const account = spec.credentialSource === "account";
    const statuses = await api.listing(account ? subscriber : undefined, signal).catch(() => []);
    const choices = account ? readyClients([], statuses) : readyClients(statuses, []);
    if (!choices.some(({ client, credentialSource }) => client === spec.client && credentialSource === spec.credentialSource)) {
      throw new Error(stale);
    }
    try {
      return await provider.create(spec, signal);
    } catch (error) {
      if (error instanceof ChatRequestError && [403, 409, 412, 422].includes(error.status)) throw new Error(stale);
      throw error;
    }
  };
}
