import { button, element, field, submit } from "../../../forge-chat/frontend/src/dom.js";
import { createSubscriberInvite, redeemSubscriberInvite } from "./invite-api.js";

interface InviteForm {
  heading: string;
  label: string;
  hint?: string;
  pattern?: string;
  action: string;
  back: { label: string; open: () => void };
  error: string;
  send: (value: string, signal: AbortSignal) => Promise<string>;
  result: InviteResult;
}

interface InviteResult {
  heading: string;
  hint: string;
  label: string;
  copy: string;
  action: string;
  finish: (secret: string) => void;
}

/** Prompt for a subscriber ID and display the invite code for private delivery. */
export function mountInviteCreation(root: HTMLElement, operator: string, back: () => void): () => void {
  return mountInviteForm(root, {
    heading: "Invite a Forge subscriber",
    label: "Stable subscriber ID",
    hint: "Use 1–64 letters, numbers, underscores, or hyphens.",
    pattern: "[A-Za-z0-9_\\-]{1,64}",
    action: "Create invite",
    back: { label: "Back to client setup", open: back },
    error: "Could not create the invite. Check operator access and whether the subscriber ID is available.",
    send: (id, signal) => createSubscriberInvite(operator, id, signal),
    result: {
      heading: "Subscriber invite created",
      hint: "Share this code privately with the subscriber. It expires in 10 minutes and can be used once.",
      label: "Invite code",
      copy: "Copy invite code",
      action: "Back to client setup",
      finish: back,
    },
  });
}

/** Redeem an invite and let the recipient save their token before connecting. */
export function mountInviteRedemption(
  root: HTMLElement, bearer: string, origin: "chat" | "setup", connect: (token: string) => void, back: () => void,
): () => void {
  return mountInviteForm(root, {
    heading: "Redeem Forge subscriber invite",
    label: "Invite code",
    action: "Redeem invite",
    back: { label: "Back to subscriber connection", open: back },
    error: "Could not redeem the invite. Check your access and the code, or ask your operator for a new invite.",
    send: (code, signal) => redeemSubscriberInvite(bearer, origin, code, signal),
    result: {
      heading: "Save your Forge subscriber token",
      hint: "Save this token privately so you can reconnect later. It is shown only once.",
      label: "Forge subscriber token",
      copy: "Copy subscriber token",
      action: origin === "chat" ? "Continue to chats" : "Continue to client setup",
      finish: connect,
    },
  });
}

function mountInviteForm(root: HTMLElement, options: InviteForm): () => void {
  const scope = new AbortController();
  const input = element("input", "");
  input.type = options.pattern ? "text" : "password";
  if (options.pattern) input.pattern = options.pattern;
  input.required = true;
  input.autocomplete = "off";
  input.autocapitalize = "none";
  input.spellcheck = false;
  const send = submit(options.action);
  const back = button(options.back.label, options.back.open);
  const error = element("p", "chat-error");
  error.setAttribute("role", "alert");
  const form = element("form", "sign-in", element("h1", "", options.heading));
  form.autocomplete = "off";
  if (options.hint) form.append(element("p", "", options.hint));
  form.append(field(options.label, input), send, error, back);
  let revealed: HTMLInputElement | undefined;
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const value = input.value.trim();
    if (send.disabled || !value || scope.signal.aborted) return;
    send.disabled = back.disabled = input.disabled = true;
    if (input.type === "password") input.value = "";
    error.textContent = "";
    try {
      const secret = await options.send(value, scope.signal);
      if (!scope.signal.aborted) revealed = showSecret(root, options.result, secret, scope.signal);
    } catch {
      if (scope.signal.aborted) return;
      error.textContent = options.error;
      send.disabled = back.disabled = input.disabled = false;
      input.focus();
    }
  });
  root.replaceChildren(form);
  input.focus();
  return () => {
    scope.abort();
    input.value = "";
    if (revealed) revealed.value = "";
  };
}

function showSecret(root: HTMLElement, result: InviteResult, secret: string, signal: AbortSignal): HTMLInputElement {
  const input = element("input", "");
  input.readOnly = true;
  input.autocomplete = "off";
  input.spellcheck = false;
  input.value = secret;
  const status = element("p", "copy-status");
  status.setAttribute("role", "status");
  const copy = button(result.copy, () => void copySecret(input, status, signal));
  const finish = button(result.action, () => result.finish(input.value), "primary");
  const heading = element("h1", "", result.heading);
  heading.tabIndex = -1;
  root.replaceChildren(element("section", "sign-in", heading, element("p", "", result.hint),
    field(result.label, input), copy, status, finish));
  heading.focus();
  return input;
}

async function copySecret(input: HTMLInputElement, status: HTMLElement, signal: AbortSignal): Promise<void> {
  try {
    await navigator.clipboard.writeText(input.value);
    if (!signal.aborted) status.textContent = "Copied to clipboard.";
  } catch {
    if (signal.aborted) return;
    input.focus();
    input.select();
    status.textContent = "Clipboard unavailable. Copy the selected text manually.";
  }
}
