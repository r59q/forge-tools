"use client";

import * as Primitive from "@radix-ui/react-dropdown-menu";
import type { ReactNode } from "react";
import { Button } from "./button.js";

/** An action with visible text, an optional disabled state and a selection handler. */
export type MenuAction = {
  id: string;
  label: string;
  disabled?: boolean;
  onSelect: () => void;
};

/** Render a keyboard-navigable action menu that restores focus to its trigger on dismissal. */
export function Menu({ label, actions, disabled }: { label: ReactNode; actions: readonly MenuAction[]; disabled?: boolean }) {
  return (
    <Primitive.Root modal={false}>
      <Primitive.Trigger asChild>
        <Button variant="secondary" disabled={disabled}>{label}</Button>
      </Primitive.Trigger>
      <Primitive.Portal>
        <Primitive.Content
          data-slot="dropdown-menu-content"
          align="end"
          sideOffset={4}
          collisionPadding={8}
          className="sg-ui z-50 min-w-32 max-w-[min(20rem,var(--radix-dropdown-menu-content-available-width))]
            max-h-(--radix-dropdown-menu-content-available-height) overflow-auto rounded-panel border border-border
            bg-card p-1 text-sm text-foreground shadow-lg"
        >
          {actions.map(action => (
            <Primitive.Item
              key={action.id}
              data-slot="dropdown-menu-item"
              disabled={action.disabled}
              onSelect={action.onSelect}
              className="flex min-h-11 cursor-pointer items-center rounded-control px-3 py-2 wrap-anywhere outline-none
                data-highlighted:bg-accent data-highlighted:outline-2 data-highlighted:-outline-offset-2
                data-highlighted:outline-ring data-disabled:cursor-not-allowed data-disabled:opacity-60"
            >
              {action.label}
            </Primitive.Item>
          ))}
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  );
}
