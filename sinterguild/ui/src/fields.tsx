"use client";

import { useId } from "react";
import type { ComponentPropsWithRef, ReactNode } from "react";

type FieldProps = {
  label: string;
  hint?: string;
  error?: string;
};

function Field({ id, label, hint, error, children }: FieldProps & { id: string; children: ReactNode }) {
  return (
    <div data-slot="field" className="sg-ui grid min-w-0 gap-1 text-sm text-foreground wrap-anywhere">
      <label htmlFor={id} className="font-semibold">{label}</label>
      {children}
      {hint && <div id={`${id}-hint`} className="text-muted-foreground">{hint}</div>}
      {error && <div id={`${id}-error`} role="alert" className="text-destructive">{error}</div>}
    </div>
  );
}

function describedBy(id: string, hint?: string, error?: string, extra?: string) {
  return [hint && `${id}-hint`, error && `${id}-error`, extra].filter(Boolean).join(" ") || undefined;
}

const fieldControl = "sg-ui sg-focus sg-field-control";

/** Native input attributes with a visible label, optional hint and inline error. */
export type TextFieldProps = ComponentPropsWithRef<"input"> & FieldProps;

/** Render a labeled input with its hint and validation message associated for assistive technology. */
export function TextField({ label, hint, error, id, className, ...props }: TextFieldProps) {
  const generatedId = useId();
  const fieldId = id ?? generatedId;
  return (
    <Field id={fieldId} label={label} hint={hint} error={error}>
      <input
        {...props}
        id={fieldId}
        data-slot="input"
        className={[fieldControl, className].filter(Boolean).join(" ")}
        aria-invalid={Boolean(error) || props["aria-invalid"]}
        aria-describedby={describedBy(fieldId, hint, error, props["aria-describedby"])}
      />
    </Field>
  );
}

/** Native select attributes, visible label and optional validation feedback. */
export type SelectFieldProps = ComponentPropsWithRef<"select"> & FieldProps;

/** Render a labeled native selector that participates in forms and uses the platform picker on mobile. */
export function SelectField({ label, hint, error, id, className, ...props }: SelectFieldProps) {
  const generatedId = useId();
  const fieldId = id ?? generatedId;
  return (
    <Field id={fieldId} label={label} hint={hint} error={error}>
      <select
        {...props}
        id={fieldId}
        data-slot="native-select"
        className={[fieldControl, className].filter(Boolean).join(" ")}
        aria-invalid={Boolean(error) || props["aria-invalid"]}
        aria-describedby={describedBy(fieldId, hint, error, props["aria-describedby"])}
      />
    </Field>
  );
}
