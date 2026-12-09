"use client";

import { useEffect, useId, useRef, useState } from "react";
import { Button } from "./button.js";

type CopyState = "idle" | "pending" | "copied" | "failed";
const messages: Record<CopyState, string> = {
  idle: "",
  pending: "Copying…",
  copied: "Copied to clipboard.",
  failed: "Clipboard unavailable. Copy the selected text manually.",
};

/** Display literal multiline text and copy the original value or select the text for manual copying. */
export function CodeBlock({ label, value, copyLabel = `Copy ${label}` }: { label: string; value: string; copyLabel?: string }) {
  const id = useId();
  const input = useRef<HTMLTextAreaElement>(null);
  const request = useRef<AbortController | null>(null);
  const [state, setState] = useState<CopyState>("idle");

  useEffect(() => {
    setState("idle");
    return () => {
      request.current?.abort();
      request.current = null;
    };
  }, [value]);

  async function copy() {
    if (request.current) return;
    const attempt = new AbortController();
    request.current = attempt;
    setState("pending");
    try {
      await navigator.clipboard.writeText(value);
      if (!attempt.signal.aborted) setState("copied");
    } catch {
      if (attempt.signal.aborted) return;
      input.current?.focus();
      input.current?.select();
      setState("failed");
    } finally {
      if (request.current === attempt) request.current = null;
    }
  }

  return (
    <div data-slot="code-block" className="sg-ui grid min-w-0 gap-2 rounded-panel border border-border bg-muted p-3 text-foreground">
      <label htmlFor={id} className="text-sm font-semibold wrap-anywhere">{label}</label>
      <textarea
        id={id}
        ref={input}
        value={value}
        readOnly
        spellCheck={false}
        autoComplete="off"
        wrap="soft"
        rows={6}
        className="sg-ui sg-focus sg-field-control max-h-80 resize-y font-mono whitespace-pre-wrap wrap-anywhere"
      />
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="secondary" pending={state === "pending"} pendingLabel="Copying…" onClick={() => void copy()}>
          {copyLabel}
        </Button>
        <span role="status" className={`text-sm wrap-anywhere ${state === "failed" ? "text-destructive" : "text-success"}`}>
          {messages[state]}
        </span>
      </div>
    </div>
  );
}
