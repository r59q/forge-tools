import type { ValidationProblem } from "../model/blueprint-types.js";
import { el } from "./dom.js";

/** Compact dismissible banner displaying blueprint import or validation errors. */
export class ValidationPanelView {
  readonly root: HTMLElement;
  private readonly headingEl: HTMLElement;
  private readonly listEl: HTMLElement;

  constructor(onDismiss: () => void) {
    this.headingEl = el("strong", { class: "ff-issues-title" });
    this.listEl = el("ul", { class: "ff-issues-list" });
    const dismissBtn = el("button", { type: "button", class: "ff-btn ff-btn-small" }, "Dismiss");
    dismissBtn.addEventListener("click", () => onDismiss());

    const head = el("div", { class: "ff-issues-head" }, this.headingEl, dismissBtn);
    this.root = el("div", { class: "ff-issues", role: "alert", hidden: true }, head, this.listEl);
  }

  /** Show a titled list of validation or import problems. */
  show(title: string, problems: readonly ValidationProblem[]): void {
    this.headingEl.textContent = title;
    this.listEl.replaceChildren(
      ...problems.map(problem => {
        const children = problem.path
          ? [el("code", { class: "ff-issue-path" }, problem.path), " ", problem.message]
          : [problem.message];
        return el("li", { class: "ff-issue-item" }, ...children);
      }),
    );
    this.root.hidden = false;
  }

  /** Hide and clear the panel. */
  clear(): void {
    this.root.hidden = true;
    this.headingEl.textContent = "";
    this.listEl.replaceChildren();
  }
}
