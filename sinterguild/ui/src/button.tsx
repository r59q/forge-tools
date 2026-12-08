"use client";

import { cva } from "class-variance-authority";
import type { ComponentPropsWithRef } from "react";

const styles = cva(
  "sg-ui sg-focus inline-flex min-h-11 max-w-full items-center justify-center gap-2 rounded-control border px-4 py-2 "
    + "text-center text-sm font-semibold wrap-anywhere cursor-pointer disabled:cursor-not-allowed disabled:opacity-60 "
    + "aria-disabled:cursor-wait aria-disabled:opacity-75",
  {
    variants: {
      variant: {
        primary: "border-transparent bg-primary text-primary-foreground hover:bg-primary-hover",
        secondary: "border-input bg-card text-primary hover:bg-accent",
        destructive: "border-transparent bg-destructive text-destructive-foreground hover:bg-destructive-hover",
      },
    },
  },
);

/** Native button attributes plus SinterGuild action variants and pending feedback. */
export type ButtonProps = ComponentPropsWithRef<"button"> & {
  variant?: "primary" | "secondary" | "destructive";
  pending?: boolean;
  pendingLabel?: string;
};

/** Render an action that retains keyboard focus while pending and blocks repeat activation. */
export function Button({
  variant = "primary", pending = false, pendingLabel = "Working…", type = "button",
  className, children, onClick, ...props
}: ButtonProps) {
  return (
    <button
      {...props}
      type={type}
      data-slot="button"
      className={styles({ variant, className })}
      aria-busy={pending || props["aria-busy"]}
      aria-disabled={pending || props["aria-disabled"]}
      onClick={event => {
        if (pending || props["aria-disabled"] === true || props["aria-disabled"] === "true") {
          event.preventDefault();
          return;
        }
        onClick?.(event);
      }}
    >
      {pending ? pendingLabel : children}
    </button>
  );
}
