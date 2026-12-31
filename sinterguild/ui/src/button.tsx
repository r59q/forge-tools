"use client";

import { Slot } from "@radix-ui/react-slot";
import { cva } from "class-variance-authority";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

const buttonStyles = cva(
  "sg-ui sg-focus inline-flex max-w-full shrink-0 items-center justify-center gap-2 rounded-control border "
    + "text-center font-semibold wrap-anywhere cursor-pointer transition-colors "
    + "disabled:cursor-not-allowed disabled:opacity-55 aria-disabled:cursor-wait aria-disabled:opacity-75",
  {
    variants: {
      variant: {
        default: "border-transparent bg-primary text-primary-foreground shadow-xs hover:bg-primary-hover",
        primary: "border-transparent bg-primary text-primary-foreground shadow-xs hover:bg-primary-hover",
        secondary: "border-border bg-card text-foreground shadow-xs hover:bg-muted",
        subtle: "border-transparent bg-secondary text-secondary-foreground hover:bg-secondary-hover",
        outline: "border-input bg-transparent text-foreground hover:bg-muted",
        ghost: "border-transparent bg-transparent text-muted-foreground hover:bg-muted hover:text-foreground",
        destructive: "border-transparent bg-destructive text-destructive-foreground shadow-xs hover:bg-destructive-hover",
        link: "border-transparent bg-transparent px-0 text-primary underline-offset-4 hover:underline",
      },
      size: {
        default: "min-h-11 px-4 py-2 text-sm",
        sm: "min-h-9 px-3 py-1.5 text-xs",
        icon: "min-h-11 min-w-11 p-2 text-sm",
      },
    },
    defaultVariants: {
      variant: "primary",
      size: "default",
    },
  },
);

/** Native button attributes plus shadcn action variants, sizes, Slot composition, and pending feedback. */
export type ButtonProps = ComponentPropsWithRef<"button"> & {
  variant?: "default" | "primary" | "secondary" | "subtle" | "outline" | "ghost" | "destructive" | "link";
  size?: "default" | "sm" | "icon";
  asChild?: boolean;
  pending?: boolean;
  pendingLabel?: string;
};

/** Render a shadcn Button that retains keyboard focus while pending and blocks repeat activation. */
export function Button({
  variant = "primary", size = "default", asChild = false, pending = false, pendingLabel = "Working…", type = "button",
  className, children, onClick, ...props
}: ButtonProps) {
  const classes = cn(buttonStyles({ variant, size }), className);
  if (asChild) {
    return <Slot {...props} data-slot="button" className={classes}>{children}</Slot>;
  }
  return (
    <button
      {...props}
      type={type}
      data-slot="button"
      className={classes}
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
