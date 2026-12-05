import { billingMethod } from "./credentials.js";
import { machineField } from "./create-machine.js";
import { element, field, option, submit } from "./dom.js";
import type { ChatOptions, NewAgent, SelectedRepository } from "./types.js";

function select(values: [string, string][]): HTMLSelectElement {
  return element("select", "", ...values.map(([value, label]) => option(value, label)));
}

function input(placeholder: string): HTMLInputElement {
  const control = element("input", "");
  control.placeholder = placeholder;
  return control;
}

function efforts(client: string): HTMLOptionElement[] {
  const common = ["low", "medium", "high", "xhigh"];
  const values = client === "claude" ? [...common, "max"] : ["none", "minimal", ...common];
  const choices = client === "gemini" ? [] : values.map(value => option(value, value));
  return [option("", "Client default"), ...choices];
}

export function createForm(
  create: (agent: NewAgent) => Promise<boolean>, { repositories, clients, machines }: ChatOptions, signal: AbortSignal,
): HTMLDetailsElement {
  const available = machines ? [] : clients;
  const client = clientField(available);
  const model = input("Client default");
  const effort = element("select", "");
  const permission = element("input", "");
  permission.type = "checkbox";
  const permissionLabel = element("label", "check", permission, "Ask for tool permission");
  const update = () => {
    const id = client.selection().client;
    permissionLabel.hidden = id !== "claude";
    effort.replaceChildren(...efforts(id));
    effort.disabled = id === "gemini";
  };
  client.control.addEventListener("change", update);
  update();

  const settings = [field("Model", model), field("Effort", effort), permissionLabel];
  if (!available) settings.unshift(client.element);
  const checkout = repositories ? repositoryField(repositories) : checkoutFields();
  const fields: HTMLElement[] = repositories
    ? [checkout.element, element("details", "agent-options", element("summary", "", "Agent options"), ...settings)]
    : [...settings, checkout.element];
  if (available) fields.unshift(client.element);
  if (!machines && clients?.length === 0) fields.push(element("p", "muted", "Set up an agent client to create a chat."));
  const send = submit("Create chat");
  let submitting = false;
  const updateSubmit = () => { send.disabled = submitting || repositories?.length === 0 || client.control.disabled; };
  const machine = machines && machineField(machines, signal, ({ clients }) => {
    client.setChoices(clients);
    update();
    updateSubmit();
  });
  if (machine) fields.unshift(...machine.fields);
  updateSubmit();
  const form = element("form", "create-form", ...fields, send);
  const details = element("details", "create-chat", element("summary", "", "New chat"), form);
  form.addEventListener("submit", event => {
    event.preventDefault();
    if (send.disabled) return;
    const workspace = checkout.workspace();
    if (repositories && !workspace) return;
    const spec: NewAgent = {
      ...client.selection(), model: model.value.trim(), effort: effort.value.trim(), workspace,
    };
    if (machine) spec.machineId = machine.id();
    if (spec.client === "claude" && permission.checked) spec.policy = { mode: "read_only", ask: true };
    submitting = true;
    machine?.lock(true);
    updateSubmit();
    void create(spec).then(ok => {
      submitting = false;
      machine?.lock(false);
      updateSubmit();
      if (ok) details.open = false;
    });
  });
  machine?.load();
  return details;
}

function clientField(initial: ChatOptions["clients"]) {
  const control = select([["claude", "Claude Code"], ["codex", "Codex"], ["gemini", "Gemini"]]);
  let choices = initial;
  function setChoices(clients: NonNullable<ChatOptions["clients"]>) {
    choices = clients;
    control.replaceChildren(...clients.map(({ label, credentialSource }, index) =>
      option(String(index), `${label} · ${billingMethod(credentialSource)}`)));
    control.disabled = !clients.length;
  }
  if (initial) setChoices(initial);
  return {
    control,
    element: field(initial ? "Client and billing method" : "Client", control),
    setChoices,
    selection(): Pick<NewAgent, "client" | "credentialSource"> {
      const choice = choices?.[control.selectedIndex];
      if (choice) return { client: choice.client, credentialSource: choice.credentialSource };
      return { client: control.value };
    },
  };
}

function repositoryField(repositories: readonly SelectedRepository[]) {
  const choices = repositories.map(({ sourceId, path }) => {
    const radio = element("input", "");
    radio.type = "radio";
    radio.name = "repository";
    radio.required = true;
    const identity = element("span", "", element("strong", "", path), element("small", "", `Connection ${sourceId}`));
    const label = element("label", "repository-choice", radio, identity);
    return { radio, label, repository: { source: sourceId, path } };
  });
  const labels = choices.map(({ label }) => label);
  return {
    element: element("fieldset", "repository-choices", element("legend", "", "Repository"), ...labels),
    workspace(): NewAgent["workspace"] {
      const choice = choices.find(({ radio }) => radio.checked);
      if (choice) return { kind: "checkout", repository: choice.repository };
    },
  };
}

function checkoutFields() {
  const kind = select([["scratch", "Scratch directory"], ["forge", "New worktree · forge"], ["local", "New worktree · local"]]);
  const source = input("Connection ID");
  const path = input("owner/repository");
  const local = input("/absolute/repository/path");
  const forge = element("div", "workspace-paths", field("Source", source), field("Repository", path));
  const localField = field("Repository path", local);
  const update = () => {
    forge.hidden = kind.value !== "forge";
    localField.hidden = kind.value !== "local";
    source.required = path.required = !forge.hidden;
    local.required = !localField.hidden;
  };
  kind.addEventListener("change", update);
  update();
  return {
    element: element("div", "workspace-paths", field("Workspace", kind), forge, localField),
    workspace(): NewAgent["workspace"] {
      switch (kind.value) {
        case "forge": return { kind: "checkout", repository: { source: source.value.trim(), path: path.value.trim() } };
        case "local": return { kind: "checkout", repository: { localPath: local.value.trim() } };
        default: return undefined;
      }
    },
  };
}
