import { mountFlowEditor } from "../src/index.js";
import type { FlowEditor } from "../src/index.js";

declare global {
  interface Window {
    forgeFlowsEditor?: FlowEditor;
  }
}

const root = document.getElementById("app");
if (!root) throw new Error("Missing #app container");

window.forgeFlowsEditor = mountFlowEditor(root);
