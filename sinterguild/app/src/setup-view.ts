import { billingMethod } from "../../../forge-chat/frontend/src/index.js";
import { button, element, field, submit } from "../../../forge-chat/frontend/src/dom.js";
import { clientLabels } from "./client-status.js";
import type { Client, ClientStatus } from "./client-status.js";
import type { SignInProgress } from "./setup-api.js";

interface ClientCard {
  client: Client;
  shared?: ClientStatus;
  account?: ClientStatus;
  progress?: SignInProgress;
  hasSubscriber: boolean;
  canEdit: boolean;
  key: (action: "verify" | "save" | "remove", key?: string) => void;
  source: (source: "saved" | "environment") => void;
  native: (action?: "start" | "cancel" | "sign-out") => void;
}

/** Render a client status card and its supported setup actions. */
export function clientCard(options: ClientCard): HTMLElement {
  const { client, shared, account } = options;
  const title = element("h2", "", clientLabels[client]);
  const card = element("section", "client-card", title);
  title.id = `client-${client}`;
  card.setAttribute("aria-labelledby", title.id);
  if (!shared && !account) {
    card.append(element("p", "", "Unavailable"));
    return card;
  }
  card.append(statusLine("Shared", shared));
  if (account?.canSignIn) card.append(statusLine("Account", account));
  card.append(element("p", "", `Deployment API key ${(shared ?? account)?.deploymentKey ? "configured" : "not configured"}`));
  card.append(keyControls(options), nativeControls(options));
  return card;
}

function statusLine(label: string, status?: ClientStatus): HTMLElement {
  const states = { ready: "Ready", needs_setup: "Needs setup", needs_attention: "Needs attention" };
  if (!status) return element("p", "", `${label} · Unavailable`);
  const method = status.source ? billingMethod(status.source) : "No credential method selected";
  return element("p", "", `${label} · ${states[status.state]} · ${method}`);
}

function keyControls({ client, shared, canEdit, key, source }: ClientCard): HTMLElement {
  if (!shared?.canSaveKey) return element("p", "", "API key setup is unavailable.");
  if (!canEdit) return element("div", "");
  const input = element("input", "");
  input.type = "password";
  input.autocomplete = "off";
  input.spellcheck = false;
  input.required = true;
  const verify = submit("Verify API key");
  const save = submit("Save or replace API key");
  const form = element("form", "client-key", field(`${clientLabels[client]} API key`, input), verify, save);
  form.autocomplete = "off";
  form.addEventListener("submit", event => {
    event.preventDefault();
    const value = input.value.trim();
    input.value = "";
    if (value) key(event.submitter === verify ? "verify" : "save", value);
  });
  const controls = element("div", "client-controls", form, button("Remove saved API key", () => key("remove")));
  if (shared.deploymentKey && shared.source !== "environment") {
    controls.append(button("Use deployment API key", () => source("environment")));
  }
  if (shared.source === "environment") controls.append(button("Use saved API key", () => source("saved")));
  return controls;
}

function nativeControls({ client, shared, account, progress, hasSubscriber, canEdit, native }: ClientCard): HTMLElement {
  if (!(account ?? shared)?.canSignIn) {
    const fallback = shared?.canSaveKey ? " Set up an API key above." : "";
    const reason = {
      gemini: "This deployment has no private Google sign-in channel.",
      claude: "Claude subscription sign-in requires a private terminal running Claude Code. Assisted sign-in is unavailable here.",
      codex: "Codex device sign-in is unavailable on this deployment.",
    };
    return element("p", "", reason[client] + fallback);
  }
  if (!hasSubscriber) return element("p", "", "Connect a Forge subscriber to use provider account sign-in.");
  const controls = element("div", "client-controls");
  if (progress?.phase === "pending") {
    return pendingControls(progress, native);
  } else if (canEdit) {
    if (account?.state === "ready" && account.source === "account") {
      controls.append(button("Sign out of provider account", () => native("sign-out")));
    } else {
      controls.append(button(progress ? "Retry provider sign-in" : "Start provider sign-in", () => native("start")));
    }
  }
  return controls;
}

function pendingControls(progress: SignInProgress, native: ClientCard["native"]): HTMLElement {
  const controls = element("div", "client-controls");
  if (progress.instruction) controls.append(element("p", "native-instruction", progress.instruction));
  controls.append(button("Check sign-in", () => native()), button("Cancel sign-in", () => native("cancel")));
  return controls;
}
