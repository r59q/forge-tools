"use client";

import * as Primitive from "@radix-ui/react-popover";
import type { ComponentPropsWithoutRef } from "react";
import { cn } from "./utils.js";

/** Root controller for a trigger-anchored floating popover. */
export const Popover = Primitive.Root;

/** Interactive trigger element that anchors and toggles the popover. */
export const PopoverTrigger = Primitive.Trigger;

/** Optional custom anchor element for positioning popover content. */
export const PopoverAnchor = Primitive.Anchor;

/** Props accepted by the floating popover panel. */
export type PopoverContentProps = ComponentPropsWithoutRef<typeof Primitive.Content>;

/** Floating portal panel anchored to its trigger with automatic viewport flip and collision handling. */
export function PopoverContent({
  className,
  align = "start",
  side = "bottom",
  sideOffset = 6,
  collisionPadding = 8,
  ...props
}: PopoverContentProps) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        data-slot="popover-content"
        align={align}
        side={side}
        sideOffset={sideOffset}
        collisionPadding={collisionPadding}
        className={cn(
          "sg-ui z-50 rounded-panel border border-border bg-popover text-foreground shadow-lg outline-none",
          className,
        )}
        {...props}
      />
    </Primitive.Portal>
  );
}
