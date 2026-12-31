"use client";

import { useId } from "react";
import type { ComponentPropsWithRef } from "react";
import { Label } from "./label.js";
import { cn } from "./utils.js";

/** Props for the shadcn Textarea primitive. */
export type TextareaProps = ComponentPropsWithRef<"textarea">;

/** Multi-line text input styled with Nordic Frost tokens and focus ring. */
export function Textarea({ className, ...props }: TextareaProps) {
  return (
    <textarea
      data-slot="textarea"
      className={cn("sg-ui sg-focus sg-field-control min-h-24 resize-y text-sm leading-relaxed", className)}
      {...props}
    />
  );
}

/** Props for a labeled textarea field with optional hint and validation error. */
export type TextareaFieldProps = TextareaProps & {
  label: string;
  hint?: string;
  error?: string;
};

/** Render a labeled shadcn Textarea with associated hint and error messages. */
export function TextareaField({ label, hint, error, id, className, ...props }: TextareaFieldProps) {
  const generatedId = useId();
  const fieldId = id ?? generatedId;
  const describedBy = [hint && `${fieldId}-hint`, error && `${fieldId}-error`, props["aria-describedby"]]
    .filter(Boolean).join(" ") || undefined;

  return (
    <div data-slot="field" className="sg-ui grid min-w-0 gap-1.5 text-sm text-foreground wrap-anywhere">
      <Label htmlFor={fieldId}>{label}</Label>
      <Textarea
        {...props}
        id={fieldId}
        className={className}
        aria-invalid={Boolean(error) || props["aria-invalid"]}
        aria-describedby={describedBy}
      />
      {hint && <div id={`${fieldId}-hint`} className="text-xs leading-relaxed text-muted-foreground">{hint}</div>}
      {error && <div id={`${fieldId}-error`} role="alert" className="text-xs text-destructive">{error}</div>}
    </div>
  );
}
