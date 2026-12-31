"use client";

import { useId } from "react";
import type { ComponentPropsWithRef, FormEventHandler, KeyboardEvent, ReactNode } from "react";
import { Button } from "../button.js";
import type { ButtonProps } from "../button.js";

/** Unified prompt composer form modeled after shadcn AI Elements PromptInput. */
export function PromptInput({
  onSubmit, className, children,
}: {
  onSubmit: FormEventHandler<HTMLFormElement>;
  className?: string;
  children: ReactNode;
}) {
  return (
    <form
      onSubmit={onSubmit}
      data-slot="prompt-input"
      className={[
        "sg-ui grid min-w-0 rounded-composer border border-border bg-card shadow-sm transition-colors",
        "focus-within:border-ring",
        className,
      ].filter(Boolean).join(" ")}
    >
      {children}
    </form>
  );
}

/** Optional top bar inside PromptInput for selected context chips or status banners. */
export function PromptInputHeader({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      data-slot="prompt-input-header"
      className={["sg-ui flex flex-wrap items-center gap-2 border-b border-border/70 px-3 py-2", className].filter(Boolean).join(" ")}
    >
      {children}
    </div>
  );
}

/** Props for the auto-submitting prompt textarea. */
export type PromptInputTextareaProps = ComponentPropsWithRef<"textarea"> & {
  label: string;
  submitOnEnter?: boolean;
};

/** Borderless prompt textarea that submits on Enter and inserts newlines on Shift+Enter. */
export function PromptInputTextarea({
  label, id, rows = 2, submitOnEnter = true, className, onKeyDown, ...props
}: PromptInputTextareaProps) {
  const generatedId = useId();
  const fieldId = id ?? generatedId;

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    onKeyDown?.(event);
    if (event.defaultPrevented || !submitOnEnter) return;
    if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
      event.preventDefault();
      event.currentTarget.form?.requestSubmit();
    }
  }

  return (
    <div data-slot="prompt-input-body" className="min-w-0">
      <label htmlFor={fieldId} className="sr-only">{label}</label>
      <textarea
        {...props}
        id={fieldId}
        rows={rows}
        onKeyDown={handleKeyDown}
        data-slot="prompt-input-textarea"
        className={[
          "sg-ui sg-focus block min-h-14 max-h-48 w-full min-w-0 resize-none rounded-t-composer border-0 bg-transparent",
          "px-4 pt-3.5 pb-2 text-[15px] leading-relaxed text-foreground placeholder:text-muted-foreground",
          "disabled:cursor-not-allowed disabled:opacity-60",
          className,
        ].filter(Boolean).join(" ")}
      />
    </div>
  );
}

/** Bottom toolbar inside PromptInput separating selector tools from submit actions. */
export function PromptInputFooter({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      data-slot="prompt-input-footer"
      className={["sg-ui flex flex-wrap items-center justify-between gap-2 px-2.5 pb-2.5 pt-1", className].filter(Boolean).join(" ")}
    >
      {children}
    </div>
  );
}

/** Left-aligned group of compact context controls inside PromptInputFooter. */
export function PromptInputTools({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      data-slot="prompt-input-tools"
      className={["sg-ui flex min-w-0 flex-wrap items-center gap-1.5", className].filter(Boolean).join(" ")}
    >
      {children}
    </div>
  );
}

/** Primary submit button styled for PromptInputFooter. */
export function PromptInputSubmit({ className, ...props }: Omit<ButtonProps, "type">) {
  return <Button {...props} type="submit" className={["ml-auto rounded-xl", className].filter(Boolean).join(" ")} />;
}
