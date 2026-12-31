"use client";

import * as Primitive from "@radix-ui/react-separator";
import type { ComponentPropsWithRef, ReactNode } from "react";
import { cn } from "./utils.js";

/** Horizontal or vertical divider built on Radix Separator. */
export function Separator({
  className,
  orientation = "horizontal",
  decorative = true,
  ...props
}: ComponentPropsWithRef<typeof Primitive.Root>) {
  return (
    <Primitive.Root
      data-slot="separator"
      decorative={decorative}
      orientation={orientation}
      className={cn(
        "sg-ui shrink-0 bg-border data-[orientation=horizontal]:h-px data-[orientation=horizontal]:w-full",
        "data-[orientation=vertical]:h-full data-[orientation=vertical]:w-px",
        className,
      )}
      {...props}
    />
  );
}

/** Horizontal separator with centered muted text such as "Or continue with". */
export function LabeledSeparator({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div data-slot="labeled-separator" className={cn("sg-ui flex items-center gap-3 text-xs text-muted-foreground", className)}>
      <Separator className="flex-1" />
      <span className="shrink-0">{children}</span>
      <Separator className="flex-1" />
    </div>
  );
}
