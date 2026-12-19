import { LOCAL_EXAMPLES } from "../model/examples.js";
import type { FlowGraphStore } from "../model/store.js";
import type { NodeKind } from "../model/types.js";
import { el } from "./dom.js";

const ADDABLE_KINDS: ReadonlyArray<{ kind: NodeKind; label: string }> = [
  { kind: "trigger", label: "+ Trigger" },
  { kind: "sandbox", label: "+ Sandbox" },
  { kind: "prompt", label: "+ Prompt" },
  { kind: "create_pr", label: "+ Create PR" },
];

/** Callbacks from toolbar controls to the editor controller. */
export interface ToolbarCallbacks {
  onLoadExample: (exampleId: string) => void;
  onAddNode: (kind: NodeKind) => void;
  onDeleteSelection: () => void;
}

/** Top toolbar with example switcher, node creation buttons, and delete action. */
export class ToolbarView {
  readonly root: HTMLElement;
  private readonly titleEl: HTMLElement;
  private readonly exampleSelect: HTMLSelectElement;
  private readonly deleteButton: HTMLButtonElement;

  constructor(private readonly store: FlowGraphStore, callbacks: ToolbarCallbacks) {
    this.titleEl = el("span", { class: "ff-brand-title" });
    this.exampleSelect = this.buildExampleSelect(callbacks.onLoadExample);
    this.deleteButton = el(
      "button",
      { type: "button", class: "ff-btn ff-btn-danger" },
      "Delete selected",
    );
    this.deleteButton.addEventListener("click", () => callbacks.onDeleteSelection());

    const addButtons = ADDABLE_KINDS.map(({ kind, label }) => {
      const btn = el(
        "button",
        { type: "button", class: `ff-btn ff-btn-add ff-kind-${kind}`, "data-add-kind": kind },
        label,
      );
      btn.addEventListener("click", () => callbacks.onAddNode(kind));
      return btn;
    });

    const exampleLabel = el(
      "label",
      { class: "ff-toolbar-field" },
      el("span", { class: "ff-toolbar-label" }, "Example"),
      this.exampleSelect,
    );

    this.root = el(
      "header",
      { class: "ff-toolbar" },
      el("div", { class: "ff-brand" }, el("strong", {}, "forge-flows"), this.titleEl),
      el("div", { class: "ff-toolbar-group" }, exampleLabel),
      el("div", { class: "ff-toolbar-group", role: "group", "aria-label": "Add node" }, ...addButtons),
      el("div", { class: "ff-toolbar-group" }, this.deleteButton),
    );
  }

  /** Sync toolbar labels and enabled states with store state. */
  render(): void {
    const graph = this.store.getGraph();
    const selection = this.store.getSelection();
    this.titleEl.textContent = graph.name || "Untitled workflow";
    const canDelete = selection.kind === "node" || selection.kind === "connection";
    this.deleteButton.disabled = !canDelete;
  }

  /** Reflect the active example ID in the selector when loaded externally. */
  setExampleId(exampleId: string): void {
    this.exampleSelect.value = exampleId;
  }

  private buildExampleSelect(onLoadExample: (id: string) => void): HTMLSelectElement {
    const options = LOCAL_EXAMPLES.map(example =>
      el("option", { value: example.id }, example.label),
    );
    const select = el("select", { class: "ff-select", "aria-label": "Example" }, ...options);
    select.addEventListener("change", () => onLoadExample(select.value));
    return select;
  }
}
