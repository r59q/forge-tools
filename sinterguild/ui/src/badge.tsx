import { Slot } from "@radix-ui/react-slot";
import { cva } from "class-variance-authority";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

const badgeStyles = cva(
  "sg-ui inline-flex max-w-full items-center gap-1 rounded-full border px-2.5 py-0.5 text-xs font-semibold "
    + "leading-5 wrap-anywhere transition-colors",
  {
    variants: {
      variant: {
        default: "border-transparent bg-primary text-primary-foreground",
        secondary: "border-border/80 bg-secondary/65 text-secondary-foreground",
        accent: "border-accent/55 bg-accent-soft text-accent-soft-foreground",
        outline: "border-border bg-card text-muted-foreground",
        neutral: "border-border bg-muted text-foreground",
        pending: "border-pending/25 bg-pending-surface text-pending",
        success: "border-accent/45 bg-success-surface text-success",
        error: "border-destructive/25 bg-error-surface text-destructive",
        destructive: "border-destructive/25 bg-error-surface text-destructive",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  },
);

/** Visual style variants supported by shadcn Badge. */
export type BadgeVariant =
  | "default" | "secondary" | "accent" | "outline" | "neutral" | "pending" | "success" | "error" | "destructive";

/** Props accepted by shadcn Badge. */
export type BadgeProps = ComponentPropsWithRef<"span"> & {
  variant?: BadgeVariant;
  asChild?: boolean;
};

/** Render a compact pill badge for statuses, hardware specs, providers, and metadata. */
export function Badge({ variant = "default", asChild = false, className, ...props }: BadgeProps) {
  const Component = asChild ? Slot : "span";
  return <Component data-slot="badge" className={cn(badgeStyles({ variant }), className)} {...props} />;
}
