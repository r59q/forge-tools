"use client";

import * as Primitive from "@radix-ui/react-dropdown-menu";
import type { ComponentPropsWithRef, ReactNode } from "react";
import { Button } from "./button.js";
import { cn } from "./utils.js";

/** Root controller for a composable shadcn DropdownMenu built on Radix DropdownMenu. */
export const DropdownMenu = Primitive.Root;

/** Trigger element that opens a DropdownMenu. */
export const DropdownMenuTrigger = Primitive.Trigger;

/** Floating menu surface anchored to DropdownMenuTrigger. */
export function DropdownMenuContent({
  className, sideOffset = 6, align = "end", collisionPadding = 8, ...props
}: ComponentPropsWithRef<typeof Primitive.Content>) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        data-slot="dropdown-menu-content"
        align={align}
        sideOffset={sideOffset}
        collisionPadding={collisionPadding}
        className={cn(
          "sg-ui z-50 min-w-36 max-w-[min(20rem,var(--radix-dropdown-menu-content-available-width))]",
          "max-h-(--radix-dropdown-menu-content-available-height) overflow-auto rounded-panel border border-border",
          "bg-popover p-1 text-sm text-foreground shadow-lg outline-none",
          className,
        )}
        {...props}
      />
    </Primitive.Portal>
  );
}

/** Interactive action row inside DropdownMenuContent. */
export function DropdownMenuItem({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Item>) {
  return (
    <Primitive.Item
      data-slot="dropdown-menu-item"
      className={cn(
        "flex min-h-11 cursor-pointer items-center gap-2 rounded-control px-3 py-2 wrap-anywhere outline-none transition-colors",
        "data-highlighted:bg-accent-soft data-highlighted:text-accent-soft-foreground data-highlighted:outline-2",
        "data-highlighted:-outline-offset-2 data-highlighted:outline-ring data-disabled:cursor-not-allowed data-disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}

/** Divider separating groups inside DropdownMenuContent. */
export function DropdownMenuSeparator({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Separator>) {
  return <Primitive.Separator data-slot="dropdown-menu-separator" className={cn("-mx-1 my-1 h-px bg-border", className)} {...props} />;
}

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
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button variant="secondary" disabled={disabled}>{label}</Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        {actions.map(action => (
          <DropdownMenuItem key={action.id} disabled={action.disabled} onSelect={action.onSelect}>
            {action.label}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
