"use client";

import * as Primitive from "@radix-ui/react-dialog";
import { useRef } from "react";
import type { ReactElement, ReactNode, RefObject } from "react";
import { Button } from "./button.js";

/** Content and optional controlled state for a modal dialog. */
export type DialogProps = {
  trigger: ReactElement;
  title: string;
  description: string;
  children?: ReactNode;
  destructiveAction?: { label: string; run: () => void; focusAfter: RefObject<HTMLElement | null> };
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
};

/** Render a labeled modal with trapped focus and focus restoration to its trigger. */
export function Dialog({ trigger, title, description, children, open, onOpenChange, destructiveAction }: DialogProps) {
  const confirmed = useRef(false);
  return (
    <Primitive.Root open={open} onOpenChange={onOpenChange}>
      <Primitive.Trigger asChild>{trigger}</Primitive.Trigger>
      <Primitive.Portal>
        <div data-slot="dialog-overlay" className="pointer-events-auto fixed inset-0 z-50 bg-overlay backdrop-blur-[2px]" />
        <Primitive.Content
          data-slot="dialog-content"
          onCloseAutoFocus={event => {
            if (confirmed.current && destructiveAction?.focusAfter.current) {
              event.preventDefault();
              destructiveAction.focusAfter.current.focus();
            }
            confirmed.current = false;
          }}
          className="sg-ui fixed top-1/2 left-1/2 z-50 grid max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-lg
            -translate-x-1/2 -translate-y-1/2 gap-4 overflow-auto rounded-panel border border-border
            bg-card p-5 text-foreground shadow-xl wrap-anywhere sm:p-6"
        >
          <header className="grid gap-1">
            <Primitive.Title className="sg-ui text-lg font-semibold">{title}</Primitive.Title>
            <Primitive.Description className="sg-ui text-sm text-muted-foreground">{description}</Primitive.Description>
          </header>
          {children}
          <div className="flex flex-wrap justify-end gap-2">
            <Primitive.Close asChild>
              <Button variant="secondary">{destructiveAction ? "Cancel" : "Close"}</Button>
            </Primitive.Close>
            {destructiveAction && (
              <Primitive.Close asChild>
                <Button variant="destructive" onClick={() => {
                  confirmed.current = true;
                  destructiveAction.run();
                }}>{destructiveAction.label}</Button>
              </Primitive.Close>
            )}
          </div>
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  );
}
