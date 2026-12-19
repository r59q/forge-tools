import type { FlowGraphStore } from "../model/store.js";
import type {
  CreatePRSettings,
  CustomSettings,
  FlowNode,
  PromptSettings,
  SandboxSettings,
  TriggerSettings,
} from "../model/types.js";
import { el, formatCsv, parseCsv } from "./dom.js";

function textField(
  labelText: string,
  value: string,
  onInput: (value: string) => void,
  placeholder = "",
): HTMLLabelElement {
  const input = el("input", { type: "text", class: "ff-input", value, placeholder });
  input.addEventListener("input", () => onInput(input.value));
  return el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, labelText), input);
}

function numberField(
  labelText: string,
  value: number,
  onInput: (value: number) => void,
): HTMLLabelElement {
  const input = el("input", { type: "number", class: "ff-input", min: 0, value });
  input.addEventListener("input", () => {
    const parsed = Number.parseInt(input.value, 10);
    onInput(Number.isFinite(parsed) && parsed >= 0 ? parsed : 0);
  });
  return el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, labelText), input);
}

function textareaField(
  labelText: string,
  value: string,
  onInput: (value: string) => void,
  rows = 5,
): HTMLLabelElement {
  const area = el("textarea", { class: "ff-textarea", rows });
  area.value = value;
  area.addEventListener("input", () => onInput(area.value));
  return el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, labelText), area);
}

function checkboxField(
  labelText: string,
  checked: boolean,
  onChange: (checked: boolean) => void,
): HTMLLabelElement {
  const input = el("input", { type: "checkbox", class: "ff-checkbox" });
  input.checked = checked;
  input.addEventListener("change", () => onChange(input.checked));
  return el("label", { class: "ff-check-field" }, input, el("span", {}, labelText));
}

function selectField<T extends string>(
  labelText: string,
  value: T,
  options: readonly T[],
  onChange: (value: T) => void,
): HTMLLabelElement {
  const select = el(
    "select",
    { class: "ff-select" },
    ...options.map(option => el("option", { value: option, selected: option === value }, option)),
  );
  select.addEventListener("change", () => onChange(select.value as T));
  return el("label", { class: "ff-field" }, el("span", { class: "ff-field-label" }, labelText), select);
}

function renderTriggerForm(nodeId: string, cfg: TriggerSettings, store: FlowGraphStore): HTMLElement {
  const branchesField = textField(
    "Branches (comma-separated)",
    formatCsv(cfg.branches),
    value => store.updateTriggerSettings(nodeId, { branches: parseCsv(value) }),
    "main, release/*",
  );
  const branchesInput = branchesField.querySelector("input");
  if (branchesInput) branchesInput.disabled = cfg.defaultBranchOnly;

  const defaultBranch = checkboxField("Default branch only", cfg.defaultBranchOnly, checked => {
    if (branchesInput) branchesInput.disabled = checked;
    store.updateTriggerSettings(nodeId, {
      defaultBranchOnly: checked,
      branches: checked ? [] : parseCsv(branchesInput?.value ?? ""),
    });
  });

  return el(
    "div",
    { class: "ff-form-section" },
    el("h3", { class: "ff-section-title" }, "Trigger filters"),
    textField("Event type", cfg.event, event => store.updateTriggerSettings(nodeId, { event })),
    textField(
      "Repositories (comma-separated)",
      formatCsv(cfg.repositories),
      value => store.updateTriggerSettings(nodeId, { repositories: parseCsv(value) }),
      "owner/repo",
    ),
    defaultBranch,
    branchesField,
    textField(
      "Pipelines (comma-separated)",
      formatCsv(cfg.pipelines),
      value => store.updateTriggerSettings(nodeId, { pipelines: parseCsv(value) }),
      "deploy, ci",
    ),
    textField(
      "Results (comma-separated)",
      formatCsv(cfg.results),
      value => store.updateTriggerSettings(nodeId, { results: parseCsv(value) }),
      "failure",
    ),
    textField(
      "Origins (comma-separated)",
      formatCsv(cfg.origins),
      value => store.updateTriggerSettings(nodeId, { origins: parseCsv(value) }),
      "webhook, poll",
    ),
    checkboxField("Collect pipeline logs", cfg.collectPipelineLogs, collectPipelineLogs =>
      store.updateTriggerSettings(nodeId, { collectPipelineLogs }),
    ),
    checkboxField("Collect jobs overview", cfg.collectJobsOverview, collectJobsOverview =>
      store.updateTriggerSettings(nodeId, { collectJobsOverview }),
    ),
  );
}

function renderSandboxForm(nodeId: string, cfg: SandboxSettings, store: FlowGraphStore): HTMLElement {
  return el(
    "div",
    { class: "ff-form-section" },
    el("h3", { class: "ff-section-title" }, "Sandbox settings"),
    textField("Vendor", cfg.vendor, vendor => store.updateSandboxSettings(nodeId, { vendor })),
    selectField("Segment", cfg.segment, ["on_demand", "stable"], segment =>
      store.updateSandboxSettings(nodeId, { segment }),
    ),
    textField("Image", cfg.image, image => store.updateSandboxSettings(nodeId, { image })),
    textField("Profile", cfg.profile, profile => store.updateSandboxSettings(nodeId, { profile })),
    textField("Region", cfg.region, region => store.updateSandboxSettings(nodeId, { region })),
    numberField("TTL (minutes)", cfg.ttlMinutes, ttlMinutes =>
      store.updateSandboxSettings(nodeId, { ttlMinutes }),
    ),
    checkboxField("Checkout triggering repository", cfg.checkout, checkout =>
      store.updateSandboxSettings(nodeId, { checkout }),
    ),
  );
}

function renderPromptForm(nodeId: string, cfg: PromptSettings, store: FlowGraphStore): HTMLElement {
  return el(
    "div",
    { class: "ff-form-section" },
    el("h3", { class: "ff-section-title" }, "Prompt settings"),
    textareaField("Prompt", cfg.prompt, prompt => store.updatePromptSettings(nodeId, { prompt }), 6),
    textField("Client", cfg.client, client => store.updatePromptSettings(nodeId, { client })),
    textField("Model", cfg.model, model => store.updatePromptSettings(nodeId, { model })),
    textField("Effort", cfg.effort, effort => store.updatePromptSettings(nodeId, { effort })),
    selectField("Policy mode", cfg.policyMode, ["read_only", "edit", "full"], policyMode =>
      store.updatePromptSettings(nodeId, { policyMode }),
    ),
    numberField("Timeout (minutes)", cfg.timeoutMinutes, timeoutMinutes =>
      store.updatePromptSettings(nodeId, { timeoutMinutes }),
    ),
    numberField("Max subagents", cfg.maxSubagents, maxSubagents =>
      store.updatePromptSettings(nodeId, { maxSubagents }),
    ),
    checkboxField("Inherit trigger context", cfg.inheritTriggerContext, inheritTriggerContext =>
      store.updatePromptSettings(nodeId, { inheritTriggerContext }),
    ),
    checkboxField("Wait for subagents", cfg.waitForSubagents, waitForSubagents =>
      store.updatePromptSettings(nodeId, { waitForSubagents }),
    ),
  );
}

function renderCreatePRForm(nodeId: string, cfg: CreatePRSettings, store: FlowGraphStore): HTMLElement {
  return el(
    "div",
    { class: "ff-form-section" },
    el("h3", { class: "ff-section-title" }, "Pull request settings"),
    textField("PR title", cfg.title, title => store.updateCreatePRSettings(nodeId, { title })),
    textareaField(
      "PR description",
      cfg.description,
      description => store.updateCreatePRSettings(nodeId, { description }),
      4,
    ),
    textField("Branch prefix", cfg.branchPrefix, branchPrefix =>
      store.updateCreatePRSettings(nodeId, { branchPrefix }),
    ),
    textField("Target branch", cfg.targetBranch, targetBranch =>
      store.updateCreatePRSettings(nodeId, { targetBranch }),
    ),
    checkboxField("Open as draft", cfg.draft, draft =>
      store.updateCreatePRSettings(nodeId, { draft }),
    ),
    checkboxField("Include evidence summary", cfg.includeEvidence, includeEvidence =>
      store.updateCreatePRSettings(nodeId, { includeEvidence }),
    ),
  );
}

function renderCustomForm(nodeId: string, cfg: CustomSettings, store: FlowGraphStore): HTMLElement {
  return el(
    "div",
    { class: "ff-form-section" },
    el("h3", { class: "ff-section-title" }, "Custom stage settings"),
    textField("Stage type", cfg.type, type => store.updateCustomSettings(nodeId, { type })),
    textField("Capability", cfg.capability, capability =>
      store.updateCustomSettings(nodeId, { capability }),
    ),
  );
}

/** Build the stage-specific settings form for a selected node. */
export function buildStageSettingsForm(node: FlowNode, store: FlowGraphStore): HTMLElement | null {
  if (node.kind === "trigger" && node.trigger) {
    return renderTriggerForm(node.id, node.trigger, store);
  }
  if (node.kind === "sandbox" && node.sandbox) {
    return renderSandboxForm(node.id, node.sandbox, store);
  }
  if (node.kind === "prompt" && node.prompt) {
    return renderPromptForm(node.id, node.prompt, store);
  }
  if (node.kind === "create_pr" && node.createPR) {
    return renderCreatePRForm(node.id, node.createPR, store);
  }
  if (node.kind === "custom" && node.custom) {
    return renderCustomForm(node.id, node.custom, store);
  }
  return null;
}
