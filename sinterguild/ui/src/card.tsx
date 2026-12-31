import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

/** Surface container modeled after shadcn Card with crisp Nordic Frost border and subtle elevation. */
export function Card({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-slot="card"
      className={cn(
        "sg-ui grid min-w-0 content-start gap-4 rounded-panel border border-border bg-card p-5 text-foreground shadow-xs wrap-anywhere",
        className,
      )}
      {...props}
    />
  );
}

/** Header slot inside Card holding title, description, and optional trailing action. */
export function CardHeader({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-slot="card-header"
      className={cn("sg-ui flex flex-wrap items-start justify-between gap-2 min-w-0", className)}
      {...props}
    />
  );
}

/** Heading element inside CardHeader. */
export function CardTitle({ className, ...props }: ComponentPropsWithRef<"h3">) {
  return (
    <h3
      data-slot="card-title"
      className={cn("sg-ui text-base font-semibold leading-snug tracking-tight text-foreground", className)}
      {...props}
    />
  );
}

/** Muted supporting description inside CardHeader. */
export function CardDescription({ className, ...props }: ComponentPropsWithRef<"p">) {
  return (
    <p
      data-slot="card-description"
      className={cn("sg-ui text-sm leading-relaxed text-muted-foreground", className)}
      {...props}
    />
  );
}

/** Trailing action slot aligned with CardHeader content. */
export function CardAction({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-slot="card-action"
      className={cn("sg-ui flex shrink-0 flex-wrap items-center gap-2", className)}
      {...props}
    />
  );
}

/** Body slot inside Card. */
export function CardContent({ className, ...props }: ComponentPropsWithRef<"div">) {
  return <div data-slot="card-content" className={cn("sg-ui grid min-w-0 gap-3", className)} {...props} />;
}

/** Footer bar inside Card for primary and secondary actions. */
export function CardFooter({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-slot="card-footer"
      className={cn("sg-ui flex flex-wrap items-center gap-2 border-t border-border pt-3", className)}
      {...props}
    />
  );
}
