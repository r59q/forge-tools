"use client";

import { useId, useRef } from "react";
import { CopyAction } from "./copy-action.js";
import { TextField } from "./fields.js";

interface ReadOnlyProps {
  label: string;
  value: string;
  copyLabel?: string;
}

/** Display a read-only single-line value with a labeled copy action. */
export function CopyField({ label, value, copyLabel = `Copy ${label}` }: ReadOnlyProps) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <div className="sg-ui grid min-w-0 gap-2">
      <TextField ref={input} label={label} value={value} readOnly autoComplete="off" spellCheck={false} />
      <CopyAction field={input} value={value} label={copyLabel} />
    </div>
  );
}

/** Display literal multiline text and copy the original value or select the text for manual copying. */
export function CodeBlock({ label, value, copyLabel = `Copy ${label}` }: ReadOnlyProps) {
  const id = useId();
  const input = useRef<HTMLTextAreaElement>(null);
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
      <CopyAction field={input} value={value} label={copyLabel} />
    </div>
  );
}
