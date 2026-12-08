import { cva } from "class-variance-authority";
import type { ReactNode } from "react";

type Tone = "neutral" | "pending" | "success" | "error";
const toneStyles = {
  neutral: "border-border bg-muted text-foreground",
  pending: "border-transparent bg-pending-surface text-pending",
  success: "border-transparent bg-success-surface text-success",
  error: "border-transparent bg-error-surface text-destructive",
};

const alertStyles = cva("sg-ui grid min-w-0 gap-1 rounded-panel border p-4 text-sm wrap-anywhere", {
  variants: { tone: toneStyles },
});
const badgeStyles = cva("sg-ui inline-block max-w-full rounded-full border px-2 py-1 text-xs font-semibold wrap-anywhere", {
  variants: { tone: toneStyles },
});

/** Render feedback, using an assertive announcement for errors and polite announcements otherwise. */
export function Alert({ title, children, tone = "neutral" }: { title: string; children?: ReactNode; tone?: Tone }) {
  return (
    <div data-slot="alert" role={tone === "error" ? "alert" : "status"} className={alertStyles({ tone })}>
      <div className="font-semibold">{title}</div>
      {children}
    </div>
  );
}

/** Render a short, visible status label with a matching color. Supply text that describes the state. */
export function StatusBadge({ children, tone = "neutral" }: { children: ReactNode; tone?: Tone }) {
  return <span data-slot="badge" className={badgeStyles({ tone })}>{children}</span>;
}
