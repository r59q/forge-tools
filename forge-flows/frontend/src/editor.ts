import { exportBlueprintJSON, importBlueprintJSON, validateFlowGraph } from "./model/blueprint.js";
import type { ExportBlueprintResult, ImportBlueprintResult } from "./model/blueprint.js";
import type { ValidationProblem } from "./model/blueprint-types.js";
import { LOCAL_EXAMPLES } from "./model/examples.js";
import { FlowGraphStore } from "./model/store.js";
import type { FlowGraph, NodeKind } from "./model/types.js";
import { CanvasView } from "./view/canvas.js";
import { el } from "./view/dom.js";
import { InspectorView } from "./view/inspector.js";
import { ToolbarView } from "./view/toolbar.js";
import { ValidationPanelView } from "./view/validation-panel.js";

/** Options for mounting a FlowEditor instance. */
export interface FlowEditorOptions {
  /** Initial workflow graph to display. Defaults to the deployment failure example. */
  initialGraph?: FlowGraph;
  /** Existing FlowGraphStore to share with external controllers. */
  store?: FlowGraphStore;
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable;
}

function downloadTextFile(filename: string, contents: string): void {
  const blob = new Blob([contents], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const link = el("a", { href: url, download: filename });
  document.body.append(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}

/**
 * Interactive visual workflow editor mounted inside a host DOM container.
 * Exposes getGraph(), replaceGraph(), importBlueprint(), exportBlueprint(), and validate().
 */
export class FlowEditor {
  readonly store: FlowGraphStore;
  readonly root: HTMLElement;
  private readonly toolbar: ToolbarView;
  private readonly canvas: CanvasView;
  private readonly inspector: InspectorView;
  private readonly validationPanel: ValidationPanelView;
  private readonly statusBar: HTMLElement;
  private readonly unsubscribe: () => void;
  private readonly onResize: () => void;
  private readonly onKeyDown: (event: KeyboardEvent) => void;

  constructor(private readonly container: HTMLElement, options: FlowEditorOptions = {}) {
    this.store = options.store ?? new FlowGraphStore(options.initialGraph);
    this.statusBar = el("div", { class: "ff-status", role: "status", "aria-live": "polite" });
    this.validationPanel = new ValidationPanelView(() => this.validationPanel.clear());

    this.toolbar = new ToolbarView(this.store, {
      onLoadExample: id => this.loadExample(id),
      onAddNode: kind => this.addNode(kind),
      onDeleteSelection: () => this.deleteSelection(),
      onImportFile: file => {
        void this.importFile(file);
      },
      onExport: () => this.triggerExport(),
      onValidate: () => this.showValidationResult(),
    });
    this.canvas = new CanvasView(this.store, message => this.setStatus(message));
    this.inspector = new InspectorView(this.store);

    const workspace = el("div", { class: "ff-workspace" }, this.canvas.root, this.inspector.root);
    this.root = el(
      "div",
      { class: "ff-editor" },
      this.toolbar.root,
      this.validationPanel.root,
      workspace,
      this.statusBar,
    );
    this.container.replaceChildren(this.root);

    this.unsubscribe = this.store.subscribe(() => this.render());
    this.onResize = () => this.canvas.refreshWires();
    this.onKeyDown = event => this.handleKeyDown(event);

    window.addEventListener("resize", this.onResize);
    this.root.addEventListener("keydown", this.onKeyDown);

    this.render(true);
    requestAnimationFrame(() => this.canvas.refreshWires());
  }

  /** Read a deep copy of the current workflow graph. */
  getGraph(): FlowGraph {
    return this.store.getGraph();
  }

  /** Replace the current workflow graph with a new one. */
  replaceGraph(graph: FlowGraph): void {
    this.validationPanel.clear();
    this.store.replaceGraph(graph);
    this.inspector.render(true);
    this.setStatus(`Loaded workflow "${graph.name || graph.id}".`);
    requestAnimationFrame(() => this.canvas.refreshWires());
  }

  /** Validate the current graph against the Go blueprint schema rules. */
  validate(): ValidationProblem[] {
    return validateFlowGraph(this.store.getGraph());
  }

  /** Validate and serialize the current graph as a runnable JSON blueprint. */
  exportBlueprint(): ExportBlueprintResult {
    return exportBlueprintJSON(this.store.getGraph());
  }

  /** Parse, validate, and load a JSON blueprint without destroying the current graph on error. */
  importBlueprint(raw: string): ImportBlueprintResult {
    const result = importBlueprintJSON(raw);
    if (!result.ok) {
      this.validationPanel.show("Import rejected — current graph was preserved", result.problems);
      this.setStatus(`Import failed (${result.problems.length} issue${result.problems.length === 1 ? "" : "s"}).`);
      return result;
    }
    this.replaceGraph(result.graph);
    this.setStatus(`Imported blueprint "${result.blueprint.id}".`);
    return result;
  }

  /** Load one of the built-in local examples by ID. */
  loadExample(exampleId: string): boolean {
    const example = LOCAL_EXAMPLES.find(item => item.id === exampleId);
    if (!example) return false;
    this.toolbar.setExampleId(example.id);
    this.replaceGraph(example.create());
    return true;
  }

  /** Tear down listeners and clear the container. */
  destroy(): void {
    this.unsubscribe();
    window.removeEventListener("resize", this.onResize);
    this.root.removeEventListener("keydown", this.onKeyDown);
    this.container.replaceChildren();
  }

  private async importFile(file: File): Promise<void> {
    try {
      const text = await file.text();
      this.importBlueprint(text);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      this.validationPanel.show("Import failed — could not read file", [{ path: "", message }]);
      this.setStatus(`Could not read "${file.name}".`);
    }
  }

  private triggerExport(): void {
    const result = this.exportBlueprint();
    if (!result.ok) {
      this.validationPanel.show("Cannot export runnable blueprint — fix validation issues first", result.problems);
      this.setStatus(`Export blocked (${result.problems.length} validation issue${result.problems.length === 1 ? "" : "s"}).`);
      return;
    }
    this.validationPanel.clear();
    const filename = `${result.blueprint.id}.blueprint.json`;
    downloadTextFile(filename, result.json);
    this.setStatus(`Exported runnable blueprint "${filename}".`);
  }

  private showValidationResult(): void {
    const problems = this.validate();
    if (problems.length === 0) {
      this.validationPanel.clear();
      this.setStatus("Blueprint is valid and ready to export.");
      return;
    }
    this.validationPanel.show(`Validation found ${problems.length} issue${problems.length === 1 ? "" : "s"}`, problems);
    this.setStatus(`Validation found ${problems.length} issue${problems.length === 1 ? "" : "s"}.`);
  }

  private addNode(kind: NodeKind): void {
    const node = this.store.addNode(kind);
    this.setStatus(`Added ${node.kind} node "${node.name}".`);
  }

  private deleteSelection(): void {
    if (this.store.deleteSelection()) {
      this.setStatus("Removed selected item.");
    }
  }

  private handleKeyDown(event: KeyboardEvent): void {
    if (event.key === "Escape") {
      this.store.cancelPendingConnection();
      this.setStatus("");
      return;
    }
    if ((event.key === "Delete" || event.key === "Backspace") && !isEditableTarget(event.target)) {
      if (this.store.deleteSelection()) {
        event.preventDefault();
        this.setStatus("Removed selected item.");
      }
    }
  }

  private setStatus(message: string): void {
    this.statusBar.textContent = message;
  }

  private render(forceInspector = false): void {
    this.toolbar.render();
    this.canvas.render();
    this.inspector.render(forceInspector);
  }
}

/** Mount a new FlowEditor inside container and return its handle. */
export function mountFlowEditor(container: HTMLElement, options: FlowEditorOptions = {}): FlowEditor {
  return new FlowEditor(container, options);
}
