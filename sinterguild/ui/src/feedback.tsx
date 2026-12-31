import { cva } from "class-variance-authority";
import type { ReactNode } from "react";
import { Badge } from "./badge.js";
import { cn } from "./utils.js";

type Tone = "neutral" | "pending" | "success" | "error";

const alertStyles = cva("sg-ui grid min-w-0 gap-1 rounded-panel border p-3.5 text-sm wrap-anywhere", {
  variants: {
    tone: {
      neutral: "border-border bg-muted/75 text-foreground",
      pending: "border-pending/25 bg-pending-surface text-pending",
      success: "border-accent/50 bg-success-surface text-success",
      error: "border-destructive/25 bg-error-surface text-destructive",
    },
  },
});

/** Render feedback using an assertive alert for errors and a polite status region otherwise. */
export function Alert({
  title, children, tone = "neutral", className,
}: {
  title: string;
  children?: ReactNode;
  tone?: Tone;
  className?: string;
}) {
  return (
    <div data-slot="alert" role={tone === "error" ? "alert" : "status"} className={cn(alertStyles({ tone }), className)}>
      <div className="font-semibold">{title}</div>
      {children}
    </div>
  );
}

/** Render a semantic status pill backed by shadcn Badge. */
export function StatusBadge({ children, tone = "neutral", className }: { children: ReactNode; tone?: Tone; className?: string }) {
  return <Badge variant={tone} className={className}>{children}</Badge>;
}
