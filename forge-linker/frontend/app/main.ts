import {
  createFixtureWebDataSource,
  createPreviewDataset,
  mountLinkedText,
  mountLinkWeb,
} from "../src/index.js";
import type { Annotation, LinkedTextController, LinkWebController, ResolvedTarget } from "../src/index.js";

interface PreviewHandles {
  linkedText: LinkedTextController;
  linkWeb: LinkWebController;
  resolutions: Array<{ matchedText: string; uri: string }>;
}

declare global {
  interface Window {
    forgeLinkerPreview?: PreviewHandles;
  }
}

const linkedRoot = document.getElementById("linked-text-root");
const webRoot = document.getElementById("link-web-root");
const statusEl = document.getElementById("preview-status");
if (!linkedRoot || !webRoot) throw new Error("Missing preview mount containers");

const dataset = createPreviewDataset();
const dataSource = createFixtureWebDataSource(dataset);
const resolutions: Array<{ matchedText: string; uri: string }> = [];

const linkWeb = mountLinkWeb(webRoot, {
  dataSource,
  initialFocus: dataset.initialFocus,
  initialMode: "direct",
  onFocusChange: node => {
    if (statusEl) statusEl.textContent = `Focused: ${node.uri ?? node.ref ?? node.path ?? "node"}`;
  },
});

const linkedText = mountLinkedText(linkedRoot, {
  text: dataset.text,
  annotations: dataset.annotations,
  unresolvedRefs: dataset.unresolvedRefs,
  onSelectTarget: (target: ResolvedTarget) => {
    void linkWeb.focus(target.id);
  },
  onResolve: (annotation: Annotation, target: ResolvedTarget) => {
    resolutions.push({ matchedText: annotation.matchedText, uri: target.uri });
    if (statusEl) statusEl.textContent = `Resolved ${annotation.matchedText} -> ${target.uri}`;
    void linkWeb.focus(target.id);
  },
});

window.forgeLinkerPreview = { linkedText, linkWeb, resolutions };
