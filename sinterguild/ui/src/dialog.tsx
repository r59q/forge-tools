"use client";

import * as Primitive from "@radix-ui/react-dialog";
import type { ReactElement, ReactNode } from "react";
import { Button } from "./button.js";

/** Content and optional controlled state for a modal dialog. */
export type DialogProps = {
  trigger: ReactElement;
  title: string;
  description: string;
  children: ReactNode;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
};

/** Render a labeled modal with trapped focus and focus restoration to its trigger. */
export function Dialog({ trigger, title, description, children, open, onOpenChange }: DialogProps) {
  return (
    <Primitive.Root open={open} onOpenChange={onOpenChange}>
      <Primitive.Trigger asChild>{trigger}</Primitive.Trigger>
      <Primitive.Portal>
        <Primitive.Overlay data-slot="dialog-overlay" className="fixed inset-0 z-50 bg-overlay" />
        <Primitive.Content
          data-slot="dialog-content"
          className="sg-ui fixed top-1/2 left-1/2 z-50 grid max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-lg
            -translate-x-1/2 -translate-y-1/2 gap-4 overflow-auto rounded-panel border border-border
            bg-card p-4 text-foreground shadow-lg wrap-anywhere sm:p-6"
        >
          <header className="grid gap-1">
            <Primitive.Title className="sg-ui text-lg font-semibold">{title}</Primitive.Title>
            <Primitive.Description className="sg-ui text-sm text-muted-foreground">{description}</Primitive.Description>
          </header>
          {children}
          <Primitive.Close asChild>
            <Button variant="secondary" className="w-full sm:w-auto sm:justify-self-end">Close</Button>
          </Primitive.Close>
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  );
}
