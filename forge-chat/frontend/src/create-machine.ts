import { button, element, field, option } from "./dom.js";
import type { ChatOptions, ChatReadiness } from "./types.js";

export function machineField(
  machines: NonNullable<ChatOptions["machines"]>, signal: AbortSignal, show: (readiness: ChatReadiness) => void,
) {
  const choices = machines.choices.map(({ id, label }) => option(id, label));
  if (choices.length !== 1) choices.unshift(option("", "Choose a machine"));
  const control = element("select", "", ...choices);
  const status = element("p", "muted");
  status.setAttribute("role", "status");
  let pending: AbortController | undefined;
  const report = (readiness: ChatReadiness) => {
    status.textContent = readiness.message;
    show(readiness);
  };
  const load = () => {
    pending?.abort();
    const machineId = control.value;
    if (!machineId) {
      report({ clients: [], message: "Choose a machine to check client readiness." });
      return;
    }
    report({ clients: [], message: "Checking client readiness…" });
    const request = new AbortController();
    pending = request;
    const scope = AbortSignal.any([signal, request.signal]);
    void machines.readiness(machineId, scope).then(result => {
      if (!scope.aborted) report(result);
    }).catch(() => {
      if (!scope.aborted) report({ clients: [], message: "Could not check client readiness. Try refreshing." });
    });
  };
  const refresh = button("Refresh machine readiness", load);
  control.addEventListener("change", () => {
    refresh.disabled = !control.value;
    load();
  });
  refresh.disabled = !control.value;
  return {
    fields: [field("Machine", control), status, refresh],
    id: () => control.value,
    load,
    lock(locked: boolean) {
      control.disabled = locked;
      refresh.disabled = locked || !control.value;
    },
  };
}
