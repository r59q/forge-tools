import { button as actionButton, element } from "../../../forge-chat/frontend/src/dom.js";

interface SignInOptions {
  label: string;
  action: string;
  open: (token: string) => Promise<boolean>;
  heading?: string;
  description?: string;
  alternates?: readonly { label: string; open: () => void }[];
}

/** Prompt for a token and leave the form in place when authentication fails. */
export function mountSignIn(root: HTMLElement, options: SignInOptions): void {
  const template = document.querySelector<HTMLTemplateElement>("#sign-in")!;
  const form = template.content.querySelector("form")!.cloneNode(true) as HTMLFormElement;
  const token = form.querySelector("input")!;
  const button = form.querySelector("button")!;
  const error = form.querySelector('[role="alert"]')!;
  const heading = form.querySelector("h1")!;
  form.querySelector("label span")!.textContent = options.label;
  if (options.heading) heading.textContent = options.heading;
  if (options.description) heading.after(element("p", "", options.description));
  button.textContent = options.action;
  const alternates = options.alternates?.map(({ label, open }) => actionButton(label, open)) ?? [];
  form.append(...alternates);
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const value = token.value.trim();
    if (button.disabled || !value) return;
    button.disabled = true;
    alternates.forEach(alternate => { alternate.disabled = true; });
    token.value = "";
    error.textContent = "";
    try {
      if (await options.open(value)) return;
      error.textContent = "The service did not accept this token.";
    } catch {
      error.textContent = "Could not reach the service. Try again.";
    }
    button.disabled = false;
    alternates.forEach(alternate => { alternate.disabled = false; });
    token.focus();
  });
  root.replaceChildren(form);
  token.focus();
}
