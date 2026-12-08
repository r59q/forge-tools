import { button, element, field } from "../../../forge-chat/frontend/src/dom.js";
import { copyValue } from "./copy-value.js";
import type { MachineEnrollment } from "./machine-api.js";

/** Render private, copyable setup material as text. */
export function machineInstructions(
  enrollment: MachineEnrollment, name: string, origin: string, signal: AbortSignal,
): HTMLElement {
  const { instructions, expiresAt, enrollmentCode } = enrollment;
  const result = element("section", "machine-instructions", element("h2", "", `Pair ${name}`));
  if (instructions) {
    result.append(element("h3", "", "Prerequisites"),
      element("ul", "", ...instructions.prerequisites.map(item => element("li", "", item))),
      element("p", "", "On the machine, save the Compose file as compose.yaml in its own directory. Run the commands from that directory."),
      copyField("Compose file", instructions.compose, signal, true),
      copyField("Commands", instructions.commands, signal, true));
  } else {
    result.append(element("p", "", "This service did not supply a Compose file or commands. Use your worker’s setup instructions."));
  }
  const expiry = new Date(expiresAt).toLocaleTimeString(undefined, { timeZoneName: "short" });
  result.append(copyField("SinterGuild URL", instructions?.sinterGuildUrl ?? origin, signal),
    element("p", "", `Enter this single-use code in the worker’s private enrollment prompt before ${expiry}.`),
    copyField("Enrollment code", enrollmentCode, signal));
  return result;
}

function copyField(label: string, value: string, signal: AbortSignal, multiline = false): HTMLElement {
  const input = multiline ? element("textarea", "") : element("input", "");
  input.readOnly = true;
  input.autocomplete = "off";
  input.spellcheck = false;
  input.value = value;
  signal.addEventListener("abort", () => { input.value = ""; }, { once: true });
  const status = element("span", "copy-status");
  status.setAttribute("role", "status");
  const copy = button(`Copy ${label.toLowerCase()}`, async () => {
    const feedback = await copyValue(input, signal);
    if (feedback) status.textContent = feedback.message;
  });
  return element("div", "machine-copy", field(label, input), copy, status);
}
